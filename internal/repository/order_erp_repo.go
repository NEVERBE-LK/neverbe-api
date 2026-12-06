package repository

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
)

// OrderFilter specifies query filters for ERP order pagination.
type OrderFilter struct {
	Page          int
	Size          int
	StartDate     string
	EndDate       string
	Status        string
	PaymentStatus string
	OrderID       string
	From          string
	StockID       string
	PaymentMethod string
}

var colomboZone = time.FixedZone("Asia/Colombo", 5*3600+30*60)

// FindOrdersPaginated returns paginated orders matching ERP filters with decrypted customers and hydrated children.
func (r *OrderRepository) FindOrdersPaginated(ctx context.Context, f OrderFilter) ([]domain.Order, int, error) {
	if f.Page <= 0 {
		f.Page = 1
	}
	if f.Size <= 0 {
		f.Size = 20
	}

	where := "WHERE 1=1"
	var args []any

	if f.StartDate != "" && f.EndDate != "" {
		if st, ok := parseColomboDayBound(f.StartDate, false); ok {
			if en, ok2 := parseColomboDayBound(f.EndDate, true); ok2 {
				where += " AND o.created_at >= ? AND o.created_at <= ?"
				args = append(args, st, en)
			}
		}
	}
	if f.Status != "" && !strings.EqualFold(f.Status, "ALL") {
		where += " AND UPPER(o.status) = ?"
		args = append(args, strings.ToUpper(strings.TrimSpace(f.Status)))
	}
	if f.PaymentStatus != "" && !strings.EqualFold(f.PaymentStatus, "ALL") {
		where += " AND UPPER(o.payment_status) = ?"
		args = append(args, strings.ToUpper(strings.TrimSpace(f.PaymentStatus)))
	}
	if f.From != "" && !strings.EqualFold(f.From, "ALL") {
		normFrom := strings.ToLower(domain.NormalizeOrderSource(f.From))
		where += " AND LOWER(COALESCE(o.source_from,'')) = ?"
		args = append(args, normFrom)
	}
	if f.StockID != "" {
		where += " AND COALESCE(o.stock_ref,'') = ?"
		args = append(args, strings.TrimSpace(f.StockID))
	}
	if f.PaymentMethod != "" {
		where += " AND LOWER(COALESCE(o.payment_method,'')) = ?"
		args = append(args, strings.ToLower(strings.TrimSpace(f.PaymentMethod)))
	}
	if f.OrderID != "" {
		like := "%" + strings.ToLower(strings.TrimSpace(f.OrderID)) + "%"
		where += " AND (LOWER(o.ref) LIKE ? OR LOWER(COALESCE(o.tracking_number,'')) LIKE ? OR LOWER(COALESCE(o.customer_name,'')) LIKE ?)"
		args = append(args, like, like, like)
	}

	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders o `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (f.Page - 1) * f.Size
	queryArgs := append(append([]any{}, args...), f.Size, offset)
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
		 FROM orders o `+where+` ORDER BY o.created_at DESC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	orders := make([]domain.Order, 0)
	orderIDs := make([]uint64, 0)
	idxMap := make(map[uint64]int)
	nowUTC := time.Now().UTC()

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
			return nil, 0, err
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
		if crAt.Valid && time.Since(crAt.Time.UTC()) > 30*24*time.Hour {
			o.Expired = true
		}
		domain.ComputeOrderFinancials(&o)
		o.AllowedActions = domain.AllowedOrderActions(&o, nowUTC)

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
		o.StatusHistory = []domain.OrderStatusHistoryItem{}

		idxMap[internalID] = len(orders)
		orderIDs = append(orderIDs, internalID)
		orders = append(orders, o)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(orderIDs) == 0 {
		return orders, total, nil
	}

	if err := r.hydrateOrderChildren(ctx, orders, orderIDs, idxMap); err != nil {
		return nil, 0, err
	}
	return orders, total, nil
}

func (r *OrderRepository) hydrateOrderChildren(ctx context.Context, orders []domain.Order, orderIDs []uint64, idxMap map[uint64]int) error {
	args := make([]any, 0, len(orderIDs))
	for _, id := range orderIDs {
		args = append(args, id)
	}
	ph := placeholders(len(args))

	itemRows, err := r.db.QueryContext(
		ctx,
		`SELECT order_id, item_ref, COALESCE(variant_ref,''), COALESCE(name,''), COALESCE(variant_name,''), COALESCE(size,''),
		        quantity, price, buying_price, discount, COALESCE(thumbnail,''), COALESCE(item_type,''),
		        COALESCE(brand,''), COALESCE(category,''), COALESCE(weight,0), COALESCE(max_quantity,0),
		        COALESCE(combo_ref,''), COALESCE(combo_name,''), is_combo_item
		 FROM order_items WHERE order_id IN (`+ph+`) ORDER BY id ASC`,
		args...,
	)
	if err != nil {
		return err
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var oid uint64
		var it domain.OrderItem
		if err := itemRows.Scan(
			&oid, &it.ItemID, &it.VariantID, &it.Name, &it.VariantName, &it.Size,
			&it.Quantity, &it.Price, &it.BuyingPrice, &it.Discount, &it.Thumbnail, &it.ItemType,
			&it.Brand, &it.Category, &it.Weight, &it.MaxQuantity,
			&it.ComboID, &it.ComboName, &it.IsComboItem,
		); err != nil {
			return err
		}
		if idx, ok := idxMap[oid]; ok {
			orders[idx].Items = append(orders[idx].Items, it)
		}
	}
	if err := itemRows.Err(); err != nil {
		return err
	}

	payRows, err := r.db.QueryContext(
		ctx,
		`SELECT order_id, COALESCE(external_payment_id,''), COALESCE(payment_type,'SALE'), COALESCE(payment_method,''), COALESCE(payment_method_ref,''),
		        amount, COALESCE(card_number,''), COALESCE(reference_id,''), COALESCE(bank_account_ref,''),
		        COALESCE(notes,''), COALESCE(recorded_by,''), COALESCE(recorded_by_name,''), created_at
		 FROM order_payments WHERE order_id IN (`+ph+`) ORDER BY id ASC`,
		args...,
	)
	if err != nil {
		return err
	}
	defer payRows.Close()
	for payRows.Next() {
		var oid uint64
		var p domain.OrderPayment
		var dt sql.NullTime
		if err := payRows.Scan(
			&oid, &p.ID, &p.PaymentType, &p.PaymentMethod, &p.PaymentMethodID,
			&p.Amount, &p.CardNumber, &p.ReferenceID, &p.BankAccountID,
			&p.Notes, &p.RecordedBy, &p.RecordedByName, &dt,
		); err != nil {
			return err
		}
		p.CreatedAt = formatTime(dt)
		if idx, ok := idxMap[oid]; ok {
			orders[idx].PaymentReceived = append(orders[idx].PaymentReceived, p)
		}
	}
	return payRows.Err()
}

// UpdateOrderTx updates an existing order, reverses/deducts net stock deltas atomically, and logs status history.
func (r *OrderRepository) UpdateOrderTx(ctx context.Context, existing *domain.Order, merged domain.Order, stockDeltas map[string]int, statusChanged bool) error {
	now := time.Now().UTC()
	return database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		var curStatus string
		if err := tx.QueryRowContext(ctx, `SELECT id, status FROM orders WHERE ref = ? FOR UPDATE`, existing.OrderID).Scan(&internalID, &curStatus); err != nil {
			return err
		}

		// 1. Apply net stock changes against target stock location
		stockRef := merged.StockID
		if stockRef != "" {
			for key, diff := range stockDeltas {
				if diff == 0 {
					continue
				}
				parts := strings.SplitN(key, "::", 3)
				if len(parts) != 3 {
					continue
				}
				prodRef, varRef, sz := parts[0], parts[1], parts[2]
				if diff > 0 {
					if _, err := DeductStockTx(ctx, tx, prodRef, varRef, sz, stockRef, diff); err != nil {
						return err
					}
				} else {
					if err := RestoreStockTx(ctx, tx, prodRef, varRef, sz, stockRef, -diff, false); err != nil {
						return err
					}
				}
			}
		}

		// 2. Re-encrypt customer fields if customer is present
		var cRef, cName, cEmail, cPhone, cAddr, cCity, cZip any
		var sName, sPhone, sAddr, sCity, sZip any
		if merged.Customer != nil {
			cRef = emptyToNull(merged.Customer.ID)
			cName = emptyToNull(merged.Customer.Name)
			cEmail = emptyToNull(auth.EncryptOrderText(merged.Customer.Email, r.encryptionKey, existing.OrderID))
			cPhone = emptyToNull(auth.EncryptOrderText(merged.Customer.Phone, r.encryptionKey, existing.OrderID))
			cAddr = emptyToNull(auth.EncryptOrderText(merged.Customer.Address, r.encryptionKey, existing.OrderID))
			cCity = emptyToNull(merged.Customer.City)
			cZip = emptyToNull(merged.Customer.Zip)
			sName = emptyToNull(merged.Customer.ShippingName)
			sPhone = emptyToNull(auth.EncryptOrderText(merged.Customer.ShippingPhone, r.encryptionKey, existing.OrderID))
			sAddr = emptyToNull(auth.EncryptOrderText(merged.Customer.ShippingAddress, r.encryptionKey, existing.OrderID))
			sCity = emptyToNull(merged.Customer.ShippingCity)
			sZip = emptyToNull(merged.Customer.ShippingZip)
		}

		var restockedAt any
		if merged.Restocked && !existing.Restocked {
			restockedAt = now
		} else {
			restockedAt = parseNullableTime(merged.RestockedAt)
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE orders SET
			    payment_status = ?, status = ?, total = ?, discount = ?, shipping_fee = ?,
			    transaction_fee_charge = ?, fee = ?, tracking_number = ?, courier = ?, estimated_delivery = ?,
			    restocked = ?, restocked_at = ?, return_reason = ?, return_notes = ?,
			    delivery_fee_prepaid = ?, delivery_fee_txn_id = ?,
			    customer_ref = ?, customer_name = ?, customer_email = ?, customer_phone = ?,
			    customer_address = ?, customer_city = ?, customer_zip = ?,
			    shipping_name = ?, shipping_phone = ?, shipping_address = ?, shipping_city = ?, shipping_zip = ?,
			    updated_at = ?
			 WHERE id = ?`,
			merged.PaymentStatus, merged.Status, merged.Total, merged.Discount, merged.ShippingFee,
			merged.TransactionFeeCharge, merged.Fee, emptyToNull(merged.TrackingNumber), emptyToNull(merged.Courier), parseNullableTime(merged.EstimatedDelivery),
			boolToTinyInt(merged.Restocked), restockedAt, emptyToNull(merged.ReturnReason), emptyToNull(merged.ReturnNotes),
			boolToTinyInt(merged.DeliveryFeePrepaid), emptyToNull(merged.DeliveryFeeTxnID),
			cRef, cName, cEmail, cPhone, cAddr, cCity, cZip, sName, sPhone, sAddr, sCity, sZip,
			now, internalID,
		); err != nil {
			return err
		}

		if merged.Items != nil {
			if _, err := tx.ExecContext(ctx, `DELETE FROM order_items WHERE order_id = ?`, internalID); err != nil {
				return err
			}
			for _, it := range merged.Items {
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
		}

		if merged.PaymentReceived != nil {
			if _, err := tx.ExecContext(ctx, `DELETE FROM order_payments WHERE order_id = ?`, internalID); err != nil {
				return err
			}
			for _, p := range merged.PaymentReceived {
				if _, err := tx.ExecContext(
					ctx,
					`INSERT INTO order_payments (order_id, external_payment_id, payment_method, payment_method_ref, amount, card_number, reference_id)
					 VALUES (?, ?, ?, ?, ?, ?, ?)`,
					internalID, emptyToNull(p.ID), emptyToNull(p.PaymentMethod), emptyToNull(p.PaymentMethodID),
					p.Amount, emptyToNull(p.CardNumber), emptyToNull(p.ReferenceID),
				); err != nil {
					return err
				}
			}
		}

		if statusChanged && !strings.EqualFold(curStatus, merged.Status) {
			_, err := tx.ExecContext(ctx, `INSERT INTO order_status_history (order_id, status, changed_at) VALUES (?, ?, ?)`, internalID, merged.Status, now)
			return err
		}
		return nil
	})
}

