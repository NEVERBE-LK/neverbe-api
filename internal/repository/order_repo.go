package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"server/internal/auth"
	"server/internal/domain"
	"strings"
	"time"
)

// OrderRepository handles orders, POS cart, exchanges, and POS petty cash/payment-method lookups.
type OrderRepository struct {
	db            *sql.DB
	encryptionKey string
}

// NewOrderRepository creates an OrderRepository.
func NewOrderRepository(db *sql.DB, encryptionKey string) *OrderRepository {
	return &OrderRepository{db: db, encryptionKey: encryptionKey}
}

// ==================== POS Payment Methods & Stocks ====================

func (r *OrderRepository) ListActiveStocks(ctx context.Context) ([]domain.Stock, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, name, COALESCE(address,''), tags, status, is_deleted, created_at, updated_at
		 FROM stocks WHERE status = 1 AND is_deleted = 0 ORDER BY name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.Stock, 0)
	for rows.Next() {
		var st domain.Stock
		var tagsRaw []byte
		var crAt, upAt sql.NullTime
		if err := rows.Scan(&st.ID, &st.Name, &st.Address, &tagsRaw, &st.Status, &st.IsDeleted, &crAt, &upAt); err != nil {
			return nil, err
		}
		unmarshalJSONSlice(tagsRaw, &st.Tags)
		st.CreatedAt = formatTime(crAt)
		st.UpdatedAt = formatTime(upAt)
		list = append(list, st)
	}
	return list, rows.Err()
}

func (r *OrderRepository) FindPaymentMethodsByChannel(ctx context.Context, channel string) ([]map[string]any, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, payment_id, name, COALESCE(description,''), fee, customer_fee, COALESCE(image_url,''), available, status, is_deleted, created_at, updated_at
		 FROM payment_methods WHERE status = 1 AND is_deleted = 0 ORDER BY name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]map[string]any, 0)
	for rows.Next() {
		var ref, pid, name, desc, imgURL string
		var fee, custFee float64
		var availRaw []byte
		var status, isDeleted bool
		var crAt, upAt sql.NullTime
		if err := rows.Scan(&ref, &pid, &name, &desc, &fee, &custFee, &imgURL, &availRaw, &status, &isDeleted, &crAt, &upAt); err != nil {
			return nil, err
		}
		var avail []string
		unmarshalJSONSlice(availRaw, &avail)
		if channel != "" {
			matched := false
			for _, a := range avail {
				if strings.EqualFold(a, channel) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, map[string]any{
			"id":          ref,
			"paymentId":   pid,
			"name":        name,
			"description": desc,
			"fee":         fee,
			"customerFee": custFee,
			"imageUrl":    imgURL,
			"available":   avail,
			"status":      status,
			"isDeleted":   isDeleted,
			"createdAt":   formatTime(crAt),
			"updatedAt":   formatTime(upAt),
		})
	}
	return out, rows.Err()
}

