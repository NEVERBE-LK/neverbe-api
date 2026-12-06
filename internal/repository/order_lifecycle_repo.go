package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
)

func round2Money(v float64) float64 {
	return math.Round(v*100) / 100
}

func parseOptionalTime(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func orderItemKey(itemRef, variantRef, size string) string {
	return strings.TrimSpace(itemRef) + "::" + strings.TrimSpace(variantRef) + "::" + strings.TrimSpace(size)
}

func appendOrderHistoryTx(
	ctx context.Context,
	tx *sql.Tx,
	orderInternalID uint64,
	fromStatus, toStatus, paymentStatus, actionType string,
	actor domain.OrderActor,
	reason, notes string,
	metadata map[string]any,
	at time.Time,
) error {
	var metaVal any
	if len(metadata) > 0 {
		if b, err := json.Marshal(metadata); err == nil {
			metaVal = string(b)
		}
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	_, err := tx.ExecContext(
		ctx,
		`INSERT INTO order_status_history (
		    order_id, from_status, status, payment_status, action_type,
		    actor_ref, actor_name, actor_role, reason, notes, metadata, changed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		orderInternalID, emptyToNull(fromStatus), toStatus, emptyToNull(paymentStatus), actionType,
		emptyToNull(actor.Ref), emptyToNull(actor.Name), emptyToNull(actor.Role),
		emptyToNull(reason), emptyToNull(notes), metaVal, at.UTC(),
	)
	return err
}

func postBankPaymentRecordTx(
	ctx context.Context,
	tx *sql.Tx,
	recordType string, // "income" or "expense"
	amount float64,
	category, description, relatedRef, relatedCollection, bankAccountRef, paymentMethod, actorRef string,
	now time.Time,
) (string, error) {
	bankAccountRef = strings.TrimSpace(bankAccountRef)
	if bankAccountRef == "" || amount <= 0 {
		return "", nil
	}
	var bankName string
	if err := tx.QueryRowContext(
		ctx,
		`SELECT account_name FROM bank_accounts WHERE ref = ? AND is_deleted = 0 FOR UPDATE`,
		bankAccountRef,
	).Scan(&bankName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("bank account %s not found", bankAccountRef)
		}
		return "", err
	}
	delta := amount
	if strings.EqualFold(recordType, "expense") {
		delta = -amount
	}
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE bank_accounts SET current_balance = current_balance + ?, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`,
		delta, bankAccountRef,
	); err != nil {
		return "", err
	}
	res, err := tx.ExecContext(
		ctx,
		`INSERT INTO payment_records (
		    ref, type, amount, record_date, category, description,
		    related_ref, related_collection, bank_account_ref, bank_account_name,
		    payment_method, created_by, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		auth.NewTempRef(), strings.ToLower(recordType), round2Money(amount), now.UTC(),
		emptyToNull(category), emptyToNull(description), emptyToNull(relatedRef), emptyToNull(relatedCollection),
		bankAccountRef, emptyToNull(bankName), emptyToNull(paymentMethod), emptyToNull(actorRef), now.UTC(),
	)
	if err != nil {
		return "", err
	}
	prID, _ := res.LastInsertId()
	if _, err := database.AssignRefTx(ctx, tx, "payment_records", prID, auth.RefPrefixPaymentRecord); err != nil {
		return "", err
	}
	return bankName, nil
}

func insertCreditNoteTx(
	ctx context.Context,
	tx *sql.Tx,
	orderInternalID uint64,
	orderRef string,
	returnID *int64,
	returnRef string,
	exchangeID *int64,
	exchangeRef string,
	cnType string,
	amount float64,
	refundMethod string,
	bankAccountRef string,
	referenceNo string,
	reason string,
	notes string,
	actor domain.OrderActor,
	now time.Time,
) (string, error) {
	amount = round2Money(amount)
	if amount <= 0 {
		return "", nil
	}
	method := domain.NormalizeRefundMethod(refundMethod)
	status := "REFUNDED"
	if method == domain.RefundMethodStoreCredit {
		status = "ISSUED"
	}

	var bankName string
	if method != domain.RefundMethodStoreCredit && strings.TrimSpace(bankAccountRef) != "" {
		bn, err := postBankPaymentRecordTx(
			ctx, tx, "expense", amount,
			"Order Refund",
			fmt.Sprintf("Refund for order #%s (%s)", orderRef, reason),
			orderRef, "orders", bankAccountRef, method, actor.Ref, now,
		)
		if err != nil {
			return "", err
		}
		bankName = bn
	}

	var retIDVal, exIDVal any
	if returnID != nil && *returnID > 0 {
		retIDVal = *returnID
	}
	if exchangeID != nil && *exchangeID > 0 {
		exIDVal = *exchangeID
	}

	res, err := tx.ExecContext(
		ctx,
		`INSERT INTO credit_notes (
		    ref, order_id, order_ref, return_id, return_ref, exchange_id, exchange_ref,
		    type, amount, refund_method, bank_account_ref, bank_account_name,
		    reference_no, reason, notes, status, issued_by, issued_by_name, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		auth.NewTempRef(), orderInternalID, orderRef, retIDVal, emptyToNull(returnRef), exIDVal, emptyToNull(exchangeRef),
		cnType, amount, method, emptyToNull(bankAccountRef), emptyToNull(bankName),
		emptyToNull(referenceNo), emptyToNull(reason), emptyToNull(notes), status,
		emptyToNull(actor.Ref), emptyToNull(actor.Name), now.UTC(), now.UTC(),
	)
	if err != nil {
		return "", err
	}
	cnID, _ := res.LastInsertId()
	return database.AssignRefTx(ctx, tx, "credit_notes", cnID, auth.RefPrefixCreditNote)
}

func appendOrderPaymentTx(
	ctx context.Context,
	tx *sql.Tx,
	orderInternalID uint64,
	orderRef string,
	p domain.OrderPayment,
	actor domain.OrderActor,
	now time.Time,
) error {
	payType := strings.TrimSpace(p.PaymentType)
	if payType == "" {
		payType = "SALE"
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO order_payments (
		    order_id, external_payment_id, payment_type, payment_method, payment_method_ref,
		    amount, card_number, reference_id, bank_account_ref, notes,
		    recorded_by, recorded_by_name, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		orderInternalID, emptyToNull(p.ID), payType, emptyToNull(p.PaymentMethod), emptyToNull(p.PaymentMethodID),
		round2Money(p.Amount), emptyToNull(p.CardNumber), emptyToNull(p.ReferenceID),
		emptyToNull(p.BankAccountID), emptyToNull(p.Notes),
		emptyToNull(actor.Ref), emptyToNull(actor.Name), now.UTC(),
	); err != nil {
		return err
	}
	if strings.TrimSpace(p.BankAccountID) != "" && p.Amount > 0 {
		if _, err := postBankPaymentRecordTx(
			ctx, tx, "income", p.Amount,
			"Order Payment",
			fmt.Sprintf("Payment (%s) for order #%s", payType, orderRef),
			orderRef, "orders", p.BankAccountID, p.PaymentMethod, actor.Ref, now,
		); err != nil {
			return err
		}
	}
	return nil
}

// GetOrderRemainingQuantitiesTx computes how many units of each SKU on an order have NOT yet been returned or exchanged.
func getOrderRemainingQuantitiesTx(ctx context.Context, tx *sql.Tx, orderInternalID uint64) (map[string]int, map[string]domain.OrderItem, int, error) {
	remaining := make(map[string]int)
	itemMeta := make(map[string]domain.OrderItem)
	totalOriginal := 0

	rows, err := tx.QueryContext(
		ctx,
		`SELECT item_ref, COALESCE(variant_ref,''), COALESCE(name,''), COALESCE(variant_name,''), COALESCE(size,''),
		        quantity, price, buying_price, discount, COALESCE(thumbnail,''), COALESCE(item_type,'')
		 FROM order_items WHERE order_id = ? ORDER BY id ASC`,
		orderInternalID,
	)
	if err != nil {
		return nil, nil, 0, err
	}
	for rows.Next() {
		var it domain.OrderItem
		if err := rows.Scan(
			&it.ItemID, &it.VariantID, &it.Name, &it.VariantName, &it.Size,
			&it.Quantity, &it.Price, &it.BuyingPrice, &it.Discount, &it.Thumbnail, &it.ItemType,
		); err != nil {
			_ = rows.Close()
			return nil, nil, 0, err
		}
		k := orderItemKey(it.ItemID, it.VariantID, it.Size)
		remaining[k] += it.Quantity
		totalOriginal += it.Quantity
		if existing, ok := itemMeta[k]; ok {
			existing.Quantity += it.Quantity
			itemMeta[k] = existing
		} else {
			itemMeta[k] = it
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, 0, err
	}
	_ = rows.Close()

	// Subtract previously returned quantities from order_return_items
	retRows, err := tx.QueryContext(
		ctx,
		`SELECT ori.item_ref, COALESCE(ori.variant_ref,''), COALESCE(ori.size,''), ori.quantity
		 FROM order_return_items ori
		 JOIN order_returns r ON r.id = ori.return_id
		 WHERE r.order_id = ? AND UPPER(r.status) != 'CANCELLED'`,
		orderInternalID,
	)
	if err != nil {
		return nil, nil, 0, err
	}
	for retRows.Next() {
		var itemRef, varRef, sz string
		var qty int
		if retRows.Scan(&itemRef, &varRef, &sz, &qty) == nil {
			k := orderItemKey(itemRef, varRef, sz)
			if cur, ok := remaining[k]; ok {
				remaining[k] = cur - qty
				if remaining[k] < 0 {
					remaining[k] = 0
				}
			}
		}
	}
	_ = retRows.Close()

	// Subtract previously returned items via completed exchanges
	exRows, err := tx.QueryContext(
		ctx,
		`SELECT ei.item_ref, COALESCE(ei.variant_ref,''), COALESCE(ei.size,''), ei.quantity
		 FROM exchange_items ei
		 JOIN exchanges e ON e.id = ei.exchange_id
		 WHERE e.original_order_id = ? AND UPPER(e.status) = 'COMPLETED' AND UPPER(ei.direction) = 'RETURNED'`,
		orderInternalID,
	)
	if err != nil {
		return nil, nil, 0, err
	}
	for exRows.Next() {
		var itemRef, varRef, sz string
		var qty int
		if exRows.Scan(&itemRef, &varRef, &sz, &qty) == nil {
			k := orderItemKey(itemRef, varRef, sz)
			if cur, ok := remaining[k]; ok {
				remaining[k] = cur - qty
				if remaining[k] < 0 {
					remaining[k] = 0
				}
			}
		}
	}
	_ = exRows.Close()

	return remaining, itemMeta, totalOriginal, nil
}

// GetOrderReturnableSummary returns remaining returnable/exchangeable quantities per line item.
func (r *OrderRepository) GetOrderReturnableSummary(ctx context.Context, orderRef string) (map[string]int, error) {
	var out map[string]int
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var orderInternalID uint64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM orders WHERE ref = ? LIMIT 1`, orderRef).Scan(&orderInternalID); err != nil {
			return err
		}
		rem, _, _, err := getOrderRemainingQuantitiesTx(ctx, tx, orderInternalID)
		if err != nil {
			return err
		}
		out = rem
		return nil
	})
	return out, err
}

// CreateManualOrderTx creates an ERP manual order (Website or Store), atomically deducts stock,
// and writes initial payment & audit history records.
func (r *OrderRepository) CreateManualOrderTx(ctx context.Context, o domain.Order, actor domain.OrderActor) (*domain.Order, error) {
	now := time.Now().UTC()
	source := domain.NormalizeOrderSource(o.From)
	isStore := domain.IsStoreOrder(source)

	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var stockID any
		if o.StockID != "" {
			var stID uint64
			if tx.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? LIMIT 1`, o.StockID).Scan(&stID) == nil {
				stockID = stID
			}
		}

		// Deduct inventory & populate buying price
		for idx := range o.Items {
			it := &o.Items[idx]
			if it.BuyingPrice == 0 && it.ItemID != "" {
				_ = tx.QueryRowContext(ctx, `SELECT buying_price FROM products WHERE ref = ? LIMIT 1`, it.ItemID).Scan(&it.BuyingPrice)
			}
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
		if o.Customer != nil {
			cRef = emptyToNull(o.Customer.ID)
			cName = emptyToNull(o.Customer.Name)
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

		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO orders (
			    ref, user_id, user_ref, payment_id, payment_status, payment_method, payment_method_ref,
			    total, paid_amount, refunded_amount, net_total, invoice_locked,
			    discount, shipping_fee, transaction_fee_charge, fee, status,
			    source_from, source_name, store_name, stock_id, stock_ref,
			    customer_ref, customer_name, customer_email, customer_phone, customer_address, customer_city, customer_zip,
			    shipping_name, shipping_phone, shipping_address, shipping_city, shipping_zip, delivery_instructions,
			    completed_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			o.OrderID, uID, emptyToNull(uRef), emptyToNull(o.PaymentID), payStatus, emptyToNull(o.PaymentMethod), emptyToNull(o.PaymentMethodID),
			round2Money(o.Total), paidAmount, round2Money(o.Total), boolToTinyInt(invoiceLocked),
			round2Money(o.Discount), round2Money(o.ShippingFee), round2Money(o.TransactionFeeCharge), round2Money(o.Fee), status,
			source, srcName, emptyToNull(storeName), stockID, emptyToNull(o.StockID),
			cRef, cName, cEmail, cPhone, cAddr, cCity, cZip,
			sName, sPhone, sAddr, sCity, sZip, emptyToNull(o.DeliveryInstructions),
			completedAt, now, now,
		)
		if err != nil {
			return err
		}
		orderInternalID, _ := res.LastInsertId()

		for _, it := range o.Items {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO order_items (order_id, item_ref, variant_ref, name, variant_name, size, quantity, price, buying_price, discount, thumbnail, item_type, brand, category, weight)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				orderInternalID, it.ItemID, emptyToNull(it.VariantID), emptyToNull(it.Name), emptyToNull(it.VariantName),
				emptyToNull(it.Size), it.Quantity, it.Price, it.BuyingPrice, it.Discount, emptyToNull(it.Thumbnail),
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
		var curStatus, curPayStatus, curSource, curCourier, curTracking string
		var deliveryPrepaid bool
		var riskStatus string
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, status, payment_status, COALESCE(source_from,'Website'),
			        COALESCE(courier,''), COALESCE(tracking_number,''),
			        delivery_fee_prepaid, COALESCE(risk_status,'')
			 FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(&internalID, &curStatus, &curPayStatus, &curSource, &curCourier, &curTracking, &deliveryPrepaid, &riskStatus); err != nil {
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

		return appendOrderHistoryTx(
			ctx, tx, internalID, curStatus, target, curPayStatus, action,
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

// CancelOrderInput configures pre-ship Website order cancellation or same-day POS Manager Void.
type CancelOrderInput struct {
	Reason        string
	Notes         string
	Restock       bool
	RefundMethod  string
	BankAccountID string
	ReferenceNo   string
	IsVoid        bool
}

// CancelOrderTx atomically cancels a pre-ship Website order or voids a same-day Store POS order,
// restores stock idempotently, and issues a sequential Credit Note if any payment was collected.
func (r *OrderRepository) CancelOrderTx(
	ctx context.Context,
	orderRef string,
	in CancelOrderInput,
	actor domain.OrderActor,
) (*domain.Order, *domain.CreditNote, error) {
	now := time.Now().UTC()
	var createdCNRef string

	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		var curStatus, curPayStatus, curSource, stockRef string
		var total, paidAmount, refundedAmount float64
		var restocked bool
		var createdAt time.Time
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, status, payment_status, COALESCE(source_from,'Website'), COALESCE(stock_ref,''),
			        total, paid_amount, refunded_amount, restocked, created_at
			 FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(&internalID, &curStatus, &curPayStatus, &curSource, &stockRef, &total, &paidAmount, &refundedAmount, &restocked, &createdAt); err != nil {
			return err
		}

		if err := domain.ValidateStatusTransition(curSource, curStatus, domain.OrderStatusCancelled); err != nil {
			return err
		}

		isStore := domain.IsStoreOrder(curSource)
		if isStore {
			if !in.IsVoid {
				return fmt.Errorf("POS Store order #%s cannot be cancelled directly; use same-day Manager Void or Return + Credit Note", orderRef)
			}
			if !domain.IsSameColomboBusinessDay(createdAt, now) {
				return fmt.Errorf("POS Store order #%s is from a previous business day and cannot be voided; process a Return + Credit Note instead", orderRef)
			}
			// Also disallow void if exchanges or returns already exist on this invoice
			var exCount, retCount int
			_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM exchanges WHERE original_order_id = ?`, internalID).Scan(&exCount)
			_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM order_returns WHERE order_id = ?`, internalID).Scan(&retCount)
			if exCount > 0 || retCount > 0 {
				return fmt.Errorf("POS Store order #%s already has linked exchanges or returns and cannot be voided", orderRef)
			}
		}

		// Restore remaining items idempotently if requested and not already restocked
		restockedNow := restocked
		if in.Restock && !restocked {
			remaining, _, _, err := getOrderRemainingQuantitiesTx(ctx, tx, internalID)
			if err != nil {
				return err
			}
			if stockRef == "" {
				stockRef = r.LookupOnlineStockRef(ctx)
			}
			for key, qty := range remaining {
				if qty <= 0 {
					continue
				}
				parts := strings.Split(key, "::")
				if len(parts) != 3 {
					continue
				}
				if err := RestoreStockTx(ctx, tx, parts[0], parts[1], parts[2], stockRef, qty, false); err != nil {
					return err
				}
			}
			restockedNow = true
		}

		// Issue sequential Credit Note if customer already paid any amount
		refundable := round2Money(paidAmount - refundedAmount)
		newPayStatus := domain.PaymentStatusCancelled
		if isStore {
			newPayStatus = domain.PaymentStatusVoided
		}
		newRefunded := refundedAmount
		if refundable > 0 {
			cnType := "CANCEL_REFUND"
			if isStore {
				cnType = "VOID_REFUND"
			}
			cnRef, err := insertCreditNoteTx(
				ctx, tx, internalID, orderRef, nil, "", nil, "",
				cnType, refundable, in.RefundMethod, in.BankAccountID, in.ReferenceNo,
				in.Reason, in.Notes, actor, now,
			)
			if err != nil {
				return err
			}
			createdCNRef = cnRef
			newRefunded = round2Money(refundedAmount + refundable)
			newPayStatus = domain.PaymentStatusRefunded
		}

		var restockedAt any
		if restockedNow && !restocked {
			restockedAt = now
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE orders SET
			    status = ?, payment_status = ?, refunded_amount = ?, net_total = 0.00,
			    invoice_locked = 1, restocked = ?, restocked_at = COALESCE(restocked_at, ?),
			    cancelled_at = ?, cancel_reason = ?, cancellation_notes = ?,
			    return_reason = COALESCE(NULLIF(?, ''), return_reason),
			    return_notes = COALESCE(NULLIF(?, ''), return_notes),
			    updated_at = ?
			 WHERE id = ?`,
			domain.OrderStatusCancelled, newPayStatus, newRefunded,
			boolToTinyInt(restockedNow), restockedAt,
			now, emptyToNull(in.Reason), emptyToNull(in.Notes),
			in.Reason, in.Notes, now, internalID,
		); err != nil {
			return err
		}

		actionType := "CANCELLED"
		if isStore {
			actionType = "VOIDED"
		}
		meta := map[string]any{"restocked": restockedNow}
		if createdCNRef != "" {
			meta["creditNoteId"] = createdCNRef
			meta["refundAmount"] = refundable
		}
		return appendOrderHistoryTx(
			ctx, tx, internalID, curStatus, domain.OrderStatusCancelled, newPayStatus, actionType,
			actor, in.Reason, in.Notes, meta, now,
		)
	})
	if err != nil {
		return nil, nil, err
	}

	order, err := r.FindOrderByRef(ctx, orderRef, false, "")
	if err != nil {
		return nil, nil, err
	}
	var cn *domain.CreditNote
	if createdCNRef != "" {
		cn, _ = r.FindCreditNoteByRef(ctx, createdCNRef)
	}
	return order, cn, nil
}

// ProcessReturnItemInput specifies an item quantity & inspection condition for Return or RTO.
type ProcessReturnItemInput struct {
	ItemID    string `json:"itemId"`
	VariantID string `json:"variantId"`
	Size      string `json:"size"`
	Quantity  int    `json:"quantity"`
	Condition string `json:"condition"` // RESTOCKABLE or DAMAGED
}

// ProcessReturnInput configures a Customer Return (from Delivered/Completed) or Courier RTO (from Shipped).
type ProcessReturnInput struct {
	ReturnType    string                   // CUSTOMER_RETURN or RTO
	Reason        string
	Notes         string
	StockID       string
	Items         []ProcessReturnItemInput // If empty on RTO, defaults to all remaining items as RESTOCKABLE
	RefundAmount  *float64                 // Optional explicit refund amount (capped at remaining refundable paid amount)
	RefundMethod  string                   // CASH, BANK_TRANSFER, CARD_IPG, STORE_CREDIT
	BankAccountID string
	ReferenceNo   string
}

// ProcessReturnTx atomically validates return quantities, inspects & restores RESTOCKABLE stock,
// creates immutable `order_returns` (`RET`) + `credit_notes` (`CRN`), and updates order status & financials.
func (r *OrderRepository) ProcessReturnTx(
	ctx context.Context,
	orderRef string,
	in ProcessReturnInput,
	actor domain.OrderActor,
) (*domain.Order, *domain.OrderReturn, *domain.CreditNote, error) {
	now := time.Now().UTC()
	isRTO := strings.EqualFold(strings.TrimSpace(in.ReturnType), "RTO")
	returnType := "CUSTOMER_RETURN"
	if isRTO {
		returnType = "RTO"
	}

	var createdRetRef, createdCNRef string

	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		var curStatus, curPayStatus, curSource, orderStockRef string
		var total, paidAmount, refundedAmount, netTotal float64
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, status, payment_status, COALESCE(source_from,'Website'), COALESCE(stock_ref,''),
			        total, paid_amount, refunded_amount, net_total
			 FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(&internalID, &curStatus, &curPayStatus, &curSource, &orderStockRef, &total, &paidAmount, &refundedAmount, &netTotal); err != nil {
			return err
		}

		normStatus := domain.NormalizeOrderStatus(curStatus)
		if isRTO {
			if domain.IsStoreOrder(curSource) || normStatus != domain.OrderStatusShipped {
				return fmt.Errorf("Refused (RTO) can only be recorded on Shipped Website orders (current: %s, %s)", curSource, curStatus)
			}
		} else {
			if normStatus != domain.OrderStatusDelivered && normStatus != domain.OrderStatusCompleted {
				return fmt.Errorf("Customer Return can only be processed on Delivered or Completed orders (current: %s)", curStatus)
			}
		}

		remaining, itemMeta, _, err := getOrderRemainingQuantitiesTx(ctx, tx, internalID)
		if err != nil {
			return err
		}

		reqItems := in.Items
		if len(reqItems) == 0 {
			// Default to returning all remaining units as RESTOCKABLE
			for k, qty := range remaining {
				if qty <= 0 {
					continue
				}
				meta := itemMeta[k]
				reqItems = append(reqItems, ProcessReturnItemInput{
					ItemID:    meta.ItemID,
					VariantID: meta.VariantID,
					Size:      meta.Size,
					Quantity:  qty,
					Condition: domain.ReturnConditionRestockable,
				})
			}
		}
		if len(reqItems) == 0 {
			return fmt.Errorf("no remaining returnable items found on order #%s", orderRef)
		}

		stockRef := strings.TrimSpace(in.StockID)
		if stockRef == "" {
			stockRef = orderStockRef
		}
		if stockRef == "" {
			stockRef = r.LookupOnlineStockRef(ctx)
		}

		// Validate requested quantities against remaining quantities
		requestedByKey := make(map[string]int)
		resolvedItems := make([]domain.OrderReturnItem, 0, len(reqItems))
		var returnTotal float64
		var restockedQty, damagedQty int

		for _, ri := range reqItems {
			if ri.Quantity <= 0 {
				return fmt.Errorf("return quantity must be positive")
			}
			k := orderItemKey(ri.ItemID, ri.VariantID, ri.Size)
			meta, exists := itemMeta[k]
			if !exists {
				return fmt.Errorf("item %s (%s / %s) is not on order #%s", ri.ItemID, ri.VariantID, ri.Size, orderRef)
			}
			requestedByKey[k] += ri.Quantity
			if requestedByKey[k] > remaining[k] {
				return fmt.Errorf("return quantity (%d) exceeds remaining returnable quantity (%d) for %s (%s)", requestedByKey[k], remaining[k], meta.Name, meta.Size)
			}

			cond := domain.NormalizeReturnCondition(ri.Condition)
			shouldRestock := cond == domain.ReturnConditionRestockable
			if shouldRestock {
				if err := RestoreStockTx(ctx, tx, meta.ItemID, meta.VariantID, meta.Size, stockRef, ri.Quantity, false); err != nil {
					return err
				}
				restockedQty += ri.Quantity
			} else {
				damagedQty += ri.Quantity
			}

			perUnitDisc := 0.0
			if meta.Quantity > 0 && meta.Discount > 0 {
				perUnitDisc = meta.Discount / float64(meta.Quantity)
			}
			lineDisc := round2Money(perUnitDisc * float64(ri.Quantity))
			lineTotal := round2Money(math.Max(0, meta.Price*float64(ri.Quantity)-lineDisc))
			returnTotal = round2Money(returnTotal + lineTotal)

			resolvedItems = append(resolvedItems, domain.OrderReturnItem{
				ItemID:      meta.ItemID,
				VariantID:   meta.VariantID,
				Name:        meta.Name,
				VariantName: meta.VariantName,
				Size:        meta.Size,
				Quantity:    ri.Quantity,
				UnitPrice:   meta.Price,
				BuyingPrice: meta.BuyingPrice,
				Discount:    lineDisc,
				LineTotal:   lineTotal,
				Condition:   cond,
				Restocked:   shouldRestock,
				StockID:     stockRef,
			})
		}

		// Determine if all remaining units on the order are now returned
		totalRemainingAfter := 0
		for k, remQty := range remaining {
			after := remQty - requestedByKey[k]
			if after > 0 {
				totalRemainingAfter += after
			}
		}
		isFullReturn := totalRemainingAfter == 0

		// Compute refund amount (capped at remaining refundable paid amount)
		maxRefundable := round2Money(math.Max(0, paidAmount-refundedAmount))
		refundAmt := 0.0
		if in.RefundAmount != nil {
			refundAmt = round2Money(*in.RefundAmount)
			if refundAmt < 0 {
				return fmt.Errorf("refund amount cannot be negative")
			}
			if refundAmt > maxRefundable+0.01 {
				return fmt.Errorf("refund amount (%.2f) exceeds remaining paid refundable balance (%.2f)", refundAmt, maxRefundable)
			}
			if refundAmt > maxRefundable {
				refundAmt = maxRefundable
			}
		} else if !isRTO {
			// Default customer return refund to min(returnTotal, maxRefundable)
			refundAmt = math.Min(returnTotal, maxRefundable)
			if isFullReturn && maxRefundable > 0 && returnTotal >= maxRefundable {
				refundAmt = maxRefundable
			}
			refundAmt = round2Money(refundAmt)
		}

		// Insert immutable order_returns header
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO order_returns (
			    ref, order_id, order_ref, return_type, status, reason, notes,
			    return_total, refund_amount, restocked_qty, damaged_qty, stock_ref,
			    processed_by, processed_by_name, created_at, updated_at
			) VALUES (?, ?, ?, ?, 'COMPLETED', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			auth.NewTempRef(), internalID, orderRef, returnType,
			emptyToNull(in.Reason), emptyToNull(in.Notes),
			returnTotal, refundAmt, restockedQty, damagedQty, emptyToNull(stockRef),
			emptyToNull(actor.Ref), emptyToNull(actor.Name), now, now,
		)
		if err != nil {
			return err
		}
		retID, _ := res.LastInsertId()
		createdRetRef, err = database.AssignRefTx(ctx, tx, "order_returns", retID, auth.RefPrefixOrderReturn)
		if err != nil {
			return err
		}

		for _, it := range resolvedItems {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO order_return_items (
				    return_id, item_ref, variant_ref, name, variant_name, size,
				    quantity, unit_price, buying_price, discount, line_total,
				    item_condition, restocked, stock_ref
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				retID, it.ItemID, emptyToNull(it.VariantID), emptyToNull(it.Name), emptyToNull(it.VariantName), emptyToNull(it.Size),
				it.Quantity, it.UnitPrice, it.BuyingPrice, it.Discount, it.LineTotal,
				it.Condition, boolToTinyInt(it.Restocked), emptyToNull(it.StockID),
			); err != nil {
				return err
			}
		}

		// Issue Credit Note if refundAmt > 0
		if refundAmt > 0 {
			cnRef, err := insertCreditNoteTx(
				ctx, tx, internalID, orderRef, &retID, createdRetRef, nil, "",
				"RETURN_REFUND", refundAmt, in.RefundMethod, in.BankAccountID, in.ReferenceNo,
				in.Reason, in.Notes, actor, now,
			)
			if err != nil {
				return err
			}
			createdCNRef = cnRef
		}

		// Update order status, payment_status, refunded_amount, net_total, legacy return/restock columns
		newStatus := curStatus
		if isRTO {
			newStatus = domain.OrderStatusRefusedRTO
		} else if isFullReturn {
			newStatus = domain.OrderStatusReturned
		}

		newRefunded := round2Money(refundedAmount + refundAmt)
		newPayStatus := curPayStatus
		if refundAmt > 0 {
			if newRefunded+0.005 >= paidAmount {
				newPayStatus = domain.PaymentStatusRefunded
			} else {
				newPayStatus = domain.PaymentStatusPartiallyRefunded
			}
		} else if isRTO && paidAmount == 0 {
			newPayStatus = domain.PaymentStatusCancelled
		}

		baseNet := netTotal
		if baseNet == 0 && !domain.IsTerminalOrderStatus(curStatus) {
			baseNet = total
		}
		newNetTotal := round2Money(math.Max(0, baseNet-returnTotal))
		if isRTO || isFullReturn {
			newNetTotal = 0
		}

		var restockedAt any
		restockedFlag := 0
		if restockedQty > 0 {
			restockedFlag = 1
			restockedAt = now
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE orders SET
			    status = ?, payment_status = ?, refunded_amount = ?, net_total = ?,
			    invoice_locked = 1,
			    restocked = CASE WHEN restocked = 1 OR ? = 1 THEN 1 ELSE 0 END,
			    restocked_at = COALESCE(restocked_at, ?),
			    return_reason = COALESCE(NULLIF(?, ''), return_reason),
			    return_notes = COALESCE(NULLIF(?, ''), return_notes),
			    updated_at = ?
			 WHERE id = ?`,
			newStatus, newPayStatus, newRefunded, newNetTotal,
			restockedFlag, restockedAt,
			in.Reason, in.Notes, now, internalID,
		); err != nil {
			return err
		}

		actionType := "RETURNED"
		if isRTO {
			actionType = "RTO"
		}
		meta := map[string]any{
			"returnId":     createdRetRef,
			"returnTotal":  returnTotal,
			"refundAmount": refundAmt,
			"restockedQty": restockedQty,
			"damagedQty":   damagedQty,
			"fullReturn":   isFullReturn,
		}
		if createdCNRef != "" {
			meta["creditNoteId"] = createdCNRef
		}
		return appendOrderHistoryTx(
			ctx, tx, internalID, curStatus, newStatus, newPayStatus, actionType,
			actor, in.Reason, in.Notes, meta, now,
		)
	})
	if err != nil {
		return nil, nil, nil, err
	}

	order, err := r.FindOrderByRef(ctx, orderRef, false, "")
	if err != nil {
		return nil, nil, nil, err
	}
	ret, _ := r.FindReturnByRef(ctx, createdRetRef)
	var cn *domain.CreditNote
	if createdCNRef != "" {
		cn, _ = r.FindCreditNoteByRef(ctx, createdCNRef)
	}
	return order, ret, cn, nil
}

// UpdateOrderCustomerTx enforces CanEditCustomer and updates customer & delivery instructions with audit logging.
func (r *OrderRepository) UpdateOrderCustomerTx(
	ctx context.Context,
	orderRef string,
	cust *domain.Customer,
	deliveryInstructions *string,
	actor domain.OrderActor,
) (*domain.Order, error) {
	now := time.Now().UTC()
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		var curStatus, curPayStatus, curSource string
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, status, payment_status, COALESCE(source_from,'Website')
			 FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(&internalID, &curStatus, &curPayStatus, &curSource); err != nil {
			return err
		}

		check := &domain.Order{OrderID: orderRef, Status: curStatus, PaymentStatus: curPayStatus, From: curSource}
		if err := domain.CanEditCustomer(check); err != nil {
			return err
		}

		if cust != nil {
			if _, err := tx.ExecContext(
				ctx,
				`UPDATE orders SET
				    customer_name = COALESCE(NULLIF(?,''), customer_name),
				    customer_email = COALESCE(NULLIF(?,''), customer_email),
				    customer_phone = COALESCE(NULLIF(?,''), customer_phone),
				    customer_address = COALESCE(NULLIF(?,''), customer_address),
				    customer_city = COALESCE(NULLIF(?,''), customer_city),
				    customer_zip = COALESCE(NULLIF(?,''), customer_zip),
				    shipping_name = COALESCE(NULLIF(?,''), shipping_name),
				    shipping_phone = COALESCE(NULLIF(?,''), shipping_phone),
				    shipping_address = COALESCE(NULLIF(?,''), shipping_address),
				    shipping_city = COALESCE(NULLIF(?,''), shipping_city),
				    shipping_zip = COALESCE(NULLIF(?,''), shipping_zip),
				    delivery_instructions = COALESCE(?, delivery_instructions),
				    updated_at = ?
				 WHERE id = ?`,
				cust.Name,
				auth.EncryptOrderText(cust.Email, r.encryptionKey, orderRef),
				auth.EncryptOrderText(cust.Phone, r.encryptionKey, orderRef),
				auth.EncryptOrderText(cust.Address, r.encryptionKey, orderRef),
				cust.City, cust.Zip,
				cust.ShippingName,
				auth.EncryptOrderText(cust.ShippingPhone, r.encryptionKey, orderRef),
				auth.EncryptOrderText(cust.ShippingAddress, r.encryptionKey, orderRef),
				cust.ShippingCity, cust.ShippingZip,
				deliveryInstructions, now, internalID,
			); err != nil {
				return err
			}
		} else if deliveryInstructions != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE orders SET delivery_instructions = ?, updated_at = ? WHERE id = ?`, *deliveryInstructions, now, internalID); err != nil {
				return err
			}
		}

		return appendOrderHistoryTx(
			ctx, tx, internalID, curStatus, curStatus, curPayStatus, "EDITED_CUSTOMER",
			actor, "", "Customer / shipping details updated prior to dispatch", nil, now,
		)
	})
	if err != nil {
		return nil, err
	}
	return r.FindOrderByRef(ctx, orderRef, false, "")
}

// UpdateOrderItemsTx enforces CanEditItems (pre-ship & unpaid Website orders only), adjusts stock by net delta,
// recalculates authoritative order totals, and records an EDITED_ITEMS audit entry.
func (r *OrderRepository) UpdateOrderItemsTx(
	ctx context.Context,
	orderRef string,
	items []domain.OrderItem,
	shippingFee *float64,
	orderDiscount *float64,
	actor domain.OrderActor,
) (*domain.Order, error) {
	now := time.Now().UTC()
	if len(items) == 0 {
		return nil, fmt.Errorf("order must contain at least one item")
	}

	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		var curStatus, curPayStatus, curSource, stockRef string
		var curShipping, curDiscount, curFee, curTotal float64
		var invoiceLocked bool
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, status, payment_status, COALESCE(source_from,'Website'), COALESCE(stock_ref,''),
			        shipping_fee, discount, fee, total, invoice_locked
			 FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(&internalID, &curStatus, &curPayStatus, &curSource, &stockRef, &curShipping, &curDiscount, &curFee, &curTotal, &invoiceLocked); err != nil {
			return err
		}

		check := &domain.Order{
			OrderID:       orderRef,
			Status:        curStatus,
			PaymentStatus: curPayStatus,
			From:          curSource,
			InvoiceLocked: invoiceLocked,
		}
		if err := domain.CanEditItems(check); err != nil {
			return err
		}

		// Load old quantities for stock delta
		oldQty := map[string]int{}
		oldRows, err := tx.QueryContext(ctx, `SELECT item_ref, COALESCE(variant_ref,''), COALESCE(size,''), quantity FROM order_items WHERE order_id = ?`, internalID)
		if err != nil {
			return err
		}
		for oldRows.Next() {
			var iRef, vRef, sz string
			var q int
			if oldRows.Scan(&iRef, &vRef, &sz, &q) == nil {
				oldQty[orderItemKey(iRef, vRef, sz)] += q
			}
		}
		_ = oldRows.Close()

		newQty := map[string]int{}
		var itemsGross, itemDiscounts float64
		for idx := range items {
			it := &items[idx]
			if it.Quantity <= 0 {
				return fmt.Errorf("item quantity must be greater than 0")
			}
			if it.BuyingPrice == 0 && it.ItemID != "" {
				_ = tx.QueryRowContext(ctx, `SELECT buying_price FROM products WHERE ref = ? LIMIT 1`, it.ItemID).Scan(&it.BuyingPrice)
			}
			newQty[orderItemKey(it.ItemID, it.VariantID, it.Size)] += it.Quantity
			itemsGross += it.Price * float64(it.Quantity)
			itemDiscounts += it.Discount
		}

		if stockRef == "" {
			stockRef = r.LookupOnlineStockRef(ctx)
		}

		// Apply stock deltas atomically
		allKeys := map[string]struct{}{}
		for k := range oldQty {
			allKeys[k] = struct{}{}
		}
		for k := range newQty {
			allKeys[k] = struct{}{}
		}
		for k := range allKeys {
			delta := newQty[k] - oldQty[k]
			if delta == 0 {
				continue
			}
			parts := strings.Split(k, "::")
			if len(parts) != 3 {
				continue
			}
			if delta > 0 {
				if _, err := DeductStockTx(ctx, tx, parts[0], parts[1], parts[2], stockRef, delta); err != nil {
					return err
				}
			} else {
				if err := RestoreStockTx(ctx, tx, parts[0], parts[1], parts[2], stockRef, -delta, false); err != nil {
					return err
				}
			}
		}

		ship := curShipping
		if shippingFee != nil && *shippingFee >= 0 {
			ship = round2Money(*shippingFee)
		}
		disc := itemDiscounts
		if orderDiscount != nil && *orderDiscount >= 0 {
			disc = round2Money(*orderDiscount)
		} else if curDiscount > itemDiscounts {
			disc = curDiscount
		}
		// Authoritative total (never double-subtracting item discounts!)
		netItems := math.Max(0, itemsGross-disc)
		newTotal := round2Money(netItems + ship + curFee)

		if _, err := tx.ExecContext(ctx, `DELETE FROM order_items WHERE order_id = ?`, internalID); err != nil {
			return err
		}
		for _, it := range items {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO order_items (order_id, item_ref, variant_ref, name, variant_name, size, quantity, price, buying_price, discount, thumbnail, item_type, brand, category, weight, max_quantity, combo_ref, combo_name, is_combo_item)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				internalID, it.ItemID, emptyToNull(it.VariantID), emptyToNull(it.Name), emptyToNull(it.VariantName),
				emptyToNull(it.Size), it.Quantity, it.Price, it.BuyingPrice, it.Discount, emptyToNull(it.Thumbnail),
				emptyToNull(it.ItemType), emptyToNull(it.Brand), emptyToNull(it.Category), it.Weight, it.MaxQuantity,
				emptyToNull(it.ComboID), emptyToNull(it.ComboName), boolToTinyInt(it.IsComboItem),
			); err != nil {
				return err
			}
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE orders SET total = ?, net_total = ?, discount = ?, shipping_fee = ?, updated_at = ? WHERE id = ?`,
			newTotal, newTotal, round2Money(disc), ship, now, internalID,
		); err != nil {
			return err
		}

		return appendOrderHistoryTx(
			ctx, tx, internalID, curStatus, curStatus, curPayStatus, "EDITED_ITEMS",
			actor, "", fmt.Sprintf("Order items updated before dispatch (Total: %.2f -> %.2f)", curTotal, newTotal),
			map[string]any{"previousTotal": curTotal, "newTotal": newTotal, "itemCount": len(items)}, now,
		)
	})
	if err != nil {
		return nil, err
	}
	return r.FindOrderByRef(ctx, orderRef, false, "")
}

// ==================== Read Queries for Returns & Credit Notes ====================

func (r *OrderRepository) ListOrderReturns(ctx context.Context, orderRef string) ([]domain.OrderReturn, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT r.id, r.ref, r.order_ref, r.return_type, r.status, COALESCE(r.reason,''), COALESCE(r.notes,''),
		        r.return_total, r.refund_amount, r.restocked_qty, r.damaged_qty, COALESCE(r.stock_ref,''),
		        COALESCE(r.processed_by,''), COALESCE(r.processed_by_name,''),
		        COALESCE((SELECT cn.ref FROM credit_notes cn WHERE cn.return_id = r.id ORDER BY cn.id ASC LIMIT 1), ''),
		        r.created_at, r.updated_at
		 FROM order_returns r
		 WHERE r.order_ref = ?
		 ORDER BY r.created_at DESC`,
		orderRef,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.OrderReturn, 0)
	idMap := make(map[uint64]int)
	idArgs := make([]any, 0)
	for rows.Next() {
		var internalID uint64
		var ret domain.OrderReturn
		var crAt, upAt sql.NullTime
		if err := rows.Scan(
			&internalID, &ret.ID, &ret.OrderID, &ret.ReturnType, &ret.Status, &ret.Reason, &ret.Notes,
			&ret.ReturnTotal, &ret.RefundAmount, &ret.RestockedQty, &ret.DamagedQty, &ret.StockID,
			&ret.ProcessedBy, &ret.ProcessedByName, &ret.CreditNoteID, &crAt, &upAt,
		); err != nil {
			return nil, err
		}
		ret.CreatedAt = formatTime(crAt)
		ret.UpdatedAt = formatTime(upAt)
		ret.Items = []domain.OrderReturnItem{}
		idMap[internalID] = len(list)
		idArgs = append(idArgs, internalID)
		list = append(list, ret)
	}
	if err := rows.Err(); err != nil || len(idArgs) == 0 {
		return list, err
	}

	itemRows, err := r.db.QueryContext(
		ctx,
		`SELECT return_id, item_ref, COALESCE(variant_ref,''), COALESCE(name,''), COALESCE(variant_name,''), COALESCE(size,''),
		        quantity, unit_price, buying_price, discount, line_total, item_condition, restocked, COALESCE(stock_ref,'')
		 FROM order_return_items WHERE return_id IN (`+placeholders(len(idArgs))+`) ORDER BY id ASC`,
		idArgs...,
	)
	if err != nil {
		return nil, err
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var retID uint64
		var it domain.OrderReturnItem
		var restockedInt int
		if itemRows.Scan(
			&retID, &it.ItemID, &it.VariantID, &it.Name, &it.VariantName, &it.Size,
			&it.Quantity, &it.UnitPrice, &it.BuyingPrice, &it.Discount, &it.LineTotal,
			&it.Condition, &restockedInt, &it.StockID,
		) == nil {
			it.Restocked = restockedInt == 1
			if idx, ok := idMap[retID]; ok {
				list[idx].Items = append(list[idx].Items, it)
			}
		}
	}
	return list, itemRows.Err()
}

func (r *OrderRepository) FindReturnByRef(ctx context.Context, ref string) (*domain.OrderReturn, error) {
	var orderRef string
	if err := r.db.QueryRowContext(ctx, `SELECT order_ref FROM order_returns WHERE ref = ? LIMIT 1`, ref).Scan(&orderRef); err != nil {
		return nil, err
	}
	list, err := r.ListOrderReturns(ctx, orderRef)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == ref {
			return &list[i], nil
		}
	}
	return nil, sql.ErrNoRows
}

func (r *OrderRepository) ListOrderCreditNotes(ctx context.Context, orderRef string) ([]domain.CreditNote, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, order_ref, COALESCE(return_ref,''), COALESCE(exchange_ref,''),
		        type, amount, refund_method, COALESCE(bank_account_ref,''), COALESCE(bank_account_name,''),
		        COALESCE(reference_no,''), COALESCE(reason,''), COALESCE(notes,''), status,
		        COALESCE(issued_by,''), COALESCE(issued_by_name,''), created_at, updated_at
		 FROM credit_notes
		 WHERE order_ref = ?
		 ORDER BY created_at DESC`,
		orderRef,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.CreditNote, 0)
	for rows.Next() {
		var cn domain.CreditNote
		var crAt, upAt sql.NullTime
		if err := rows.Scan(
			&cn.ID, &cn.OrderID, &cn.ReturnID, &cn.ExchangeID,
			&cn.Type, &cn.Amount, &cn.RefundMethod, &cn.BankAccountID, &cn.BankAccountName,
			&cn.ReferenceNo, &cn.Reason, &cn.Notes, &cn.Status,
			&cn.IssuedBy, &cn.IssuedByName, &crAt, &upAt,
		); err != nil {
			return nil, err
		}
		cn.CreatedAt = formatTime(crAt)
		cn.UpdatedAt = formatTime(upAt)
		list = append(list, cn)
	}
	return list, rows.Err()
}

func (r *OrderRepository) FindCreditNoteByRef(ctx context.Context, ref string) (*domain.CreditNote, error) {
	var cn domain.CreditNote
	var crAt, upAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, order_ref, COALESCE(return_ref,''), COALESCE(exchange_ref,''),
		        type, amount, refund_method, COALESCE(bank_account_ref,''), COALESCE(bank_account_name,''),
		        COALESCE(reference_no,''), COALESCE(reason,''), COALESCE(notes,''), status,
		        COALESCE(issued_by,''), COALESCE(issued_by_name,''), created_at, updated_at
		 FROM credit_notes WHERE ref = ? LIMIT 1`,
		ref,
	).Scan(
		&cn.ID, &cn.OrderID, &cn.ReturnID, &cn.ExchangeID,
		&cn.Type, &cn.Amount, &cn.RefundMethod, &cn.BankAccountID, &cn.BankAccountName,
		&cn.ReferenceNo, &cn.Reason, &cn.Notes, &cn.Status,
		&cn.IssuedBy, &cn.IssuedByName, &crAt, &upAt,
	)
	if err != nil {
		return nil, err
	}
	cn.CreatedAt = formatTime(crAt)
	cn.UpdatedAt = formatTime(upAt)
	return &cn, nil
}
