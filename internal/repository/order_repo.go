package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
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

// ==================== POS Cart ====================

func (r *OrderRepository) ListPOSCart(ctx context.Context, stockRef string, userID uint64) ([]domain.POSCartItem, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT pc.ref, pc.item_ref, COALESCE(pc.variant_ref,''), COALESCE(pc.name,''), COALESCE(pc.variant_name,''),
		        COALESCE(pc.thumbnail,''), COALESCE(pc.size,''), pc.discount, COALESCE(pc.type,''), pc.quantity,
		        pc.price, pc.buying_price, s.ref, pc.is_minus_stock, pc.created_at
		 FROM pos_cart pc
		 INNER JOIN stocks s ON s.id = pc.stock_id
		 WHERE s.ref = ? AND pc.user_id = ?
		 ORDER BY pc.created_at DESC, pc.id DESC`,
		stockRef, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.POSCartItem, 0)
	for rows.Next() {
		var it domain.POSCartItem
		var crAt sql.NullTime
		if err := rows.Scan(
			&it.ID, &it.ItemID, &it.VariantID, &it.Name, &it.VariantName,
			&it.Thumbnail, &it.Size, &it.Discount, &it.Type, &it.Quantity,
			&it.Price, &it.BuyingPrice, &it.StockID, &it.IsMinusStock, &crAt,
		); err != nil {
			return nil, err
		}
		it.CreatedAt = formatTime(crAt)
		list = append(list, it)
	}
	return list, rows.Err()
}

func (r *OrderRepository) AddToPOSCart(ctx context.Context, item domain.POSCartItem, userID uint64) error {
	return database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var stockID uint64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? AND is_deleted = 0 LIMIT 1`, item.StockID).Scan(&stockID); err != nil {
			return err
		}

		qty := item.Quantity
		if qty <= 0 {
			qty = 1
		}
		isMinus, err := DeductStockTx(ctx, tx, item.ItemID, item.VariantID, item.Size, item.StockID, qty)
		if err != nil {
			return err
		}
		if item.IsMinusStock {
			isMinus = true
		}

		var cartID uint64
		var curMinus bool
		err = tx.QueryRowContext(
			ctx,
			`SELECT id, is_minus_stock FROM pos_cart
			 WHERE stock_id = ? AND user_id = ? AND item_ref = ? AND COALESCE(variant_ref,'') = ? AND COALESCE(size,'') = ?
			 FOR UPDATE`,
			stockID, userID, item.ItemID, item.VariantID, item.Size,
		).Scan(&cartID, &curMinus)

		if err == sql.ErrNoRows {
			resCart, err := tx.ExecContext(
				ctx,
				`INSERT INTO pos_cart (ref, stock_id, user_id, item_ref, variant_ref, name, variant_name, thumbnail, size, discount, type, quantity, price, buying_price, is_minus_stock, created_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`,
				auth.NewTempRef(), stockID, userID, item.ItemID, emptyToNull(item.VariantID),
				emptyToNull(item.Name), emptyToNull(item.VariantName), emptyToNull(item.Thumbnail), emptyToNull(item.Size),
				item.Discount, emptyToNull(item.Type), qty, item.Price, item.BuyingPrice, boolToTinyInt(isMinus),
			)
			if err != nil {
				return err
			}
			cartNewID, _ := resCart.LastInsertId()
			_, err = database.AssignRefTx(ctx, tx, "pos_cart", cartNewID, auth.RefPrefixPOSCart)
			return err
		}
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(
			ctx,
			`UPDATE pos_cart SET quantity = quantity + ?, is_minus_stock = ? WHERE id = ?`,
			qty, boolToTinyInt(curMinus || isMinus), cartID,
		)
		return err
	})
}

func (r *OrderRepository) RemoveFromPOSCart(ctx context.Context, item domain.POSCartItem, userID uint64) (bool, error) {
	found := true
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var stockID uint64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? LIMIT 1`, item.StockID).Scan(&stockID); err != nil {
			return err
		}

		var cartID uint64
		var curQty int
		var isMinus bool
		err := tx.QueryRowContext(
			ctx,
			`SELECT id, quantity, is_minus_stock FROM pos_cart
			 WHERE stock_id = ? AND user_id = ? AND item_ref = ? AND COALESCE(variant_ref,'') = ? AND COALESCE(size,'') = ?
			 FOR UPDATE`,
			stockID, userID, item.ItemID, item.VariantID, item.Size,
		).Scan(&cartID, &curQty, &isMinus)
		if err == sql.ErrNoRows {
			found = false
			return nil
		}
		if err != nil {
			return err
		}

		if err := RestoreStockTx(ctx, tx, item.ItemID, item.VariantID, item.Size, item.StockID, curQty, isMinus || item.IsMinusStock); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM pos_cart WHERE id = ?`, cartID)
		return err
	})
	return found, err
}