func (r *OrderRepository) FindProductRefsByStock(ctx context.Context, stockRef string) ([]string, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT DISTINCT p.ref
		 FROM stock_inventory si
		 INNER JOIN products p ON p.id = si.product_id
		 INNER JOIN stocks s ON s.id = si.stock_id
		 WHERE s.ref = ? AND p.is_deleted = 0 AND s.is_deleted = 0`,
		stockRef,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refs := make([]string, 0)
	for rows.Next() {
		var ref string
		if rows.Scan(&ref) == nil && ref != "" {
			refs = append(refs, ref)
		}
	}
	return refs, rows.Err()
}

// ==================== Orders (Shared Core) ====================

func (r *OrderRepository) FindOrderByRef(ctx context.Context, orderRef string, storeOnly bool, stockRef string) (*domain.Order, error) {
	where := "o.ref = ?"
	args := []any{orderRef}
	if storeOnly {
		where += " AND LOWER(COALESCE(o.source_from, '')) = 'store'"
	}
	if stockRef != "" {
		where += " AND COALESCE(o.stock_ref, '') = ?"
		args = append(args, stockRef)
	}

	var internalID uint64
	var o domain.Order
	var uRef sql.NullString
	var custRef, custName, custEmail, custPhone, custAddr, custCity, custZip sql.NullString
	var shipName, shipPhone, shipAddr, shipCity, shipZip, deliveryInstr sql.NullString
	var appPromoIDsRaw, exRefsRaw, ipqsReasonsRaw []byte
	var couponDisc, promoDisc float64
	var ipqsScore sql.NullFloat64
	var estDeliv, shippedAt, deliveredAt, completedAt, cancelledAt, restockedAt, crAt, upAt sql.NullTime
	var invoiceLockedInt int

	err := r.db.QueryRowContext(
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
		 FROM orders o WHERE `+where+` LIMIT 1`,
		args...,
	).Scan(
		&internalID, &o.OrderID, &uRef, &o.PaymentID, &o.PaymentStatus, &o.PaymentMethod, &o.PaymentMethodID,
		&o.Total, &o.PaidAmount, &o.RefundedAmount, &o.NetTotal, &invoiceLockedInt,
		&o.Discount, &o.ShippingFee, &o.TransactionFeeCharge, &o.Fee, &o.Status,
		&o.From, &o.SourceName, &o.StoreName, &o.StockID,
		&custRef, &custName, &custEmail, &custPhone, &custAddr, &custCity, &custZip,
		&shipName, &shipPhone, &shipAddr, &shipCity, &shipZip, &deliveryInstr,
		&o.CouponCode, &o.AppliedCouponID, &o.AppliedPromotionID, &appPromoIDsRaw,
		&couponDisc, &promoDisc, &exRefsRaw,
		&o.TrackingNumber, &o.Courier, &estDeliv,
		&shippedAt, &deliveredAt, &completedAt, &cancelledAt, &o.CancelReason, &o.CancellationNotes,
		&o.Restocked, &restockedAt, &o.ReturnReason, &o.ReturnNotes,
		&o.RiskStatus, &ipqsScore, &o.IPQSRiskLevel, &o.IPQSLineType, &ipqsReasonsRaw,
		&o.DeliveryFeePrepaid, &o.DeliveryFeeTxnID, &crAt, &upAt,
	)
	if err != nil {
		return nil, err
	}
	o.ID = o.OrderID
	o.InvoiceLocked = invoiceLockedInt == 1
	o.DeliveryInstructions = nullStringValue(deliveryInstr)
	if uRef.Valid {
		v := uRef.String
		o.UserID = &v
	}
	o.CouponDiscount = couponDisc
	o.PromotionDiscount = promoDisc
	if ipqsScore.Valid {
		v := ipqsScore.Float64
		o.IPQSFraudScore = &v
	}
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
	itemRows, err := r.db.QueryContext(
		ctx,
		`SELECT item_ref, COALESCE(variant_ref,''), COALESCE(name,''), COALESCE(variant_name,''), COALESCE(size,''),
		        quantity, price, buying_price, discount, COALESCE(thumbnail,''), COALESCE(item_type,''),
		        COALESCE(brand,''), COALESCE(category,''), COALESCE(weight,0), COALESCE(max_quantity,0),
		        COALESCE(combo_ref,''), COALESCE(combo_name,''), is_combo_item
		 FROM order_items WHERE order_id = ? ORDER BY id ASC`,
		internalID,
	)
	if err == nil {
		defer itemRows.Close()
		for itemRows.Next() {
			var it domain.OrderItem
			if itemRows.Scan(
				&it.ItemID, &it.VariantID, &it.Name, &it.VariantName, &it.Size,
				&it.Quantity, &it.Price, &it.BuyingPrice, &it.Discount, &it.Thumbnail, &it.ItemType,
				&it.Brand, &it.Category, &it.Weight, &it.MaxQuantity,
				&it.ComboID, &it.ComboName, &it.IsComboItem,
			) == nil {
				o.Items = append(o.Items, it)
			}
		}
	}

	payRows, err := r.db.QueryContext(
		ctx,
		`SELECT COALESCE(external_payment_id,''), COALESCE(payment_type,'SALE'), COALESCE(payment_method,''), COALESCE(payment_method_ref,''),
		        amount, COALESCE(card_number,''), COALESCE(reference_id,''), COALESCE(bank_account_ref,''),
		        COALESCE(notes,''), COALESCE(recorded_by,''), COALESCE(recorded_by_name,''), created_at
		 FROM order_payments WHERE order_id = ? ORDER BY id ASC`,
		internalID,
	)
	if err == nil {
		defer payRows.Close()
		for payRows.Next() {
			var p domain.OrderPayment
			var dt sql.NullTime
			if payRows.Scan(
				&p.ID, &p.PaymentType, &p.PaymentMethod, &p.PaymentMethodID,
				&p.Amount, &p.CardNumber, &p.ReferenceID, &p.BankAccountID,
				&p.Notes, &p.RecordedBy, &p.RecordedByName, &dt,
			) == nil {
				p.CreatedAt = formatTime(dt)
				o.PaymentReceived = append(o.PaymentReceived, p)
			}
		}
	}

	histRows, err := r.db.QueryContext(
		ctx,
		`SELECT COALESCE(from_status,''), status, COALESCE(payment_status,''), COALESCE(action_type,'STATUS_CHANGE'),
		        COALESCE(actor_ref,''), COALESCE(actor_name,''), COALESCE(actor_role,''),
		        COALESCE(reason,''), COALESCE(notes,''), metadata, changed_at
		 FROM order_status_history WHERE order_id = ? ORDER BY changed_at ASC, id ASC`,
		internalID,
	)
	if err == nil {
		defer histRows.Close()
		for histRows.Next() {
			var h domain.OrderStatusHistoryItem
			var metaRaw []byte
			var dt sql.NullTime
			if histRows.Scan(
				&h.FromStatus, &h.Status, &h.PaymentStatus, &h.ActionType,
				&h.ActorRef, &h.ActorName, &h.ActorRole,
				&h.Reason, &h.Notes, &metaRaw, &dt,
			) == nil {
				if len(metaRaw) > 0 && string(metaRaw) != "null" {
					_ = json.Unmarshal(metaRaw, &h.Metadata)
				}
				h.Date = formatTime(dt)
				o.StatusHistory = append(o.StatusHistory, h)
			}
		}
	}

	if rets, err := r.ListOrderReturns(ctx, o.OrderID); err == nil {
		o.Returns = rets
	}
	if cns, err := r.ListOrderCreditNotes(ctx, o.OrderID); err == nil {
		o.CreditNotes = cns
	}
	if exs, err := r.ListExchanges(ctx, "", o.OrderID, 50); err == nil {
		o.Exchanges = exs
	}

	domain.ComputeOrderFinancials(&o)
	o.AllowedActions = domain.AllowedOrderActions(&o, time.Now().UTC())

	return &o, nil
}