// canonicalEmail normalizes email addresses (collapses +tag aliases and dots in Gmail local parts).
func canonicalEmail(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	parts := strings.SplitN(s, "@", 2)
	if len(parts) != 2 {
		return s
	}
	local, dom := parts[0], parts[1]
	if plusIdx := strings.IndexByte(local, '+'); plusIdx >= 0 {
		local = local[:plusIdx]
	}
	if dom == "gmail.com" || dom == "googlemail.com" {
		local = strings.ReplaceAll(local, ".", "")
		dom = "gmail.com"
	}
	return local + "@" + dom
}

func normalizeAddressTokens(raw string) []string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return nil
	}
	repl := strings.NewReplacer(",", " ", ".", " ", "/", " ", "#", " ", "-", " ", ";", " ")
	s = repl.Replace(s)
	abbr := map[string]string{"rd": "road", "st": "street", "ln": "lane", "ave": "avenue", "mw": "mawatha", "no": ""}
	var out []string
	for _, f := range strings.Fields(s) {
		if sub, ok := abbr[f]; ok {
			f = sub
		}
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func addressesSimilar(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b || (len(a) > 6 && len(b) > 6 && (strings.Contains(a, b) || strings.Contains(b, a))) {
		return true
	}
	tokA := normalizeAddressTokens(a)
	tokB := normalizeAddressTokens(b)
	if len(tokA) < 2 || len(tokB) < 2 {
		return false
	}
	setA := make(map[string]struct{}, len(tokA))
	for _, t := range tokA {
		setA[t] = struct{}{}
	}
	var inter int
	setB := make(map[string]struct{}, len(tokB))
	for _, t := range tokB {
		if _, seen := setB[t]; seen {
			continue
		}
		setB[t] = struct{}{}
		if _, ok := setA[t]; ok {
			inter++
		}
	}
	union := len(setA) + len(setB) - inter
	return union > 0 && float64(inter)/float64(union) >= 0.75
}

// EvaluateCustomerRisk checks spammers + decrypted order history (including shipping contact & velocity) across recent orders.
func (r *OrderRepository) EvaluateCustomerRisk(ctx context.Context, phone, email, name, address string) (map[string]any, error) {
	matched := map[string]bool{
		"phoneMatch":   false,
		"emailMatch":   false,
		"nameMatch":    false,
		"addressMatch": false,
	}
	isBlacklisted := false
	blacklistReason := ""

	targetPhone := normalizeLast9Digits(phone)
	targetEmail := canonicalEmail(email)
	targetName := strings.ToLower(strings.TrimSpace(name))
	targetAddr := strings.ToLower(strings.TrimSpace(address))

	// 1. Check active blacklist (`spammers`)
	spRows, err := r.db.QueryContext(
		ctx,
		`SELECT COALESCE(phone,''), COALESCE(email,''), COALESCE(name,''), COALESCE(address,''), COALESCE(reason,'')
		 FROM spammers WHERE status = 1 AND is_deleted = 0`,
	)
	if err == nil {
		defer spRows.Close()
		for spRows.Next() {
			var spPhone, spEmail, spName, spAddr, reason string
			if spRows.Scan(&spPhone, &spEmail, &spName, &spAddr, &reason) != nil {
				continue
			}
			if targetPhone != "" && normalizeLast9Digits(spPhone) == targetPhone {
				isBlacklisted = true
				matched["phoneMatch"] = true
				if blacklistReason == "" {
					blacklistReason = reason
				}
			}
			if targetEmail != "" && canonicalEmail(spEmail) == targetEmail {
				isBlacklisted = true
				matched["emailMatch"] = true
				if blacklistReason == "" {
					blacklistReason = reason
				}
			}
			if len(targetName) > 2 && strings.EqualFold(strings.TrimSpace(spName), targetName) {
				isBlacklisted = true
				matched["nameMatch"] = true
				if blacklistReason == "" {
					blacklistReason = reason
				}
			}
			if len(targetAddr) > 5 && addressesSimilar(strings.ToLower(spAddr), targetAddr) {
				isBlacklisted = true
				matched["addressMatch"] = true
				if blacklistReason == "" {
					blacklistReason = reason
				}
			}
		}
	}
	if isBlacklisted && blacklistReason == "" {
		blacklistReason = "Blacklisted Spammer"
	}

	// 2. Scan recent orders for historical fulfillment, velocity, shipping contact correlation & return metrics
	cutoff24h := time.Now().UTC().Add(-24 * time.Hour)
	var totalOrders, successfulOrders, refusedCodCount, exchangeCount, returnedOrders, cancelledOrders, pendingCodCount, addressMatchCount, recentOrders24h int
	ordRows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, status, COALESCE(return_reason,''), COALESCE(customer_phone,''), COALESCE(shipping_phone,''),
		        COALESCE(customer_email,''), COALESCE(customer_name,''), COALESCE(customer_address,''), COALESCE(shipping_address,''), created_at
		 FROM orders ORDER BY created_at DESC LIMIT 500`,
	)
	if err == nil {
		defer ordRows.Close()
		for ordRows.Next() {
			var ordRef, status, retReason, cPhone, sPhone, cEmail, cName, cAddr, sAddr string
			var createdAt time.Time
			if ordRows.Scan(&ordRef, &status, &retReason, &cPhone, &sPhone, &cEmail, &cName, &cAddr, &sAddr, &createdAt) != nil {
				continue
			}
			decPhone := normalizeLast9Digits(auth.DecryptOrderText(cPhone, r.encryptionKey, ordRef))
			decShipPhone := normalizeLast9Digits(auth.DecryptOrderText(sPhone, r.encryptionKey, ordRef))
			decEmail := canonicalEmail(auth.DecryptOrderText(cEmail, r.encryptionKey, ordRef))
			decName := strings.ToLower(strings.TrimSpace(auth.DecryptOrderText(cName, r.encryptionKey, ordRef)))
			decAddr := strings.ToLower(strings.TrimSpace(auth.DecryptOrderText(cAddr, r.encryptionKey, ordRef)))
			decShipAddr := strings.ToLower(strings.TrimSpace(auth.DecryptOrderText(sAddr, r.encryptionKey, ordRef)))

			pm := targetPhone != "" && (decPhone == targetPhone || (decShipPhone != "" && decShipPhone == targetPhone))
			em := targetEmail != "" && decEmail == targetEmail
			nm := len(targetName) > 2 && decName == targetName
			am := len(targetAddr) > 5 && (addressesSimilar(decAddr, targetAddr) || addressesSimilar(decShipAddr, targetAddr))

			if pm {
				matched["phoneMatch"] = true
			}
			if em {
				matched["emailMatch"] = true
			}
			if nm {
				matched["nameMatch"] = true
			}
			if am {
				matched["addressMatch"] = true
				addressMatchCount++
			}
			if pm || em || nm || am {
				totalOrders++
				if createdAt.UTC().After(cutoff24h) {
					recentOrders24h++
				}
				st := strings.ToUpper(strings.TrimSpace(status))
				rr := strings.ToUpper(strings.TrimSpace(retReason))
				switch {
				case st == "COMPLETED" || st == "DELIVERED":
					successfulOrders++
				case st == "REFUSED (RTO)" || st == "REFUSED" || rr == "REFUSED_COD_DELIVERY":
					refusedCodCount++
				case st == "EXCHANGED" || rr == "EXCHANGE" || rr == "SIZE_FIT":
					exchangeCount++
				case st == "RETURNED":
					returnedOrders++
				case st == "CANCELLED" || st == "CANCELED":
					cancelledOrders++
				case st == "PENDING" || st == "PROCESSING" || st == "SHIPPED":
					pendingCodCount++
				}
			}
		}
	}

	score := 0
	if isBlacklisted {
		score += 75
	}
	if refusedCodCount > 0 {
		add := refusedCodCount * 45
		if add > 90 {
			add = 90
		}
		score += add
	}
	if addressMatchCount > 0 && refusedCodCount > 0 {
		score += 30
	}
	nonExReturns := returnedOrders - exchangeCount
	if nonExReturns < 0 {
		nonExReturns = 0
	}
	if totalOrders >= 3 && nonExReturns >= 2 && float64(nonExReturns)/float64(totalOrders) > 0.5 {
		score += 35
	}
	if pendingCodCount >= 2 {
		score += 30
	}
	if recentOrders24h >= 3 {
		score += 35
	}
	if cancelledOrders >= 3 && successfulOrders == 0 {
		score += 25
	}
	if successfulOrders >= 2 && refusedCodCount == 0 && recentOrders24h < 3 {
		score -= 35
		if score < 0 {
			score = 0
		}
	}

	riskLevel := "LOW"
	if score >= 75 || isBlacklisted {
		riskLevel = "CRITICAL"
	} else if score >= 50 {
		riskLevel = "HIGH"
	} else if score >= 25 {
		riskLevel = "MEDIUM"
	}

	return map[string]any{
		"score":            score,
		"riskLevel":        riskLevel,
		"riskStatus":       riskLevel,
		"isBlacklisted":    isBlacklisted,
		"blacklistReason":  blacklistReason,
		"totalOrders":      totalOrders,
		"successfulOrders": successfulOrders,
		"refusedCodCount":  refusedCodCount,
		"exchangeCount":    exchangeCount,
		"returnedOrders":   returnedOrders,
		"cancelledCount":   cancelledOrders,
		"pendingCodCount":  pendingCodCount,
		"recentOrders24h":  recentOrders24h,
		"addressMatch":     matched["addressMatch"],
		"matchedFields":    matched,
	}, nil
}

func parseColomboDayBound(raw string, endOfDay bool) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		local := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, colomboZone)
		if endOfDay {
			local = time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 999000000, colomboZone)
		}
		return local.UTC(), true
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano} {
		if t, err := time.Parse(layout, raw); err == nil {
			local := t.In(colomboZone)
			if endOfDay {
				local = time.Date(local.Year(), local.Month(), local.Day(), 23, 59, 59, 999000000, colomboZone)
			} else {
				local = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, colomboZone)
			}
			return local.UTC(), true
		}
	}
	return time.Time{}, false
}