func (r *OrderRepository) UpdatePOSCartQuantity(ctx context.Context, item domain.POSCartItem, newQty int, userID uint64) (bool, error) {
	found := true
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var stockID uint64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? LIMIT 1`, item.StockID).Scan(&stockID); err != nil {
			return err
		}

		var cartID uint64
		var curQty int
		var isMinus bool
		err := tx.QueryRowContext(
			ctx,
			`SELECT id, quantity, is_minus_stock FROM pos_cart
			 WHERE stock_id = ? AND user_id = ? AND item_ref = ? AND COALESCE(variant_ref,'') = ? AND COALESCE(size,'') = ?
			 FOR UPDATE`,
			stockID, userID, item.ItemID, item.VariantID, item.Size,
		).Scan(&cartID, &curQty, &isMinus)
		if err == sql.ErrNoRows {
			found = false
			return nil
		}
		if err != nil {
			return err
		}

		diff := newQty - curQty
		if diff > 0 {
			if _, err := DeductStockTx(ctx, tx, item.ItemID, item.VariantID, item.Size, item.StockID, diff); err != nil {
				return err
			}
		} else if diff < 0 {
			if err := RestoreStockTx(ctx, tx, item.ItemID, item.VariantID, item.Size, item.StockID, -diff, isMinus); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE pos_cart SET quantity = ? WHERE id = ?`, newQty, cartID)
		return err
	})
	return found, err
}

func (r *OrderRepository) ClearPOSCart(ctx context.Context, stockRef string, userID uint64, restock bool) error {
	return database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		return clearPOSCartTx(ctx, tx, stockRef, userID, restock)
	})
}

func clearPOSCartTx(ctx context.Context, tx *sql.Tx, stockRef string, userID uint64, restock bool) error {
	var stockID uint64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? LIMIT 1`, stockRef).Scan(&stockID); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	if restock {
		rows, err := tx.QueryContext(
			ctx,
			`SELECT item_ref, COALESCE(variant_ref,''), COALESCE(size,''), quantity, is_minus_stock
			 FROM pos_cart WHERE stock_id = ? AND user_id = ?`,
			stockID, userID,
		)
		if err != nil {
			return err
		}
		type rowItem struct {
			itemRef, varRef, size string
			qty                   int
			isMinus               bool
		}
		var list []rowItem
		for rows.Next() {
			var it rowItem
			if rows.Scan(&it.itemRef, &it.varRef, &it.size, &it.qty, &it.isMinus) == nil {
				list = append(list, it)
			}
		}
		rows.Close()
		for _, it := range list {
			if it.isMinus {
				continue
			}
			_ = RestoreStockTx(ctx, tx, it.itemRef, it.varRef, it.size, stockRef, it.qty, false)
		}
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM pos_cart WHERE stock_id = ? AND user_id = ?`, stockID, userID)
	return err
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

func (r *OrderRepository) CreatePOSOrder(ctx context.Context, o domain.Order, cashierID uint64) (*domain.Order, error) {
	now := time.Now().UTC()
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var stockID any
		if o.StockID != "" {
			var stID uint64
			if tx.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? LIMIT 1`, o.StockID).Scan(&stID) == nil {
				stockID = stID
			}
		}
		var uRef string
		if o.UserID != nil {
			uRef = *o.UserID
		}
		var uidVal any
		if cashierID > 0 {
			uidVal = cashierID
		}

		// Populate buying price from products table if omitted
		for idx := range o.Items {
			if o.Items[idx].BuyingPrice == 0 && o.Items[idx].ItemID != "" {
				var bp float64
				if tx.QueryRowContext(ctx, `SELECT buying_price FROM products WHERE ref = ? LIMIT 1`, o.Items[idx].ItemID).Scan(&bp) == nil {
					o.Items[idx].BuyingPrice = bp
				}
			}
		}

		payStatus := o.PaymentStatus
		if payStatus == "" {
			payStatus = "Paid"
		}
		status := o.Status
		if status == "" {
			status = "Completed"
		}

		var custRef, custName, custEmail, custPhone, custAddr, custCity, custZip any
		if o.Customer != nil {
			custRef = emptyToNull(o.Customer.ID)
			custName = emptyToNull(o.Customer.Name)
			custEmail = emptyToNull(auth.EncryptOrderText(o.Customer.Email, r.encryptionKey, o.OrderID))
			custPhone = emptyToNull(auth.EncryptOrderText(o.Customer.Phone, r.encryptionKey, o.OrderID))
			custAddr = emptyToNull(auth.EncryptOrderText(o.Customer.Address, r.encryptionKey, o.OrderID))
			custCity = emptyToNull(o.Customer.City)
			custZip = emptyToNull(o.Customer.Zip)
		}

		paidAmount := o.Total
		if len(o.PaymentReceived) > 0 {
			var sum float64
			for _, p := range o.PaymentReceived {
				sum += p.Amount
			}
			if sum > 0 {
				paidAmount = round2Money(sum)
			}
		}
		actor := domain.OrderActor{UserID: cashierID, Ref: uRef, Name: "POS Cashier", Role: "POS"}
		if cashierID > 0 {
			var uname string
			if tx.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(username,''), email, '') FROM users WHERE id = ? LIMIT 1`, cashierID).Scan(&uname) == nil && uname != "" {
				actor.Name = uname
			}
		}

		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO orders (
			    ref, user_id, user_ref, payment_id, payment_status, payment_method, payment_method_ref,
			    total, paid_amount, refunded_amount, net_total, invoice_locked,
			    discount, shipping_fee, transaction_fee_charge, fee, status,
			    source_from, source_name, store_name, stock_id, stock_ref,
			    customer_ref, customer_name, customer_email, customer_phone, customer_address, customer_city, customer_zip,
			    completed_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, 1, ?, ?, ?, ?, ?, 'Store', 'POS', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			o.OrderID, uidVal, emptyToNull(uRef), emptyToNull(o.PaymentID), payStatus, emptyToNull(o.PaymentMethod), emptyToNull(o.PaymentMethodID),
			round2Money(o.Total), paidAmount, round2Money(o.Total),
			round2Money(o.Discount), round2Money(o.ShippingFee), round2Money(o.TransactionFeeCharge), round2Money(o.Fee), status,
			emptyToNull(o.StoreName), stockID, emptyToNull(o.StockID),
			custRef, custName, custEmail, custPhone, custAddr, custCity, custZip,
			now, now, now,
		)
		if err != nil {
			return err
		}
		orderInternalID, _ := res.LastInsertId()

		for _, it := range o.Items {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO order_items (order_id, item_ref, variant_ref, name, variant_name, size, quantity, price, buying_price, discount, thumbnail, item_type)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				orderInternalID, it.ItemID, emptyToNull(it.VariantID), emptyToNull(it.Name), emptyToNull(it.VariantName),
				emptyToNull(it.Size), it.Quantity, it.Price, it.BuyingPrice, it.Discount, emptyToNull(it.Thumbnail), emptyToNull(it.ItemType),
			); err != nil {
				return err
			}
		}

		for _, p := range o.PaymentReceived {
			if p.PaymentType == "" {
				p.PaymentType = "SALE"
			}
			if err := appendOrderPaymentTx(ctx, tx, uint64(orderInternalID), o.OrderID, p, actor, now); err != nil {
				return err
			}
		}

		if err := appendOrderHistoryTx(
			ctx, tx, uint64(orderInternalID), "", status, payStatus, "CREATED",
			actor, "", "In-store POS invoice completed and locked",
			map[string]any{"source": "Store", "total": o.Total, "stockId": o.StockID}, now,
		); err != nil {
			return err
		}

		return clearPOSCartTx(ctx, tx, o.StockID, cashierID, false)
	})
	if err != nil {
		return nil, err
	}
	return r.FindOrderByRef(ctx, o.OrderID, false, "")
}

