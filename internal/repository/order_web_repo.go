package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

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
		        o.total, o.discount, o.shipping_fee, o.transaction_fee_charge, o.fee, o.status,
		        COALESCE(o.source_from,''), COALESCE(o.source_name,''), COALESCE(o.store_name,''), COALESCE(o.stock_ref,''),
		        o.customer_ref, o.customer_name, o.customer_email, o.customer_phone, o.customer_address, o.customer_city, o.customer_zip,
		        o.shipping_name, o.shipping_phone, o.shipping_address, o.shipping_city, o.shipping_zip,
		        COALESCE(o.coupon_code,''), COALESCE(o.applied_coupon_ref,''), COALESCE(o.applied_promotion_ref,''), o.applied_promotion_refs,
		        COALESCE(o.coupon_discount,0), COALESCE(o.promotion_discount,0), o.exchange_refs,
		        COALESCE(o.tracking_number,''), COALESCE(o.courier,''), o.estimated_delivery,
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
		var shipName, shipPhone, shipAddr, shipCity, shipZip sql.NullString
		var appPromoIDsRaw, exRefsRaw, ipqsReasonsRaw []byte
		var ipqsScore sql.NullFloat64
		var estDeliv, restockedAt, crAt, upAt sql.NullTime

		if err := rows.Scan(
			&internalID, &o.OrderID, &uRef, &o.PaymentID, &o.PaymentStatus, &o.PaymentMethod, &o.PaymentMethodID,
			&o.Total, &o.Discount, &o.ShippingFee, &o.TransactionFeeCharge, &o.Fee, &o.Status,
			&o.From, &o.SourceName, &o.StoreName, &o.StockID,
			&custRef, &custName, &custEmail, &custPhone, &custAddr, &custCity, &custZip,
			&shipName, &shipPhone, &shipAddr, &shipCity, &shipZip,
			&o.CouponCode, &o.AppliedCouponID, &o.AppliedPromotionID, &appPromoIDsRaw,
			&o.CouponDiscount, &o.PromotionDiscount, &exRefsRaw,
			&o.TrackingNumber, &o.Courier, &estDeliv,
			&o.Restocked, &restockedAt, &o.ReturnReason, &o.ReturnNotes,
			&o.RiskStatus, &ipqsScore, &o.IPQSRiskLevel, &o.IPQSLineType, &ipqsReasonsRaw,
			&o.DeliveryFeePrepaid, &o.DeliveryFeeTxnID, &crAt, &upAt,
		); err != nil {
			return nil, err
		}
		o.ID = o.OrderID
		if uRef.Valid {
			v := uRef.String
			o.UserID = &v
		}
		o.IPQSFraudScore = nullFloatPtr(ipqsScore)
		unmarshalJSONSlice(appPromoIDsRaw, &o.AppliedPromotionIDs)
		unmarshalJSONSlice(exRefsRaw, &o.ExchangeIDs)
		unmarshalJSONSlice(ipqsReasonsRaw, &o.IPQSReasons)
		o.EstimatedDelivery = formatTime(estDeliv)
		o.RestockedAt = formatTime(restockedAt)
		o.CreatedAt = formatTime(crAt)
		o.UpdatedAt = formatTime(upAt)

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

