package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"server/internal/apperror"
	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
)

// OrderExists reports whether an order with the given ref already exists.
func (r *OrderRepository) OrderExists(ctx context.Context, orderRef string) (bool, error) {
	var count int
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE ref = ?`, orderRef).Scan(&count)
	return count > 0, err
}

// FindOrdersByUserRef returns recent orders associated with a customer user ref.
func (r *OrderRepository) FindOrdersByUserRef(ctx context.Context, userRef string, limit int) ([]domain.Order, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT o.id, o.ref, o.user_ref, COALESCE(o.payment_id,''), o.payment_status, COALESCE(o.payment_method,''), COALESCE(o.payment_method_ref,''),
		        o.total, o.paid_amount, o.refunded_amount, o.net_total, o.invoice_locked,
		        o.discount, o.shipping_fee, o.transaction_fee_charge, o.fee, o.status,
		        COALESCE(o.source_from,''), COALESCE(o.source_name,''), COALESCE(o.store_name,''), COALESCE(o.stock_ref,''),
		        o.customer_ref, o.customer_name, o.customer_email, o.customer_phone, o.customer_address, o.customer_city, o.customer_zip,
		        o.shipping_name, o.shipping_phone, o.shipping_address, o.shipping_city, o.shipping_zip, o.delivery_instructions,
		        COALESCE(o.coupon_code,''), COALESCE(o.applied_coupon_ref,''), COALESCE(o.applied_promotion_ref,''), o.applied_promotion_refs,
		        COALESCE(o.coupon_discount,0), COALESCE(o.promotion_discount,0), o.exchange_refs,
		        COALESCE(o.tracking_number,''), COALESCE(o.courier,''), o.estimated_delivery,
		        o.shipped_at, o.delivered_at, o.completed_at, o.cancelled_at, COALESCE(o.cancel_reason,''), COALESCE(o.cancellation_notes,''),
		        o.restocked, o.restocked_at, COALESCE(o.return_reason,''), COALESCE(o.return_notes,''),
		        COALESCE(o.risk_status,''), o.ipqs_fraud_score, COALESCE(o.ipqs_risk_level,''), COALESCE(o.ipqs_line_type,''), o.ipqs_reasons,
		        o.delivery_fee_prepaid, COALESCE(o.delivery_fee_txn_id,''), o.created_at, o.updated_at
		 FROM orders o
		 WHERE o.user_ref = ? OR o.customer_ref = ?
		 ORDER BY o.created_at DESC LIMIT ?`,
		userRef, userRef, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	orders := make([]domain.Order, 0)
	orderIDs := make([]uint64, 0)
	idxMap := make(map[uint64]int)
	for rows.Next() {
		var internalID uint64
		var o domain.Order
		var uRef, custRef, custName, custEmail, custPhone, custAddr, custCity, custZip sql.NullString
		var shipName, shipPhone, shipAddr, shipCity, shipZip, deliveryInstr sql.NullString
		var appPromoIDsRaw, exRefsRaw, ipqsReasonsRaw []byte
		var ipqsScore sql.NullFloat64
		var estDeliv, shippedAt, deliveredAt, completedAt, cancelledAt, restockedAt, crAt, upAt sql.NullTime
		var invoiceLockedInt int

		if err := rows.Scan(
			&internalID, &o.OrderID, &uRef, &o.PaymentID, &o.PaymentStatus, &o.PaymentMethod, &o.PaymentMethodID,
			&o.Total, &o.PaidAmount, &o.RefundedAmount, &o.NetTotal, &invoiceLockedInt,
			&o.Discount, &o.ShippingFee, &o.TransactionFeeCharge, &o.Fee, &o.Status,
			&o.From, &o.SourceName, &o.StoreName, &o.StockID,
			&custRef, &custName, &custEmail, &custPhone, &custAddr, &custCity, &custZip,
			&shipName, &shipPhone, &shipAddr, &shipCity, &shipZip, &deliveryInstr,
			&o.CouponCode, &o.AppliedCouponID, &o.AppliedPromotionID, &appPromoIDsRaw,
			&o.CouponDiscount, &o.PromotionDiscount, &exRefsRaw,
			&o.TrackingNumber, &o.Courier, &estDeliv,
			&shippedAt, &deliveredAt, &completedAt, &cancelledAt, &o.CancelReason, &o.CancellationNotes,
			&o.Restocked, &restockedAt, &o.ReturnReason, &o.ReturnNotes,
			&o.RiskStatus, &ipqsScore, &o.IPQSRiskLevel, &o.IPQSLineType, &ipqsReasonsRaw,
			&o.DeliveryFeePrepaid, &o.DeliveryFeeTxnID, &crAt, &upAt,
		); err != nil {
			return nil, err
		}
		o.ID = o.OrderID
		o.InvoiceLocked = invoiceLockedInt == 1
		o.DeliveryInstructions = nullStringValue(deliveryInstr)
		if uRef.Valid {
			v := uRef.String
			o.UserID = &v
		}
		o.IPQSFraudScore = nullFloatPtr(ipqsScore)
		unmarshalJSONSlice(appPromoIDsRaw, &o.AppliedPromotionIDs)
		unmarshalJSONSlice(exRefsRaw, &o.ExchangeIDs)
		unmarshalJSONSlice(ipqsReasonsRaw, &o.IPQSReasons)
		o.EstimatedDelivery = formatTime(estDeliv)
		o.ShippedAt = formatTime(shippedAt)
		o.DeliveredAt = formatTime(deliveredAt)
		o.CompletedAt = formatTime(completedAt)
		o.CancelledAt = formatTime(cancelledAt)
		o.RestockedAt = formatTime(restockedAt)
		o.CreatedAt = formatTime(crAt)
		o.UpdatedAt = formatTime(upAt)
		domain.ComputeOrderFinancials(&o)

		if custName.Valid || custPhone.Valid || custEmail.Valid || custAddr.Valid {
			o.Customer = &domain.Customer{
				ID:              nullStringValue(custRef),
				Name:            nullStringValue(custName),
				Email:           auth.DecryptOrderText(nullStringValue(custEmail), r.encryptionKey, o.OrderID),
				Phone:           auth.DecryptOrderText(nullStringValue(custPhone), r.encryptionKey, o.OrderID),
				Address:         auth.DecryptOrderText(nullStringValue(custAddr), r.encryptionKey, o.OrderID),
				City:            nullStringValue(custCity),
				Zip:             nullStringValue(custZip),
				ShippingName:    nullStringValue(shipName),
				ShippingPhone:   auth.DecryptOrderText(nullStringValue(shipPhone), r.encryptionKey, o.OrderID),
				ShippingAddress: auth.DecryptOrderText(nullStringValue(shipAddr), r.encryptionKey, o.OrderID),
				ShippingCity:    nullStringValue(shipCity),
				ShippingZip:     nullStringValue(shipZip),
			}
		}
		o.Items = []domain.OrderItem{}
		o.PaymentReceived = []domain.OrderPayment{}
		idxMap[internalID] = len(orders)
		orderIDs = append(orderIDs, internalID)
		orders = append(orders, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(orderIDs) > 0 {
		if err := r.hydrateOrderChildren(ctx, orders, orderIDs, idxMap); err != nil {
			return nil, err
		}
	}
	return orders, nil
}

// preloadItemBuyingPrices reads missing unit buying_price values outside the write transaction
// so plain SELECTs never open an early REPEATABLE-READ snapshot before FOR UPDATE stock locks.
func (r *OrderRepository) preloadItemBuyingPrices(ctx context.Context, items []domain.OrderItem) []float64 {
	prices := make([]float64, len(items))
	for i, it := range items {
		prices[i] = it.BuyingPrice
		if prices[i] == 0 && it.ItemID != "" {
			_ = r.db.QueryRowContext(ctx, `SELECT buying_price FROM products WHERE ref = ? LIMIT 1`, it.ItemID).Scan(&prices[i])
		}
	}
	return prices
}

func sortedUniqueNonEmptyRefs(refs []string) []string {
	if len(refs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(refs))
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref == "" {
			continue
		}
		if _, ok := seen[ref]; !ok {
			seen[ref] = struct{}{}
			out = append(out, ref)
		}
	}
	sort.Strings(out)
	return out
}

func applyPromotionsTx(ctx context.Context, tx *sql.Tx, promoRefs []string) error {
	for _, promoRef := range promoRefs {
		resPrm, err := tx.ExecContext(
			ctx,
			`UPDATE promotions SET usage_count = usage_count + 1, updated_at = UTC_TIMESTAMP(3)
			 WHERE ref = ? AND is_active = 1 AND is_deleted = 0
			   AND (usage_limit IS NULL OR usage_limit <= 0 OR usage_count < usage_limit)`,
			promoRef,
		)
		if err != nil {
			return err
		}
		if aff, _ := resPrm.RowsAffected(); aff == 0 {
			return apperror.Conflict("A promotion in your bag just reached its usage limit — please review your updated checkout and try again.")
		}
	}
	return nil
}

// CreateWebsiteOrderTx deducts stock, persists a website order with encrypted PII, and records coupon/promo usage.
func (r *OrderRepository) CreateWebsiteOrderTx(ctx context.Context, o domain.Order, couponTrackingUser string) (*domain.Order, error) {
	// Resolve read-only master lookups and buying prices before beginning the transaction so no
	// plain SELECT opens a REPEATABLE-READ snapshot before FOR UPDATE locks are acquired.
	var stockID any
	if o.StockID != "" {
		var stID uint64
		if r.db.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? AND status = 1 AND is_deleted = 0 LIMIT 1`, o.StockID).Scan(&stID) == nil {
			stockID = stID
		}
	}
	if stockID == nil {
		return nil, fmt.Errorf("active online stock location not found")
	}

	var uID any
	var uRef string
	if o.UserID != nil && *o.UserID != "" {
		uRef = *o.UserID
		var internalUID uint64
		if r.db.QueryRowContext(ctx, `SELECT id FROM users WHERE ref = ? LIMIT 1`, uRef).Scan(&internalUID) == nil {
			uID = internalUID
		}
	}

	buyingPrices := r.preloadItemBuyingPrices(ctx, o.Items)
	itemOrder := sortOrderItemIndices(o.Items)
	promoRefs := sortedUniqueNonEmptyRefs(o.AppliedPromotionIDs)

	payStatus := o.PaymentStatus
	if payStatus == "" {
		payStatus = "Pending"
	}
	status := o.Status
	if status == "" {
		status = "Pending"
	}
	srcName := o.SourceName
	if srcName == "" {
		srcName = "Website"
	}
	storeName := o.StoreName
	if storeName == "" {
		storeName = "Online Store"
	}

	var cRef, cName, cEmail, cPhone, cAddr, cCity, cZip any
	var sName, sPhone, sAddr, sCity, sZip any
	var rawEmail, rawPhone, rawShipPhone, custTrackingID string
	if o.Customer != nil {
		cRef = emptyToNull(o.Customer.ID)
		cName = emptyToNull(o.Customer.Name)
		rawEmail = o.Customer.Email
		rawPhone = o.Customer.Phone
		rawShipPhone = o.Customer.ShippingPhone
		custTrackingID = strings.TrimSpace(o.Customer.ID)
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
	promoRefsJSON := marshalJSONOrNull(o.AppliedPromotionIDs)
	ipqsReasonsJSON := marshalJSONOrNull(o.IPQSReasons)

	paidAmount := 0.0
	invoiceLocked := 0
	if strings.EqualFold(payStatus, domain.PaymentStatusPaid) {
		paidAmount = round2Money(o.Total)
		invoiceLocked = 1
	}

	plainEmail := strings.TrimSpace(rawEmail)
	plainPhone := firstNonEmptyRepo(rawPhone, rawShipPhone)
	chkUser := firstNonEmptyRepo(uRef, custTrackingID)
	sysActor := domain.OrderActor{Ref: uRef, Name: "Website Checkout", Role: "Customer"}

	now := time.Now().UTC()
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		// 1. Acquire all contended row locks (products/stock -> coupon -> promotions) in deterministic order
		// before running any plain SELECTs, preventing MariaDB REPEATABLE-READ snapshot conflicts (1020).
		for _, idx := range itemOrder {
			it := o.Items[idx]
			if _, err := DeductStockTx(ctx, tx, it.ItemID, it.VariantID, it.Size, o.StockID, it.Quantity); err != nil {
				return err
			}
		}

		var couponID uint64
		var perUserLimit sql.NullInt64
		var firstOrderOnly bool
		if o.AppliedCouponID != "" {
			var usageLimit sql.NullInt64
			var isActive, isDeleted bool
			var couponStatus string
			err := tx.QueryRowContext(
				ctx,
				`SELECT id, usage_limit, per_user_limit, first_order_only, status, is_active, is_deleted
				 FROM coupons WHERE ref = ? FOR UPDATE`,
				o.AppliedCouponID,
			).Scan(&couponID, &usageLimit, &perUserLimit, &firstOrderOnly, &couponStatus, &isActive, &isDeleted)
			if err == sql.ErrNoRows || isDeleted || !isActive || strings.EqualFold(couponStatus, "INACTIVE") {
				return apperror.BadRequest("Coupon is no longer available")
			}
			if err != nil {
				return err
			}
		}

		if len(promoRefs) > 0 {
			if err := applyPromotionsTx(ctx, tx, promoRefs); err != nil {
				return err
			}
		}

		// 2. Verify per-customer coupon eligibility and atomically consume the coupon allowance
		// while the coupon row lock is already held.
		if couponID > 0 {
			if firstOrderOnly && (isTrackableUserRef(chkUser) || plainEmail != "" || plainPhone != "") {
				hasPrior, err := hasPriorOrderDB(ctx, tx, r.encryptionKey, o.OrderID, chkUser, plainEmail, plainPhone)
				if err != nil {
					return err
				}
				if hasPrior {
					return apperror.BadRequest("Coupon Invalid: This coupon is only valid for first-time orders")
				}
			}
			if perUserLimit.Valid && perUserLimit.Int64 > 0 {
				cnt, err := countCouponUsageForCustomerDB(ctx, tx, r.encryptionKey, o.OrderID, o.AppliedCouponID, chkUser, plainEmail, plainPhone)
				if err != nil {
					return err
				}
				if cnt >= int(perUserLimit.Int64) {
					return apperror.BadRequest("Coupon Invalid: You have already used this coupon")
				}
			}

			resCpn, err := tx.ExecContext(
				ctx,
				`UPDATE coupons SET usage_count = usage_count + 1, updated_at = UTC_TIMESTAMP(3)
				 WHERE id = ? AND is_active = 1 AND is_deleted = 0
				   AND (usage_limit IS NULL OR usage_limit <= 0 OR usage_count < usage_limit)`,
				couponID,
			)
			if err != nil {
				return err
			}
			if aff, _ := resCpn.RowsAffected(); aff == 0 {
				return apperror.BadRequest("Coupon Invalid: Coupon usage limit reached")
			}
		}

		// 3. Persist the order, items, payments, audit history, and coupon usage record.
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
			    coupon_code, applied_coupon_ref, applied_promotion_ref, applied_promotion_refs,
			    coupon_discount, promotion_discount,
			    risk_status, ipqs_fraud_score, ipqs_risk_level, ipqs_line_type, ipqs_reasons,
			    delivery_fee_prepaid, delivery_fee_txn_id, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, 'Website', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			o.OrderID, uID, emptyToNull(uRef), emptyToNull(o.PaymentID), payStatus, emptyToNull(o.PaymentMethod), emptyToNull(o.PaymentMethodID),
			round2Money(o.Total), paidAmount, round2Money(o.Total), invoiceLocked,
			round2Money(o.Discount), round2Money(o.ShippingFee), round2Money(o.TransactionFeeCharge), round2Money(o.Fee), status,
			srcName, storeName, stockID, emptyToNull(o.StockID),
			cRef, cName, cEmail, cPhone, cEmailHash, cPhoneHash, cAddr, cCity, cZip,
			sName, sPhone, sPhoneHash, sAddr, sCity, sZip, emptyToNull(o.DeliveryInstructions),
			emptyToNull(o.CouponCode), emptyToNull(o.AppliedCouponID), emptyToNull(o.AppliedPromotionID), promoRefsJSON,
			o.CouponDiscount, o.PromotionDiscount,
			emptyToNull(o.RiskStatus), floatPtrToAny(o.IPQSFraudScore), emptyToNull(o.IPQSRiskLevel), emptyToNull(o.IPQSLineType), ipqsReasonsJSON,
			boolToTinyInt(o.DeliveryFeePrepaid), emptyToNull(o.DeliveryFeeTxnID), now, now,
		)
		if err != nil {
			return err
		}
		orderInternalID, _ := res.LastInsertId()

		for i, it := range o.Items {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO order_items (order_id, item_ref, variant_ref, name, variant_name, size, quantity, price, buying_price, discount, thumbnail, item_type, brand, category, weight, max_quantity, combo_ref, combo_name, is_combo_item)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				orderInternalID, it.ItemID, emptyToNull(it.VariantID), emptyToNull(it.Name), emptyToNull(it.VariantName),
				emptyToNull(it.Size), it.Quantity, it.Price, buyingPrices[i], it.Discount, emptyToNull(it.Thumbnail),
				emptyToNull(it.ItemType), emptyToNull(it.Brand), emptyToNull(it.Category), it.Weight, it.MaxQuantity,
				emptyToNull(it.ComboID), emptyToNull(it.ComboName), boolToTinyInt(it.IsComboItem),
			); err != nil {
				return err
			}
		}

		if paidAmount > 0 {
			if err := appendOrderPaymentTx(ctx, tx, uint64(orderInternalID), o.OrderID, domain.OrderPayment{
				ID:              o.PaymentID,
				PaymentType:     "SALE",
				PaymentMethod:   o.PaymentMethod,
				PaymentMethodID: o.PaymentMethodID,
				Amount:          paidAmount,
			}, sysActor, now); err != nil {
				return err
			}
		}

		if err := appendOrderHistoryTx(
			ctx, tx, uint64(orderInternalID), "", status, payStatus, "CREATED",
			sysActor, "", fmt.Sprintf("Website order placed (%s)", o.PaymentMethod),
			map[string]any{"source": "Website", "sourceName": srcName, "paymentMethod": o.PaymentMethod, "total": o.Total}, now,
		); err != nil {
			return err
		}

		if couponID > 0 {
			resCU, err := tx.ExecContext(
				ctx,
				`INSERT INTO coupon_usage (ref, coupon_id, user_ref, order_ref, discount_applied, used_at) VALUES (?, ?, ?, ?, ?, ?)`,
				auth.NewTempRef(), couponID, couponTrackingUser, o.OrderID, o.CouponDiscount, now,
			)
			if err != nil {
				return err
			}
			cuID, _ := resCU.LastInsertId()
			if _, err := database.AssignRefTx(ctx, tx, "coupon_usage", cuID, auth.RefPrefixCouponUsage); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.FindOrderByRef(ctx, o.OrderID, false, "")
}

// UpdateOrderPaymentTx updates payment status/id on PayHere or Koko webhook confirmation
// and returns (order, newlyPaid, err) so duplicate gateway webhooks stay idempotent.
func (r *OrderRepository) UpdateOrderPaymentTx(ctx context.Context, orderRef, paymentID, paymentStatus string) (*domain.Order, bool, error) {
	now := time.Now().UTC()
	newlyPaid := false
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		var curStatus, curPayStatus, payMethod, payMethodRef string
		var total, curPaid float64
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, status, COALESCE(payment_status, ''), COALESCE(payment_method,''), COALESCE(payment_method_ref,''), total, paid_amount
			 FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(&internalID, &curStatus, &curPayStatus, &payMethod, &payMethodRef, &total, &curPaid); err != nil {
			return err
		}
		alreadyPaid := strings.EqualFold(curPayStatus, "Paid")
		if strings.EqualFold(paymentStatus, "Paid") && !alreadyPaid {
			newlyPaid = true
		}
		// Never downgrade an already-Paid order or clobber its confirmed payment_id on out-of-order/replay webhooks.
		nextPayStatus := domain.NormalizePaymentStatus(paymentStatus)
		effectivePaymentID := paymentID
		if alreadyPaid {
			effectivePaymentID = ""
			if !strings.EqualFold(nextPayStatus, "Paid") {
				nextPayStatus = curPayStatus
			}
		}
		newStatus := curStatus
		if strings.EqualFold(nextPayStatus, "Paid") && strings.EqualFold(curStatus, "Pending") {
			newStatus = domain.OrderStatusProcessing
		}
		newPaid := curPaid
		invoiceLocked := 0
		if strings.EqualFold(nextPayStatus, "Paid") {
			if newPaid < total {
				newPaid = round2Money(total)
			}
			invoiceLocked = 1
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE orders SET payment_id = COALESCE(NULLIF(?,''), payment_id), payment_status = ?, paid_amount = ?, invoice_locked = GREATEST(invoice_locked, ?), status = ?, updated_at = ? WHERE id = ?`,
			effectivePaymentID, nextPayStatus, newPaid, invoiceLocked, newStatus, now, internalID,
		); err != nil {
			return err
		}

		ipgActor := domain.OrderActor{Name: "Payment Gateway", Role: "System"}
		if newlyPaid {
			delta := round2Money(total - curPaid)
			if delta <= 0 {
				delta = round2Money(total)
			}
			if err := appendOrderPaymentTx(ctx, tx, internalID, orderRef, domain.OrderPayment{
				ID:              paymentID,
				PaymentType:     "SALE",
				PaymentMethod:   payMethod,
				PaymentMethodID: payMethodRef,
				Amount:          delta,
				ReferenceID:     paymentID,
				Notes:           "Online IPG payment confirmed",
			}, ipgActor, now); err != nil {
				return err
			}
			_ = appendOrderHistoryTx(
				ctx, tx, internalID, curStatus, newStatus, nextPayStatus, "PAYMENT_RECORDED",
				ipgActor, "", "Online payment confirmed via payment gateway",
				map[string]any{"paymentId": paymentID, "amount": delta, "paymentMethod": payMethod}, now,
			)
		} else if !strings.EqualFold(nextPayStatus, curPayStatus) || !strings.EqualFold(newStatus, curStatus) {
			action := "STATUS_CHANGE"
			if strings.EqualFold(nextPayStatus, "Failed") {
				action = "PAYMENT_FAILED"
			}
			_ = appendOrderHistoryTx(ctx, tx, internalID, curStatus, newStatus, nextPayStatus, action, ipgActor, "", "Gateway callback received", map[string]any{"paymentId": paymentID}, now)
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	order, err := r.FindOrderByRef(ctx, orderRef, false, "")
	return order, newlyPaid, err
}

// MarkDeliveryFeePrepaidTx marks high-risk COD prepaid delivery fee as paid and returns
// (order, newlyPrepaid, err) so repeated webhooks do not emit duplicate notifications.
func (r *OrderRepository) MarkDeliveryFeePrepaidTx(ctx context.Context, orderRef, paymentID string) (*domain.Order, bool, error) {
	now := time.Now().UTC()
	newlyPrepaid := false
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		var wasPrepaid bool
		var curStatus, curPayStatus string
		var total, shippingFee, curPaid float64
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, delivery_fee_prepaid, status, payment_status, total, shipping_fee, paid_amount
			 FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(&internalID, &wasPrepaid, &curStatus, &curPayStatus, &total, &shippingFee, &curPaid); err != nil {
			return err
		}
		newlyPrepaid = !wasPrepaid

		newStatus := curStatus
		if strings.EqualFold(curStatus, domain.OrderStatusPending) {
			newStatus = domain.OrderStatusProcessing
		}
		newPaid := curPaid
		newPayStatus := curPayStatus
		if newlyPrepaid && shippingFee > 0 {
			newPaid = round2Money(curPaid + shippingFee)
			if newPaid+0.005 >= total {
				newPayStatus = domain.PaymentStatusPaid
			} else if newPaid > 0 {
				newPayStatus = domain.PaymentStatusPartiallyPaid
			}
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE orders SET
			    delivery_fee_prepaid = 1,
			    delivery_fee_txn_id = COALESCE(NULLIF(?,''), delivery_fee_txn_id),
			    paid_amount = ?,
			    payment_status = ?,
			    status = ?,
			    updated_at = ?
			 WHERE id = ?`,
			paymentID, newPaid, newPayStatus, newStatus, now, internalID,
		); err != nil {
			return err
		}

		if newlyPrepaid {
			ipgActor := domain.OrderActor{Name: "Payment Gateway", Role: "System"}
			if shippingFee > 0 {
				_ = appendOrderPaymentTx(ctx, tx, internalID, orderRef, domain.OrderPayment{
					ID:            paymentID,
					PaymentType:   "DELIVERY_FEE",
					PaymentMethod: "PayHere (Delivery Fee)",
					Amount:        round2Money(shippingFee),
					ReferenceID:   paymentID,
					Notes:         "Prepaid delivery fee collected for high-risk COD order",
				}, ipgActor, now)
			}
			_ = appendOrderHistoryTx(
				ctx, tx, internalID, curStatus, newStatus, newPayStatus, "PAYMENT_RECORDED",
				ipgActor, "", "Prepaid COD delivery fee verified; order moved to Processing",
				map[string]any{"deliveryFeeTxnId": paymentID, "amount": shippingFee}, now,
			)
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	order, err := r.FindOrderByRef(ctx, orderRef, false, "")
	return order, newlyPrepaid, err
}

// LookupOnlineStockRef fetches an active, non-deleted `erp_settings.onlineStockId` or falls back to the first active stock ref.
func (r *OrderRepository) LookupOnlineStockRef(ctx context.Context) string {
	var raw []byte
	if r.db.QueryRowContext(ctx, `SELECT payload FROM app_settings WHERE ref = 'erp_settings' LIMIT 1`).Scan(&raw) == nil && len(raw) > 0 {
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			if s, ok := m["onlineStockId"].(string); ok && strings.TrimSpace(s) != "" {
				var activeRef string
				if r.db.QueryRowContext(ctx, `SELECT ref FROM stocks WHERE ref = ? AND status = 1 AND is_deleted = 0 LIMIT 1`, strings.TrimSpace(s)).Scan(&activeRef) == nil && activeRef != "" {
					return activeRef
				}
			}
		}
	}
	var stockRef string
	_ = r.db.QueryRowContext(ctx, `SELECT ref FROM stocks WHERE status = 1 AND is_deleted = 0 ORDER BY id ASC LIMIT 1`).Scan(&stockRef)
	return stockRef
}