func (r *OrderRepository) CountTodayPOSOrders(ctx context.Context, stockRef string) (int, error) {
	colombo, err := time.LoadLocation("Asia/Colombo")
	if err != nil {
		colombo = time.FixedZone("IST", 5*3600+30*60)
	}
	nowSL := time.Now().In(colombo)
	startOfDayUTC := time.Date(nowSL.Year(), nowSL.Month(), nowSL.Day(), 0, 0, 0, 0, colombo).UTC()
	var count int
	err = r.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM orders WHERE source_from = 'Store' AND stock_ref = ? AND created_at >= ?`,
		stockRef, startOfDayUTC,
	).Scan(&count)
	return count, err
}

// ==================== Exchanges ====================

func (r *OrderRepository) ListExchanges(ctx context.Context, stockRef, orderRef string, limit int) ([]domain.ExchangeRecord, error) {
	clauses := []string{"1=1"}
	args := make([]any, 0)
	if stockRef != "" {
		clauses = append(clauses, "COALESCE(stock_ref,'') = ?")
		args = append(args, stockRef)
	}
	if orderRef != "" {
		clauses = append(clauses, "original_order_ref = ?")
		args = append(args, orderRef)
	}
	if limit <= 0 {
		limit = 50
	}
	args = append(args, limit)

	rows, err := r.db.QueryContext(
		ctx,
		`SELECT e.id, e.ref, e.original_order_ref, COALESCE(e.stock_ref,''),
		        e.return_total, e.replacement_total, e.price_difference, COALESCE(e.credit_issued,0),
		        COALESCE((SELECT cn.ref FROM credit_notes cn WHERE cn.exchange_id = e.id ORDER BY cn.id ASC LIMIT 1), ''),
		        COALESCE(e.payment_method,''), COALESCE(e.payment_received,0), COALESCE(e.refund_given,0),
		        e.status, COALESCE(e.processed_by,''), COALESCE(e.processed_by_name,''), COALESCE(e.notes,''),
		        e.created_at, e.updated_at
		 FROM exchanges e WHERE `+strings.Join(clauses, " AND ")+` ORDER BY e.created_at DESC LIMIT ?`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.ExchangeRecord, 0)
	idMap := make(map[uint64]int)
	idArgs := make([]any, 0)
	for rows.Next() {
		var internalID uint64
		var ex domain.ExchangeRecord
		var crAt, upAt sql.NullTime
		if err := rows.Scan(
			&internalID, &ex.ID, &ex.OriginalOrderID, &ex.StockID,
			&ex.ReturnTotal, &ex.ReplacementTotal, &ex.PriceDifference, &ex.CreditIssued, &ex.CreditNoteID,
			&ex.PaymentMethod, &ex.PaymentReceived, &ex.RefundGiven,
			&ex.Status, &ex.ProcessedBy, &ex.ProcessedByName, &ex.Notes,
			&crAt, &upAt,
		); err != nil {
			return nil, err
		}
		ex.OriginalOrderDocID = ex.OriginalOrderID
		ex.CreatedAt = formatTime(crAt)
		ex.UpdatedAt = formatTime(upAt)
		ex.ReturnedItems = []domain.ExchangeItem{}
		ex.ReplacementItems = []domain.ExchangeItem{}
		idMap[internalID] = len(list)
		idArgs = append(idArgs, internalID)
		list = append(list, ex)
	}
	if err := rows.Err(); err != nil || len(idArgs) == 0 {
		return list, err
	}

	itemRows, err := r.db.QueryContext(
		ctx,
		`SELECT exchange_id, direction, item_ref, COALESCE(variant_ref,''), COALESCE(name,''), COALESCE(variant_name,''), COALESCE(size,''),
		        quantity, price, discount, buying_price, COALESCE(stock_ref,''), COALESCE(thumbnail,''), COALESCE(item_type,''), COALESCE(max_quantity,0),
		        COALESCE(item_condition,'RESTOCKABLE'), restocked
		 FROM exchange_items WHERE exchange_id IN (`+placeholders(len(idArgs))+`) ORDER BY id ASC`,
		idArgs...,
	)
	if err != nil {
		return nil, err
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var exID uint64
		var dir string
		var it domain.ExchangeItem
		var restockedInt int
		if itemRows.Scan(
			&exID, &dir, &it.ItemID, &it.VariantID, &it.Name, &it.VariantName, &it.Size,
			&it.Quantity, &it.Price, &it.Discount, &it.BuyingPrice, &it.StockID, &it.Thumbnail, &it.ItemType, &it.MaxQuantity,
			&it.Condition, &restockedInt,
		) == nil {
			it.Restocked = restockedInt == 1
			idx := idMap[exID]
			if strings.EqualFold(dir, "RETURNED") {
				list[idx].ReturnedItems = append(list[idx].ReturnedItems, it)
			} else {
				list[idx].ReplacementItems = append(list[idx].ReplacementItems, it)
			}
		}
	}
	return list, itemRows.Err()
}

func (r *OrderRepository) FindExchangeByRef(ctx context.Context, ref string) (*domain.ExchangeRecord, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT e.id, e.ref, e.original_order_ref, COALESCE(e.stock_ref,''),
		        e.return_total, e.replacement_total, e.price_difference, COALESCE(e.credit_issued,0),
		        COALESCE((SELECT cn.ref FROM credit_notes cn WHERE cn.exchange_id = e.id ORDER BY cn.id ASC LIMIT 1), ''),
		        COALESCE(e.payment_method,''), COALESCE(e.payment_received,0), COALESCE(e.refund_given,0),
		        e.status, COALESCE(e.processed_by,''), COALESCE(e.processed_by_name,''), COALESCE(e.notes,''),
		        e.created_at, e.updated_at
		 FROM exchanges e WHERE e.ref = ? LIMIT 1`,
		ref,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, sql.ErrNoRows
	}
	var internalID uint64
	var ex domain.ExchangeRecord
	var crAt, upAt sql.NullTime
	if err := rows.Scan(
		&internalID, &ex.ID, &ex.OriginalOrderID, &ex.StockID,
		&ex.ReturnTotal, &ex.ReplacementTotal, &ex.PriceDifference, &ex.CreditIssued, &ex.CreditNoteID,
		&ex.PaymentMethod, &ex.PaymentReceived, &ex.RefundGiven,
		&ex.Status, &ex.ProcessedBy, &ex.ProcessedByName, &ex.Notes,
		&crAt, &upAt,
	); err != nil {
		return nil, err
	}
	ex.OriginalOrderDocID = ex.OriginalOrderID
	ex.CreatedAt = formatTime(crAt)
	ex.UpdatedAt = formatTime(upAt)
	ex.ReturnedItems = []domain.ExchangeItem{}
	ex.ReplacementItems = []domain.ExchangeItem{}

	itemRows, err := r.db.QueryContext(
		ctx,
		`SELECT direction, item_ref, COALESCE(variant_ref,''), COALESCE(name,''), COALESCE(variant_name,''), COALESCE(size,''),
		        quantity, price, discount, buying_price, COALESCE(stock_ref,''), COALESCE(thumbnail,''), COALESCE(item_type,''), COALESCE(max_quantity,0),
		        COALESCE(item_condition,'RESTOCKABLE'), restocked
		 FROM exchange_items WHERE exchange_id = ? ORDER BY id ASC`,
		internalID,
	)
	if err == nil {
		defer itemRows.Close()
		for itemRows.Next() {
			var dir string
			var it domain.ExchangeItem
			var restockedInt int
			if itemRows.Scan(
				&dir, &it.ItemID, &it.VariantID, &it.Name, &it.VariantName, &it.Size,
				&it.Quantity, &it.Price, &it.Discount, &it.BuyingPrice, &it.StockID, &it.Thumbnail, &it.ItemType, &it.MaxQuantity,
				&it.Condition, &restockedInt,
			) == nil {
				it.Restocked = restockedInt == 1
				if strings.EqualFold(dir, "RETURNED") {
					ex.ReturnedItems = append(ex.ReturnedItems, it)
				} else {
					ex.ReplacementItems = append(ex.ReplacementItems, it)
				}
			}
		}
	}
	return &ex, nil
}