// CreateWebsiteOrderTx deducts stock, persists a website order with encrypted PII, and records coupon/promo usage.
func (r *OrderRepository) CreateWebsiteOrderTx(ctx context.Context, o domain.Order, couponTrackingUser string) (*domain.Order, error) {
	now := time.Now().UTC()
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var stockID any
		if o.StockID != "" {
			var stID uint64
			if tx.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? LIMIT 1`, o.StockID).Scan(&stID) == nil {
				stockID = stID
			}
		}

		// Deduct inventory & enrich buying price per item
		for idx := range o.Items {
			it := &o.Items[idx]
			if it.BuyingPrice == 0 && it.ItemID != "" {
				_ = tx.QueryRowContext(ctx, `SELECT buying_price FROM products WHERE ref = ? LIMIT 1`, it.ItemID).Scan(&it.BuyingPrice)
			}
			if _, err := DeductStockTx(ctx, tx, it.ItemID, it.VariantID, it.Size, o.StockID, it.Quantity); err != nil {
				return err
			}
		}

		var uID any
		var uRef string
		if o.UserID != nil && *o.UserID != "" {
			uRef = *o.UserID
			var internalUID uint64
			if tx.QueryRowContext(ctx, `SELECT id FROM users WHERE ref = ? LIMIT 1`, uRef).Scan(&internalUID) == nil {
				uID = internalUID
			}
		}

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

		promoRefsJSON := marshalJSONOrNull(o.AppliedPromotionIDs)
		ipqsReasonsJSON := marshalJSONOrNull(o.IPQSReasons)

		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO orders (
			    ref, user_id, user_ref, payment_id, payment_status, payment_method, payment_method_ref,
			    total, discount, shipping_fee, transaction_fee_charge, fee, status,
			    source_from, source_name, store_name, stock_id, stock_ref,
			    customer_ref, customer_name, customer_email, customer_phone, customer_address, customer_city, customer_zip,
			    shipping_name, shipping_phone, shipping_address, shipping_city, shipping_zip,
			    coupon_code, applied_coupon_ref, applied_promotion_ref, applied_promotion_refs,
			    coupon_discount, promotion_discount,
			    risk_status, ipqs_fraud_score, ipqs_risk_level, ipqs_line_type, ipqs_reasons,
			    delivery_fee_prepaid, delivery_fee_txn_id, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'Website', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			o.OrderID, uID, emptyToNull(uRef), emptyToNull(o.PaymentID), payStatus, emptyToNull(o.PaymentMethod), emptyToNull(o.PaymentMethodID),
			o.Total, o.Discount, o.ShippingFee, o.TransactionFeeCharge, o.Fee, status,
			srcName, storeName, stockID, emptyToNull(o.StockID),
			cRef, cName, cEmail, cPhone, cAddr, cCity, cZip,
			sName, sPhone, sAddr, sCity, sZip,
			emptyToNull(o.CouponCode), emptyToNull(o.AppliedCouponID), emptyToNull(o.AppliedPromotionID), promoRefsJSON,
			o.CouponDiscount, o.PromotionDiscount,
			emptyToNull(o.RiskStatus), floatPtrToAny(o.IPQSFraudScore), emptyToNull(o.IPQSRiskLevel), emptyToNull(o.IPQSLineType), ipqsReasonsJSON,
			boolToTinyInt(o.DeliveryFeePrepaid), emptyToNull(o.DeliveryFeeTxnID), now, now,
		)
		if err != nil {
			return err
		}
		orderInternalID, _ := res.LastInsertId()

		for _, it := range o.Items {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO order_items (order_id, item_ref, variant_ref, name, variant_name, size, quantity, price, buying_price, discount, thumbnail, item_type, brand, category, weight, max_quantity, combo_ref, combo_name, is_combo_item)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				orderInternalID, it.ItemID, emptyToNull(it.VariantID), emptyToNull(it.Name), emptyToNull(it.VariantName),
				emptyToNull(it.Size), it.Quantity, it.Price, it.BuyingPrice, it.Discount, emptyToNull(it.Thumbnail),
				emptyToNull(it.ItemType), emptyToNull(it.Brand), emptyToNull(it.Category), it.Weight, it.MaxQuantity,
				emptyToNull(it.ComboID), emptyToNull(it.ComboName), boolToTinyInt(it.IsComboItem),
			); err != nil {
				return err
			}
		}

		if _, err := tx.ExecContext(ctx, `INSERT INTO order_status_history (order_id, status, changed_at) VALUES (?, ?, ?)`, orderInternalID, status, now); err != nil {
			return err
		}

		if o.AppliedCouponID != "" {
			var couponID uint64
			if tx.QueryRowContext(ctx, `SELECT id FROM coupons WHERE ref = ? LIMIT 1`, o.AppliedCouponID).Scan(&couponID) == nil {
				_, _ = tx.ExecContext(ctx, `UPDATE coupons SET usage_count = usage_count + 1, updated_at = UTC_TIMESTAMP(3) WHERE id = ?`, couponID)
				if resCU, err := tx.ExecContext(
					ctx,
					`INSERT INTO coupon_usage (ref, coupon_id, user_ref, order_ref, discount_applied, used_at) VALUES (?, ?, ?, ?, ?, ?)`,
					auth.NewTempRef(), couponID, couponTrackingUser, o.OrderID, o.CouponDiscount, now,
				); err == nil {
					cuID, _ := resCU.LastInsertId()
					_, _ = database.AssignRefTx(ctx, tx, "coupon_usage", cuID, auth.RefPrefixCouponUsage)
				}
			}
		}

		for _, promoRef := range o.AppliedPromotionIDs {
			_, _ = tx.ExecContext(ctx, `UPDATE promotions SET usage_count = usage_count + 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, promoRef)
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
		var curStatus, curPayStatus string
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, status, COALESCE(payment_status, '') FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(&internalID, &curStatus, &curPayStatus); err != nil {
			return err
		}
		alreadyPaid := strings.EqualFold(curPayStatus, "Paid")
		if strings.EqualFold(paymentStatus, "Paid") && !alreadyPaid {
			newlyPaid = true
		}
		// Never downgrade an already-Paid order back to Failed on out-of-order webhooks.
		nextPayStatus := paymentStatus
		if alreadyPaid && !strings.EqualFold(paymentStatus, "Paid") {
			nextPayStatus = curPayStatus
		}
		newStatus := curStatus
		if strings.EqualFold(nextPayStatus, "Paid") && strings.EqualFold(curStatus, "Pending") {
			newStatus = "Processing"
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE orders SET payment_id = COALESCE(NULLIF(?,''), payment_id), payment_status = ?, status = ?, updated_at = ? WHERE id = ?`,
			paymentID, nextPayStatus, newStatus, now, internalID,
		); err != nil {
			return err
		}
		if !strings.EqualFold(newStatus, curStatus) {
			_, _ = tx.ExecContext(ctx, `INSERT INTO order_status_history (order_id, status, changed_at) VALUES (?, ?, ?)`, internalID, newStatus, now)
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
	newlyPrepaid := false
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		var wasPrepaid bool
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, delivery_fee_prepaid FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(&internalID, &wasPrepaid); err != nil {
			return err
		}
		newlyPrepaid = !wasPrepaid
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE orders SET delivery_fee_prepaid = 1, delivery_fee_txn_id = COALESCE(NULLIF(?,''), delivery_fee_txn_id), updated_at = UTC_TIMESTAMP(3) WHERE id = ?`,
			paymentID, internalID,
		); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	order, err := r.FindOrderByRef(ctx, orderRef, false, "")
	return order, newlyPrepaid, err
}

// LookupOnlineStockRef fetches `erp_settings.onlineStockId` or falls back to the first active stock ref.
func (r *OrderRepository) LookupOnlineStockRef(ctx context.Context) string {
	var raw []byte
	if r.db.QueryRowContext(ctx, `SELECT payload FROM app_settings WHERE ref = 'erp_settings' LIMIT 1`).Scan(&raw) == nil && len(raw) > 0 {
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			if s, ok := m["onlineStockId"].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	var stockRef string
	_ = r.db.QueryRowContext(ctx, `SELECT ref FROM stocks WHERE status = 1 AND is_deleted = 0 ORDER BY id ASC LIMIT 1`).Scan(&stockRef)
	return stockRef
}
