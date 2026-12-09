package repository

import (
	"context"
	"database/sql"
	"fmt"
	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
	"strings"
	"time"
)

// CreateManualOrderTx creates an ERP manual order (Website or Store), atomically deducts stock,
// and writes initial payment & audit history records.
func (r *OrderRepository) CreateManualOrderTx(ctx context.Context, o domain.Order, actor domain.OrderActor) (*domain.Order, error) {
	now := time.Now().UTC()
	source := domain.NormalizeOrderSource(o.From)
	isStore := domain.IsStoreOrder(source)

	var stockID any
	if o.StockID != "" {
		var stID uint64
		if r.db.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? LIMIT 1`, o.StockID).Scan(&stID) == nil {
			stockID = stID
		}
	}
	buyingPrices := r.preloadItemBuyingPrices(ctx, o.Items)
	itemOrder := sortOrderItemIndices(o.Items)

	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		// Deduct inventory in deterministic item order before any other writes.
		for _, idx := range itemOrder {
			it := o.Items[idx]
			if _, err := DeductStockTx(ctx, tx, it.ItemID, it.VariantID, it.Size, o.StockID, it.Quantity); err != nil {
				return err
			}
		}

		payStatus := domain.NormalizePaymentStatus(o.PaymentStatus)
		status := domain.NormalizeOrderStatus(o.Status)
		if isStore {
			if payStatus == "" {
				payStatus = domain.PaymentStatusPaid
			}
			if status == "" {
				status = domain.OrderStatusCompleted
			}
		} else {
			if payStatus == "" {
				payStatus = domain.PaymentStatusPending
			}
			if status == "" {
				if payStatus == domain.PaymentStatusPaid {
					status = domain.OrderStatusProcessing
				} else {
					status = domain.OrderStatusPending
				}
			}
		}

		paidAmount := 0.0
		for _, p := range o.PaymentReceived {
			paidAmount += p.Amount
		}
		if payStatus == domain.PaymentStatusPaid && paidAmount == 0 {
			paidAmount = o.Total
		}
		paidAmount = round2Money(paidAmount)
		invoiceLocked := isStore || payStatus == domain.PaymentStatusPaid

		var completedAt any
		if status == domain.OrderStatusCompleted {
			completedAt = now
		}

		var uID any
		var uRef string
		if o.UserID != nil && *o.UserID != "" {
			uRef = *o.UserID
		} else if actor.Ref != "" {
			uRef = actor.Ref
		}
		if actor.UserID > 0 {
			uID = actor.UserID
		}

		srcName := strings.TrimSpace(o.SourceName)
		if srcName == "" {
			if isStore {
				srcName = "ERP Manual POS"
			} else {
				srcName = "ERP Manual Web"
			}
		}
		storeName := strings.TrimSpace(o.StoreName)
		if storeName == "" && !isStore {
			storeName = "Online Store"
		}

		var cRef, cName, cEmail, cPhone, cAddr, cCity, cZip any
		var sName, sPhone, sAddr, sCity, sZip any
		var rawEmail, rawPhone, rawShipPhone string
		if o.Customer != nil {
			cRef = emptyToNull(o.Customer.ID)
			cName = emptyToNull(o.Customer.Name)
			rawEmail = o.Customer.Email
			rawPhone = o.Customer.Phone
			rawShipPhone = o.Customer.ShippingPhone
			cEmail = emptyToNull(auth.EncryptOrderText(o.Customer.Email, r.encryptionKey, o.OrderID))
			cPhone = emptyToNull(auth.EncryptOrderText(o.Customer.Phone, r.encryptionKey, o.OrderID))
			cAddr = emptyToNull(auth.EncryptOrderText(o.Customer.Address, r.encryptionKey, o.OrderID))
			cCity = emptyToNull(o.Customer.City)
			cZip = emptyToNull(o.Customer.Zip)
			sName = emptyToNull(o.Customer.ShippingName)
			sPhone = emptyToNull(auth.EncryptOrderText(o.Customer.ShippingPhone, r.encryptionKey, o.OrderID))
			sAddr = emptyToNull(auth.EncryptOrderText(o.Customer.ShippingAddress, r.encryptionKey, o.OrderID))
			sCity = emptyToNull(o.Customer.ShippingCity)
			sZip = emptyToNull(o.Customer.ShippingZip)
		}
		cEmailHash, cPhoneHash, sPhoneHash := orderContactBlindHashes(r.encryptionKey, rawEmail, rawPhone, rawShipPhone)

		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO orders (
			    ref, user_id, user_ref, payment_id, payment_status, payment_method, payment_method_ref,
			    total, paid_amount, refunded_amount, net_total, invoice_locked,
			    discount, shipping_fee, transaction_fee_charge, fee, status,
			    source_from, source_name, store_name, stock_id, stock_ref,
			    customer_ref, customer_name, customer_email, customer_phone, customer_email_hash, customer_phone_hash,
			    customer_address, customer_city, customer_zip,
			    shipping_name, shipping_phone, shipping_phone_hash, shipping_address, shipping_city, shipping_zip, delivery_instructions,
			    completed_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			o.OrderID, uID, emptyToNull(uRef), emptyToNull(o.PaymentID), payStatus, emptyToNull(o.PaymentMethod), emptyToNull(o.PaymentMethodID),
			round2Money(o.Total), paidAmount, round2Money(o.Total), boolToTinyInt(invoiceLocked),
			round2Money(o.Discount), round2Money(o.ShippingFee), round2Money(o.TransactionFeeCharge), round2Money(o.Fee), status,
			source, srcName, emptyToNull(storeName), stockID, emptyToNull(o.StockID),
			cRef, cName, cEmail, cPhone, cEmailHash, cPhoneHash, cAddr, cCity, cZip,
			sName, sPhone, sPhoneHash, sAddr, sCity, sZip, emptyToNull(o.DeliveryInstructions),
			completedAt, now, now,
		)
		if err != nil {
			return err
		}
		orderInternalID, _ := res.LastInsertId()

		for i, it := range o.Items {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO order_items (order_id, item_ref, variant_ref, name, variant_name, size, quantity, price, buying_price, discount, thumbnail, item_type, brand, category, weight)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				orderInternalID, it.ItemID, emptyToNull(it.VariantID), emptyToNull(it.Name), emptyToNull(it.VariantName),
				emptyToNull(it.Size), it.Quantity, it.Price, buyingPrices[i], it.Discount, emptyToNull(it.Thumbnail),
				emptyToNull(it.ItemType), emptyToNull(it.Brand), emptyToNull(it.Category), it.Weight,
			); err != nil {
				return err
			}
		}

		if len(o.PaymentReceived) > 0 {
			for _, p := range o.PaymentReceived {
				if err := appendOrderPaymentTx(ctx, tx, uint64(orderInternalID), o.OrderID, p, actor, now); err != nil {
					return err
				}
			}
		} else if paidAmount > 0 {
			if err := appendOrderPaymentTx(ctx, tx, uint64(orderInternalID), o.OrderID, domain.OrderPayment{
				ID:              o.PaymentID,
				PaymentType:     "SALE",
				PaymentMethod:   o.PaymentMethod,
				PaymentMethodID: o.PaymentMethodID,
				Amount:          paidAmount,
			}, actor, now); err != nil {
				return err
			}
		}

		return appendOrderHistoryTx(
			ctx, tx, uint64(orderInternalID), "", status, payStatus, "CREATED",
			actor, "", fmt.Sprintf("Order created via %s", srcName),
			map[string]any{"source": source, "total": o.Total}, now,
		)
	})
	if err != nil {
		return nil, err
	}
	return r.FindOrderByRef(ctx, o.OrderID, false, "")
}

// TransitionOrderStatusInput configures a validated status transition.
type TransitionOrderStatusInput struct {
	TargetStatus      string
	ActionType        string
	Courier           string
	TrackingNumber    string
	EstimatedDelivery string
	Reason            string
	Notes             string
	RequirePaid       bool
	MarkPaid          bool
	LockInvoice       bool
	Metadata          map[string]any
}

// TransitionOrderStatusTx validates and executes a single lifecycle transition atomically.
func (r *OrderRepository) TransitionOrderStatusTx(
	ctx context.Context,
	orderRef string,
	in TransitionOrderStatusInput,
	actor domain.OrderActor,
) (*domain.Order, error) {
	now := time.Now().UTC()
	target := domain.NormalizeOrderStatus(in.TargetStatus)

	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		var curStatus, curPayStatus, curSource, curCourier, curTracking, curPayMethod, curPayMethodRef string
		var deliveryPrepaid bool
		var riskStatus string
		var total, paidAmount, shippingFee float64
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, status, payment_status, COALESCE(source_from,'Website'),
			        COALESCE(courier,''), COALESCE(tracking_number,''),
			        delivery_fee_prepaid, COALESCE(risk_status,''),
			        COALESCE(payment_method,''), COALESCE(payment_method_ref,''),
			        total, paid_amount, shipping_fee
			 FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(
			&internalID, &curStatus, &curPayStatus, &curSource,
			&curCourier, &curTracking, &deliveryPrepaid, &riskStatus,
			&curPayMethod, &curPayMethodRef, &total, &paidAmount, &shippingFee,
		); err != nil {
			return err
		}

		if err := domain.ValidateStatusTransition(curSource, curStatus, target); err != nil {
			return err
		}
		normCurPay := domain.NormalizePaymentStatus(curPayStatus)
		if in.RequirePaid && normCurPay != domain.PaymentStatusPaid {
			return fmt.Errorf("cannot mark order #%s as %s while payment status is %s; settle payment first", orderRef, target, curPayStatus)
		}

		courier := strings.TrimSpace(in.Courier)
		if courier == "" {
			courier = curCourier
		}
		tracking := strings.TrimSpace(in.TrackingNumber)
		if tracking == "" {
			tracking = curTracking
		}
		if target == domain.OrderStatusShipped && (courier == "" || tracking == "") {
			return fmt.Errorf("courier and tracking number are required to ship order #%s", orderRef)
		}

		setParts := []string{"status = ?", "updated_at = ?"}
		args := []any{target, now}
		effectivePayStatus := curPayStatus
		var settledAmount float64

		if target == domain.OrderStatusDelivered && in.MarkPaid {
			if normCurPay != domain.PaymentStatusPaid && normCurPay != domain.PaymentStatusRefunded && normCurPay != domain.PaymentStatusVoided {
				effectivePaid := paidAmount
				if deliveryPrepaid && domain.IsCODPaymentMethod(curPayMethod) && effectivePaid == 0 && shippingFee > 0 {
					effectivePaid = shippingFee
				}
				remaining := round2Money(total - effectivePaid)
				if remaining > 0.005 {
					payType := "SALE"
					if domain.IsCODPaymentMethod(curPayMethod) {
						payType = "COD_SETTLEMENT"
					}
					if err := appendOrderPaymentTx(ctx, tx, internalID, orderRef, domain.OrderPayment{
						PaymentType:     payType,
						PaymentMethod:   curPayMethod,
						PaymentMethodID: curPayMethodRef,
						Amount:          remaining,
						Notes:           firstNonEmptyRepo(strings.TrimSpace(in.Notes), "Payment settled automatically on delivery"),
					}, actor, now); err != nil {
						return err
					}
					settledAmount = remaining
				}
				effectivePayStatus = domain.PaymentStatusPaid
				setParts = append(setParts, "paid_amount = ?", "payment_status = ?")
				args = append(args, round2Money(total), domain.PaymentStatusPaid)
			}
		}

		if courier != "" {
			setParts = append(setParts, "courier = ?")
			args = append(args, courier)
		}
		if tracking != "" {
			setParts = append(setParts, "tracking_number = ?")
			args = append(args, tracking)
		}
		if strings.TrimSpace(in.EstimatedDelivery) != "" {
			if est, ok := parseOptionalTime(in.EstimatedDelivery); ok {
				setParts = append(setParts, "estimated_delivery = ?")
				args = append(args, est)
			}
		}
		if in.LockInvoice || target == domain.OrderStatusShipped || target == domain.OrderStatusDelivered || target == domain.OrderStatusCompleted {
			setParts = append(setParts, "invoice_locked = 1")
		}
		switch target {
		case domain.OrderStatusShipped:
			setParts = append(setParts, "shipped_at = COALESCE(shipped_at, ?)")
			args = append(args, now)
		case domain.OrderStatusDelivered:
			setParts = append(setParts, "delivered_at = COALESCE(delivered_at, ?)")
			args = append(args, now)
		case domain.OrderStatusCompleted:
			setParts = append(setParts, "completed_at = COALESCE(completed_at, ?)")
			args = append(args, now)
		}

		args = append(args, internalID)
		if _, err := tx.ExecContext(ctx, `UPDATE orders SET `+strings.Join(setParts, ", ")+` WHERE id = ?`, args...); err != nil {
			return err
		}

		action := strings.TrimSpace(in.ActionType)
		if action == "" {
			action = "STATUS_CHANGE"
		}
		meta := map[string]any{}
		for k, v := range in.Metadata {
			meta[k] = v
		}
		if courier != "" {
			meta["courier"] = courier
		}
		if tracking != "" {
			meta["trackingNumber"] = tracking
		}
		if settledAmount > 0 {
			meta["paymentSettled"] = settledAmount
		}

		return appendOrderHistoryTx(
			ctx, tx, internalID, curStatus, target, effectivePayStatus, action,
			actor, in.Reason, in.Notes, meta, now,
		)
	})
	if err != nil {
		return nil, err
	}
	return r.FindOrderByRef(ctx, orderRef, false, "")
}

// RecordOrderPaymentInput captures an explicit payment settlement entry.
type RecordOrderPaymentInput struct {
	Amount              float64
	PaymentMethod       string
	PaymentMethodID     string
	PaymentType         string // SALE, DELIVERY_FEE, COD_SETTLEMENT, EXCHANGE_TOPUP
	ReferenceID         string
	CardNumber          string
	BankAccountID       string
	Notes               string
	MarkDeliveryPrepaid bool
	MarkPaymentFailed   bool
	AutoAdvanceStatus   bool // Pending->Processing on Paid/Prepaid, Delivered->Completed on Paid
}

// RecordOrderPaymentTx appends an immutable payment entry, recalculates paid_amount/payment_status,
// optionally advances status, and writes an audit entry.
func (r *OrderRepository) RecordOrderPaymentTx(
	ctx context.Context,
	orderRef string,
	in RecordOrderPaymentInput,
	actor domain.OrderActor,
) (*domain.Order, bool, error) {
	now := time.Now().UTC()
	var statusAdvanced bool

	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		var curStatus, curPayStatus, curSource string
		var total, paidAmount, refundedAmount float64
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, status, payment_status, COALESCE(source_from,'Website'), total, paid_amount, refunded_amount
			 FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(&internalID, &curStatus, &curPayStatus, &curSource, &total, &paidAmount, &refundedAmount); err != nil {
			return err
		}

		if domain.IsTerminalOrderStatus(curStatus) {
			return fmt.Errorf("cannot record payment on %s order #%s", curStatus, orderRef)
		}
		normCurPay := domain.NormalizePaymentStatus(curPayStatus)
		if normCurPay == domain.PaymentStatusRefunded || normCurPay == domain.PaymentStatusVoided {
			return fmt.Errorf("cannot record payment on %s order #%s", curPayStatus, orderRef)
		}

		if in.MarkPaymentFailed {
			if normCurPay == domain.PaymentStatusPaid {
				return fmt.Errorf("cannot mark an already Paid order #%s as Failed", orderRef)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE orders SET payment_status = ?, updated_at = ? WHERE id = ?`, domain.PaymentStatusFailed, now, internalID); err != nil {
				return err
			}
			return appendOrderHistoryTx(ctx, tx, internalID, curStatus, curStatus, domain.PaymentStatusFailed, "PAYMENT_FAILED", actor, "Payment marked failed", in.Notes, nil, now)
		}

		amount := round2Money(in.Amount)
		if amount <= 0 {
			return fmt.Errorf("payment amount must be greater than 0")
		}

		payType := strings.TrimSpace(in.PaymentType)
		if payType == "" {
			if in.MarkDeliveryPrepaid {
				payType = "DELIVERY_FEE"
			} else {
				payType = "COD_SETTLEMENT"
			}
		}

		if err := appendOrderPaymentTx(ctx, tx, internalID, orderRef, domain.OrderPayment{
			ID:              in.ReferenceID,
			PaymentType:     payType,
			PaymentMethod:   in.PaymentMethod,
			PaymentMethodID: in.PaymentMethodID,
			Amount:          amount,
			CardNumber:      in.CardNumber,
			ReferenceID:     in.ReferenceID,
			BankAccountID:   in.BankAccountID,
			Notes:           in.Notes,
		}, actor, now); err != nil {
			return err
		}

		newPaid := round2Money(paidAmount + amount)
		newPayStatus := domain.PaymentStatusPartiallyPaid
		invoiceLocked := 0
		if newPaid+0.005 >= total {
			newPayStatus = domain.PaymentStatusPaid
			invoiceLocked = 1
		}

		newStatus := curStatus
		if in.AutoAdvanceStatus && !domain.IsStoreOrder(curSource) {
			if domain.NormalizeOrderStatus(curStatus) == domain.OrderStatusPending && (newPayStatus == domain.PaymentStatusPaid || in.MarkDeliveryPrepaid) {
				newStatus = domain.OrderStatusProcessing
				statusAdvanced = true
			} else if domain.NormalizeOrderStatus(curStatus) == domain.OrderStatusDelivered && newPayStatus == domain.PaymentStatusPaid {
				newStatus = domain.OrderStatusCompleted
				statusAdvanced = true
			}
		}

		setParts := []string{
			"paid_amount = ?",
			"payment_status = ?",
			"status = ?",
			"updated_at = ?",
		}
		args := []any{newPaid, newPayStatus, newStatus, now}
		if invoiceLocked == 1 {
			setParts = append(setParts, "invoice_locked = 1")
		}
		if in.MarkDeliveryPrepaid {
			setParts = append(setParts, "delivery_fee_prepaid = 1", "delivery_fee_txn_id = COALESCE(NULLIF(?,''), delivery_fee_txn_id)")
			args = append(args, in.ReferenceID)
		}
		if newStatus == domain.OrderStatusCompleted {
			setParts = append(setParts, "completed_at = COALESCE(completed_at, ?)")
			args = append(args, now)
		}
		args = append(args, internalID)

		if _, err := tx.ExecContext(ctx, `UPDATE orders SET `+strings.Join(setParts, ", ")+` WHERE id = ?`, args...); err != nil {
			return err
		}

		return appendOrderHistoryTx(
			ctx, tx, internalID, curStatus, newStatus, newPayStatus, "PAYMENT_RECORDED",
			actor, "", in.Notes,
			map[string]any{
				"amount":        amount,
				"paymentType":   payType,
				"paymentMethod": in.PaymentMethod,
				"referenceId":   in.ReferenceID,
				"paidTotal":     newPaid,
			}, now,
		)
	})
	if err != nil {
		return nil, false, err
	}
	order, err := r.FindOrderByRef(ctx, orderRef, false, "")
	return order, statusAdvanced, err
}