// ProcessExchangeTx records an immutable Exchange document (`EXG`) without ever mutating original `order_items` or `orders.total`.
// It validates remaining exchangeable quantities under a row lock, restores only RESTOCKABLE stock, deducts replacement stock,
// records any top-up payment (`order_payments`) or issues a sequential Credit Note (`CRN`) for negative price differences,
// and appends an `EXCHANGED` audit entry.
func (r *OrderRepository) ProcessExchangeTx(ctx context.Context, orderRef string, rec domain.ExchangeRecord, actor domain.OrderActor) (*domain.ExchangeRecord, *domain.CreditNote, error) {
	now := time.Now().UTC()
	var createdRef, createdCNRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var orderInternalID uint64
		var curStatus, curPayStatus string
		var curTotal, curPaid, curRefunded, curNet float64
		var exRefsRaw []byte
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, status, payment_status, total, paid_amount, refunded_amount, net_total, exchange_refs
			 FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(&orderInternalID, &curStatus, &curPayStatus, &curTotal, &curPaid, &curRefunded, &curNet, &exRefsRaw); err != nil {
			return err
		}

		// Validate returned quantities against remaining unreturned/unexchanged items on the original invoice
		remaining, itemMeta, _, err := getOrderRemainingQuantitiesTx(ctx, tx, orderInternalID)
		if err != nil {
			return err
		}
		requested := map[string]int{}
		for idx := range rec.ReturnedItems {
			ret := &rec.ReturnedItems[idx]
			if ret.Quantity <= 0 {
				return fmt.Errorf("returned item quantity must be positive")
			}
			k := orderItemKey(ret.ItemID, ret.VariantID, ret.Size)
			meta, ok := itemMeta[k]
			if !ok {
				return fmt.Errorf("item %s (%s / %s) was not found on order #%s", ret.ItemID, ret.VariantID, ret.Size, orderRef)
			}
			requested[k] += ret.Quantity
			if requested[k] > remaining[k] {
				return fmt.Errorf("exchange return quantity (%d) exceeds remaining quantity (%d) for %s (%s)", requested[k], remaining[k], meta.Name, meta.Size)
			}
			if ret.BuyingPrice == 0 {
				ret.BuyingPrice = meta.BuyingPrice
			}
			if ret.Name == "" {
				ret.Name = meta.Name
			}
			if ret.VariantName == "" {
				ret.VariantName = meta.VariantName
			}
			ret.Condition = domain.NormalizeReturnCondition(ret.Condition)
			ret.Restocked = ret.Condition == domain.ReturnConditionRestockable
		}

		var stockInternalID any
		var stID uint64
		if tx.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? LIMIT 1`, rec.StockID).Scan(&stID) == nil {
			stockInternalID = stID
		}

		// 1. Restore ONLY restockable returned items (damaged items stay written off)
		for _, ret := range rec.ReturnedItems {
			if ret.Restocked {
				if err := RestoreStockTx(ctx, tx, ret.ItemID, ret.VariantID, ret.Size, rec.StockID, ret.Quantity, false); err != nil {
					return err
				}
			}
		}

		// 2. Deduct replacement items & populate buyingPrice
		for idx := range rec.ReplacementItems {
			rep := &rec.ReplacementItems[idx]
			if rep.BuyingPrice == 0 && rep.ItemID != "" {
				_ = tx.QueryRowContext(ctx, `SELECT buying_price FROM products WHERE ref = ? LIMIT 1`, rep.ItemID).Scan(&rep.BuyingPrice)
			}
			if _, err := DeductStockTx(ctx, tx, rep.ItemID, rep.VariantID, rep.Size, rec.StockID, rep.Quantity); err != nil {
				return err
			}
		}

		// 3. Create immutable exchange + exchange_items
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO exchanges (
			    ref, original_order_id, original_order_ref, stock_id, stock_ref,
			    return_total, replacement_total, price_difference, credit_issued,
			    payment_method, payment_received, refund_given, status,
			    processed_by, processed_by_name, notes, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			auth.NewTempRef(), orderInternalID, orderRef, stockInternalID, rec.StockID,
			round2Money(rec.ReturnTotal), round2Money(rec.ReplacementTotal), round2Money(rec.PriceDifference), round2Money(rec.CreditIssued),
			emptyToNull(rec.PaymentMethod), round2Money(rec.PaymentReceived), round2Money(rec.RefundGiven), rec.Status,
			emptyToNull(rec.ProcessedBy), emptyToNull(rec.ProcessedByName), emptyToNull(rec.Notes), now, now,
		)
		if err != nil {
			return err
		}
		exID, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "exchanges", exID, auth.RefPrefixExchange)
		if err != nil {
			return err
		}

		insertItem := func(dir string, it domain.ExchangeItem) error {
			cond := domain.ReturnConditionRestockable
			restockedFlag := 1
			if dir == "RETURNED" {
				cond = domain.NormalizeReturnCondition(it.Condition)
				if !it.Restocked {
					restockedFlag = 0
				}
			}
			_, err := tx.ExecContext(
				ctx,
				`INSERT INTO exchange_items (exchange_id, direction, item_ref, variant_ref, name, variant_name, size, quantity, price, discount, buying_price, stock_ref, thumbnail, item_type, max_quantity, item_condition, restocked)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				exID, dir, it.ItemID, emptyToNull(it.VariantID), emptyToNull(it.Name), emptyToNull(it.VariantName),
				emptyToNull(it.Size), it.Quantity, it.Price, it.Discount, it.BuyingPrice, emptyToNull(rec.StockID),
				emptyToNull(it.Thumbnail), emptyToNull(it.ItemType), it.MaxQuantity, cond, restockedFlag,
			)
			return err
		}
		for _, ret := range rec.ReturnedItems {
			if err := insertItem("RETURNED", ret); err != nil {
				return err
			}
		}
		for _, rep := range rec.ReplacementItems {
			if err := insertItem("REPLACEMENT", rep); err != nil {
				return err
			}
		}

		// 4. Financial settlement (top-up payment OR Credit Note) WITHOUT mutating original order_items or orders.total
		newPaid := curPaid
		newRefunded := curRefunded
		baseNet := curNet
		if baseNet == 0 && !domain.IsTerminalOrderStatus(curStatus) {
			baseNet = curTotal
		}
		newNet := round2Money(baseNet + rec.PriceDifference)
		if newNet < 0 {
			newNet = 0
		}

		if rec.PriceDifference > 0 {
			topUp := round2Money(rec.PriceDifference)
			if err := appendOrderPaymentTx(ctx, tx, orderInternalID, orderRef, domain.OrderPayment{
				ID:            createdRef,
				PaymentType:   "EXCHANGE_TOPUP",
				PaymentMethod: rec.PaymentMethod,
				Amount:        topUp,
				ReferenceID:   rec.ReferenceNo,
				BankAccountID: rec.BankAccountID,
				Notes:         fmt.Sprintf("Balance collected for exchange %s", createdRef),
			}, actor, now); err != nil {
				return err
			}
			newPaid = round2Money(curPaid + topUp)
		} else if rec.PriceDifference < 0 {
			creditAmt := round2Money(-rec.PriceDifference)
			refundMethod := domain.NormalizeRefundMethod(rec.RefundMethod)
			if rec.RefundMethod == "" {
				if rec.RefundGiven > 0 {
					refundMethod = domain.NormalizeRefundMethod(rec.PaymentMethod)
				} else {
					refundMethod = domain.RefundMethodStoreCredit
				}
			}
			cnRef, err := insertCreditNoteTx(
				ctx, tx, orderInternalID, orderRef, nil, "", &exID, createdRef,
				"EXCHANGE_CREDIT", creditAmt, refundMethod, rec.BankAccountID, rec.ReferenceNo,
				fmt.Sprintf("Exchange %s credit/refund difference", createdRef), rec.Notes, actor, now,
			)
			if err != nil {
				return err
			}
			createdCNRef = cnRef
			if refundMethod != domain.RefundMethodStoreCredit {
				newRefunded = round2Money(curRefunded + creditAmt)
			}
		}

		var exRefs []string
		unmarshalJSONSlice(exRefsRaw, &exRefs)
		exRefs = append(exRefs, createdRef)
		exRefsJSON, _ := json.Marshal(exRefs)

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE orders SET paid_amount = ?, refunded_amount = ?, net_total = ?, exchange_refs = ?, invoice_locked = 1, updated_at = ? WHERE id = ?`,
			newPaid, newRefunded, newNet, string(exRefsJSON), now, orderInternalID,
		); err != nil {
			return err
		}

		meta := map[string]any{
			"exchangeId":       createdRef,
			"returnTotal":      round2Money(rec.ReturnTotal),
			"replacementTotal": round2Money(rec.ReplacementTotal),
			"priceDifference":  round2Money(rec.PriceDifference),
		}
		if createdCNRef != "" {
			meta["creditNoteId"] = createdCNRef
		}
		return appendOrderHistoryTx(
			ctx, tx, orderInternalID, curStatus, curStatus, curPayStatus, "EXCHANGED",
			actor, "Order exchange processed", rec.Notes, meta, now,
		)
	})
	if err != nil {
		return nil, nil, err
	}
	ex, err := r.FindExchangeByRef(ctx, createdRef)
	if err != nil {
		return nil, nil, err
	}
	var cn *domain.CreditNote
	if createdCNRef != "" {
		cn, _ = r.FindCreditNoteByRef(ctx, createdCNRef)
	}
	return ex, cn, nil
}

// ==================== POS Petty Cash & Notification Dedup ====================

func (r *OrderRepository) ListExpenseCategoriesDropdown(ctx context.Context, catType string) ([]domain.DropdownOption, error) {
	query := `SELECT ref, name FROM expense_categories WHERE status = 1 AND is_deleted = 0`
	args := make([]any, 0)
	if catType != "" {
		query += ` AND LOWER(type) = LOWER(?)`
		args = append(args, catType)
	}
	query += ` ORDER BY name ASC`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.DropdownOption, 0)
	for rows.Next() {
		var o domain.DropdownOption
		if rows.Scan(&o.ID, &o.Label) == nil {
			out = append(out, o)
		}
	}
	return out, rows.Err()
}

func (r *OrderRepository) ListPettyCashByStock(ctx context.Context, stockRef string, fromUTC time.Time, limit int) ([]map[string]any, int, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT e.ref, e.expense_date, e.amount, COALESCE(e.attachment,''), COALESCE(e.category,''), COALESCE(e.category_ref,''),
		        COALESCE(e.sub_category,''), COALESCE(e.sub_category_ref,''), COALESCE(e.expense_for,''), COALESCE(e.note,''),
		        COALESCE(e.payment_method,''), COALESCE(e.payment_method_ref,''), COALESCE(e.bank_account_ref,''), COALESCE(e.bank_account_name,''),
		        e.type, e.status, COALESCE(e.voucher_no,''), COALESCE(e.payee,''), COALESCE(e.stock_ref,''),
		        COALESCE(u.username, e.created_by, 'System'), e.created_at, e.updated_at
		 FROM expenses e
		 LEFT JOIN users u ON u.ref = e.created_by
		 WHERE e.is_deleted = 0 AND e.stock_ref = ? AND COALESCE(e.expense_date, e.created_at) >= ?
		 ORDER BY COALESCE(e.expense_date, e.created_at) DESC LIMIT ?`,
		stockRef, fromUTC.UTC(), limit,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]map[string]any, 0)
	for rows.Next() {
		var ref, att, cat, catRef, subCat, subCatRef, expFor, note, pm, pmRef, bankRef, bankName, expType, status, voucher, payee, sRef, createdBy string
		var amount float64
		var expDate, crAt, upAt sql.NullTime
		if err := rows.Scan(
			&ref, &expDate, &amount, &att, &cat, &catRef, &subCat, &subCatRef, &expFor, &note,
			&pm, &pmRef, &bankRef, &bankName, &expType, &status, &voucher, &payee, &sRef, &createdBy, &crAt, &upAt,
		); err != nil {
			return nil, 0, err
		}
		list = append(list, map[string]any{
			"id":              ref,
			"date":            formatTime(expDate),
			"amount":          amount,
			"attachment":      att,
			"category":        cat,
			"categoryId":      catRef,
			"subCategory":     subCat,
			"subCategoryId":   subCatRef,
			"for":             expFor,
			"note":            note,
			"paymentMethod":   pm,
			"paymentMethodId": pmRef,
			"bankAccountId":   bankRef,
			"bankAccountName": bankName,
			"type":            expType,
			"status":          status,
			"voucherNo":       voucher,
			"payee":           payee,
			"stockId":         sRef,
			"createdBy":       createdBy,
			"createdAt":       formatTime(crAt),
			"updatedAt":       formatTime(upAt),
		})
	}
	return list, len(list), rows.Err()
}

func (r *OrderRepository) CreatePettyCashEntry(ctx context.Context, entry map[string]any) (map[string]any, error) {
	now := time.Now().UTC()
	expDate := now
	if raw, ok := entry["date"].(string); ok && raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			expDate = t.UTC()
		} else if t, err := time.Parse("2006-01-02", raw); err == nil {
			expDate = t.UTC()
		}
	}

	strVal := func(k string) string {
		if v, ok := entry[k].(string); ok {
			return v
		}
		return ""
	}
	numVal := func(k string) float64 {
		if v, ok := entry[k].(float64); ok {
			return v
		}
		return 0
	}

	expType := strVal("type")
	if expType == "" {
		expType = "expense"
	}
	status := strVal("status")
	if status == "" {
		status = "PENDING"
	}

	var ref string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO expenses (
			    ref, expense_date, amount, attachment, category, category_ref,
			    sub_category, sub_category_ref, expense_for, note, payment_method, payment_method_ref,
			    bank_account_ref, bank_account_name, type, status, voucher_no, payee, stock_ref,
			    created_by, updated_by, is_deleted, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), expDate, numVal("amount"), emptyToNull(strVal("attachment")),
			emptyToNull(strVal("category")), emptyToNull(strVal("categoryId")),
			emptyToNull(strVal("subCategory")), emptyToNull(strVal("subCategoryId")),
			emptyToNull(strVal("for")), emptyToNull(strVal("note")),
			emptyToNull(strVal("paymentMethod")), emptyToNull(strVal("paymentMethodId")),
			emptyToNull(strVal("bankAccountId")), emptyToNull(strVal("bankAccountName")),
			expType, status, emptyToNull(strVal("voucherNo")), emptyToNull(strVal("payee")),
			emptyToNull(strVal("stockId")), emptyToNull(strVal("createdBy")), emptyToNull(strVal("updatedBy")),
			now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		ref, err = database.AssignRefTx(ctx, tx, "expenses", id, auth.RefPrefixExpense)
		return err
	})
	if err != nil {
		return nil, err
	}
	entry["id"] = ref
	entry["status"] = status
	entry["createdAt"] = formatRequiredTime(now)
	entry["updatedAt"] = formatRequiredTime(now)
	return entry, nil
}

// NotificationDedupeKey builds a fixed-length deterministic deduplication key for notifications_sent.
func NotificationDedupeKey(parts ...string) string {
	h := sha256.New()
	for i, p := range parts {
		if i > 0 {
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte(p))
	}
	return "ns:" + hex.EncodeToString(h.Sum(nil))[:48]
}

func isDuplicateNotificationKeyErr(err error) bool {
	if err == nil {
		return false
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
		return strings.Contains(mysqlErr.Message, "uq_notifications_sent_dedupe") ||
			strings.Contains(mysqlErr.Message, "dedupe_key")
	}
	return false
}

func (r *OrderRepository) HasSentNotification(ctx context.Context, orderRef, hashVal, notifType string) (bool, error) {
	var count int
	err := r.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM notifications_sent
		 WHERE order_ref = ? AND hash_value = ? AND type = ? AND COALESCE(status, '') IN ('SENDING', 'SENT')`,
		orderRef, hashVal, notifType,
	).Scan(&count)
	return count > 0, err
}

// ClaimNotification atomically reserves delivery in notifications_sent before dispatching externally.
// Returns (claimRef, true, nil) if this caller owns delivery, or ("", false, nil) if an identical non-failed notification exists.
func (r *OrderRepository) ClaimNotification(
	ctx context.Context,
	orderRef, notifType, to, content, hashVal, dedupeKey string,
) (string, bool, error) {
	dedupeKey = strings.TrimSpace(dedupeKey)
	if dedupeKey == "" {
		return "", false, errors.New("dedupeKey is required")
	}

	var claimRef string
	claimed := false
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		trimmedOrder := strings.TrimSpace(orderRef)
		if trimmedOrder != "" {
			var oid uint64
			err := tx.QueryRowContext(ctx, `SELECT id FROM orders WHERE ref = ? FOR UPDATE`, trimmedOrder).Scan(&oid)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if strings.TrimSpace(hashVal) != "" {
				var existing int
				if err := tx.QueryRowContext(
					ctx,
					`SELECT COUNT(*) FROM notifications_sent
					 WHERE order_ref = ? AND type = ? AND hash_value = ? AND COALESCE(status, '') IN ('SENDING', 'SENT')`,
					trimmedOrder, notifType, hashVal,
				).Scan(&existing); err != nil {
					return err
				}
				if existing > 0 {
					return nil
				}
			}
		}

		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO notifications_sent (ref, order_ref, type, to_recipient, content, status, hash_value, dedupe_key, created_at)
			 VALUES (?, ?, ?, ?, ?, 'SENDING', ?, ?, UTC_TIMESTAMP(3))`,
			auth.NewTempRef(), emptyToNull(trimmedOrder), notifType, to, emptyToNull(content), emptyToNull(hashVal), dedupeKey,
		)
		if err != nil {
			if isDuplicateNotificationKeyErr(err) {
				return nil
			}
			return err
		}
		id, _ := res.LastInsertId()
		ref, err := database.AssignRefTx(ctx, tx, "notifications_sent", id, auth.RefPrefixNotification)
		if err != nil {
			return err
		}
		claimRef = ref
		claimed = true
		return nil
	})
	if err != nil {
		return "", false, err
	}
	return claimRef, claimed, nil
}

// FinalizeNotificationClaim marks a claimed notification SENT or FAILED.
// Marking FAILED clears dedupe_key so legitimate retries remain possible while keeping audit history.
func (r *OrderRepository) FinalizeNotificationClaim(ctx context.Context, claimRef, status, content string) error {
	if strings.TrimSpace(claimRef) == "" {
		return nil
	}
	st := strings.ToUpper(strings.TrimSpace(status))
	if st == "FAILED" {
		_, err := r.db.ExecContext(
			ctx,
			`UPDATE notifications_sent SET status = 'FAILED', dedupe_key = NULL, content = COALESCE(NULLIF(?, ''), content) WHERE ref = ?`,
			content, claimRef,
		)
		return err
	}
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE notifications_sent SET status = ?, content = COALESCE(NULLIF(?, ''), content) WHERE ref = ?`,
		st, content, claimRef,
	)
	return err
}

func (r *OrderRepository) LogSentNotification(ctx context.Context, orderRef, notifType, to, content, status, hashVal string) error {
	return database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO notifications_sent (ref, order_ref, type, to_recipient, content, status, hash_value, dedupe_key, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, NULL, UTC_TIMESTAMP(3))`,
			auth.NewTempRef(), emptyToNull(orderRef), notifType, to, emptyToNull(content), emptyToNull(status), emptyToNull(hashVal),
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		_, err = database.AssignRefTx(ctx, tx, "notifications_sent", id, auth.RefPrefixNotification)
		return err
	})
}
