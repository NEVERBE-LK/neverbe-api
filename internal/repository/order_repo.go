package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	var shipName, shipPhone, shipAddr, shipCity, shipZip sql.NullString
	var appPromoIDsRaw, exRefsRaw, ipqsReasonsRaw []byte
	var couponDisc, promoDisc float64
	var ipqsScore sql.NullFloat64
	var estDeliv, restockedAt, crAt, upAt sql.NullTime

	err := r.db.QueryRowContext(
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
		 FROM orders o WHERE `+where+` LIMIT 1`,
		args...,
	).Scan(
		&internalID, &o.OrderID, &uRef, &o.PaymentID, &o.PaymentStatus, &o.PaymentMethod, &o.PaymentMethodID,
		&o.Total, &o.Discount, &o.ShippingFee, &o.TransactionFeeCharge, &o.Fee, &o.Status,
		&o.From, &o.SourceName, &o.StoreName, &o.StockID,
		&custRef, &custName, &custEmail, &custPhone, &custAddr, &custCity, &custZip,
		&shipName, &shipPhone, &shipAddr, &shipCity, &shipZip,
		&o.CouponCode, &o.AppliedCouponID, &o.AppliedPromotionID, &appPromoIDsRaw,
		&couponDisc, &promoDisc, &exRefsRaw,
		&o.TrackingNumber, &o.Courier, &estDeliv,
		&o.Restocked, &restockedAt, &o.ReturnReason, &o.ReturnNotes,
		&o.RiskStatus, &ipqsScore, &o.IPQSRiskLevel, &o.IPQSLineType, &ipqsReasonsRaw,
		&o.DeliveryFeePrepaid, &o.DeliveryFeeTxnID, &crAt, &upAt,
	)
	if err != nil {
		return nil, err
	}
	o.ID = o.OrderID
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
		`SELECT COALESCE(external_payment_id,''), COALESCE(payment_method,''), COALESCE(payment_method_ref,''), amount, COALESCE(card_number,''), COALESCE(reference_id,'')
		 FROM order_payments WHERE order_id = ? ORDER BY id ASC`,
		internalID,
	)
	if err == nil {
		defer payRows.Close()
		for payRows.Next() {
			var p domain.OrderPayment
			if payRows.Scan(&p.ID, &p.PaymentMethod, &p.PaymentMethodID, &p.Amount, &p.CardNumber, &p.ReferenceID) == nil {
				o.PaymentReceived = append(o.PaymentReceived, p)
			}
		}
	}

	histRows, err := r.db.QueryContext(
		ctx,
		`SELECT status, changed_at FROM order_status_history WHERE order_id = ? ORDER BY changed_at ASC, id ASC`,
		internalID,
	)
	if err == nil {
		defer histRows.Close()
		for histRows.Next() {
			var h domain.OrderStatusHistoryItem
			var dt sql.NullTime
			if histRows.Scan(&h.Status, &dt) == nil {
				h.Date = formatTime(dt)
				o.StatusHistory = append(o.StatusHistory, h)
			}
		}
	}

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

		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO orders (
			    ref, user_id, user_ref, payment_id, payment_status, payment_method, payment_method_ref,
			    total, discount, shipping_fee, transaction_fee_charge, fee, status,
			    source_from, source_name, store_name, stock_id, stock_ref,
			    customer_ref, customer_name, customer_email, customer_phone, customer_address, customer_city, customer_zip,
			    created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'Store', 'POS', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			o.OrderID, uidVal, emptyToNull(uRef), emptyToNull(o.PaymentID), payStatus, emptyToNull(o.PaymentMethod), emptyToNull(o.PaymentMethodID),
			o.Total, o.Discount, o.ShippingFee, o.TransactionFeeCharge, o.Fee, status,
			emptyToNull(o.StoreName), stockID, emptyToNull(o.StockID),
			custRef, custName, custEmail, custPhone, custAddr, custCity, custZip,
			now, now,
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
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO order_payments (order_id, external_payment_id, payment_method, payment_method_ref, amount, card_number, reference_id)
				 VALUES (?, ?, ?, ?, ?, ?, ?)`,
				orderInternalID, emptyToNull(p.ID), emptyToNull(p.PaymentMethod), emptyToNull(p.PaymentMethodID),
				p.Amount, emptyToNull(p.CardNumber), emptyToNull(p.ReferenceID),
			); err != nil {
				return err
			}
		}

		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO order_status_history (order_id, status, changed_at) VALUES (?, ?, ?)`,
			orderInternalID, status, now,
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
		`SELECT id, ref, original_order_ref, COALESCE(stock_ref,''),
		        return_total, replacement_total, price_difference, COALESCE(credit_issued,0),
		        COALESCE(payment_method,''), COALESCE(payment_received,0), COALESCE(refund_given,0),
		        status, COALESCE(processed_by,''), COALESCE(processed_by_name,''), COALESCE(notes,''),
		        created_at, updated_at
		 FROM exchanges WHERE `+strings.Join(clauses, " AND ")+` ORDER BY created_at DESC LIMIT ?`,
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
			&ex.ReturnTotal, &ex.ReplacementTotal, &ex.PriceDifference, &ex.CreditIssued,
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
		        quantity, price, discount, buying_price, COALESCE(stock_ref,''), COALESCE(thumbnail,''), COALESCE(item_type,''), COALESCE(max_quantity,0)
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
		if itemRows.Scan(
			&exID, &dir, &it.ItemID, &it.VariantID, &it.Name, &it.VariantName, &it.Size,
			&it.Quantity, &it.Price, &it.Discount, &it.BuyingPrice, &it.StockID, &it.Thumbnail, &it.ItemType, &it.MaxQuantity,
		) == nil {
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
		`SELECT id, ref, original_order_ref, COALESCE(stock_ref,''),
		        return_total, replacement_total, price_difference, COALESCE(credit_issued,0),
		        COALESCE(payment_method,''), COALESCE(payment_received,0), COALESCE(refund_given,0),
		        status, COALESCE(processed_by,''), COALESCE(processed_by_name,''), COALESCE(notes,''),
		        created_at, updated_at
		 FROM exchanges WHERE ref = ? LIMIT 1`,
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
		&ex.ReturnTotal, &ex.ReplacementTotal, &ex.PriceDifference, &ex.CreditIssued,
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
		        quantity, price, discount, buying_price, COALESCE(stock_ref,''), COALESCE(thumbnail,''), COALESCE(item_type,''), COALESCE(max_quantity,0)
		 FROM exchange_items WHERE exchange_id = ? ORDER BY id ASC`,
		internalID,
	)
	if err == nil {
		defer itemRows.Close()
		for itemRows.Next() {
			var dir string
			var it domain.ExchangeItem
			if itemRows.Scan(
				&dir, &it.ItemID, &it.VariantID, &it.Name, &it.VariantName, &it.Size,
				&it.Quantity, &it.Price, &it.Discount, &it.BuyingPrice, &it.StockID, &it.Thumbnail, &it.ItemType, &it.MaxQuantity,
			) == nil {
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

func (r *OrderRepository) ProcessExchangeTx(ctx context.Context, orderRef string, rec domain.ExchangeRecord, updatedOrderItems []domain.OrderItem, newOrderTotal float64) (*domain.ExchangeRecord, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var orderInternalID uint64
		var exRefsRaw []byte
		if err := tx.QueryRowContext(ctx, `SELECT id, exchange_refs FROM orders WHERE ref = ? FOR UPDATE`, orderRef).Scan(&orderInternalID, &exRefsRaw); err != nil {
			return err
		}

		var stockInternalID any
		var stID uint64
		if tx.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? LIMIT 1`, rec.StockID).Scan(&stID) == nil {
			stockInternalID = stID
		}

		// 1. Restore returned items (capping at 0 if zero/minus stock)
		for _, ret := range rec.ReturnedItems {
			if err := RestoreStockTx(ctx, tx, ret.ItemID, ret.VariantID, ret.Size, rec.StockID, ret.Quantity, false); err != nil {
				return err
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

		// 3. Create exchange + items
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO exchanges (
			    ref, original_order_id, original_order_ref, stock_id, stock_ref,
			    return_total, replacement_total, price_difference, credit_issued,
			    payment_method, payment_received, refund_given, status,
			    processed_by, processed_by_name, notes, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			auth.NewTempRef(), orderInternalID, orderRef, stockInternalID, rec.StockID,
			rec.ReturnTotal, rec.ReplacementTotal, rec.PriceDifference, rec.CreditIssued,
			emptyToNull(rec.PaymentMethod), rec.PaymentReceived, rec.RefundGiven, rec.Status,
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
			_, err := tx.ExecContext(
				ctx,
				`INSERT INTO exchange_items (exchange_id, direction, item_ref, variant_ref, name, variant_name, size, quantity, price, discount, buying_price, stock_ref, thumbnail, item_type, max_quantity)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				exID, dir, it.ItemID, emptyToNull(it.VariantID), emptyToNull(it.Name), emptyToNull(it.VariantName),
				emptyToNull(it.Size), it.Quantity, it.Price, it.Discount, it.BuyingPrice, emptyToNull(rec.StockID),
				emptyToNull(it.Thumbnail), emptyToNull(it.ItemType), it.MaxQuantity,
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

		// 4. Update order items, total, and exchange_refs
		if _, err := tx.ExecContext(ctx, `DELETE FROM order_items WHERE order_id = ?`, orderInternalID); err != nil {
			return err
		}
		for _, it := range updatedOrderItems {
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

		var exRefs []string
		unmarshalJSONSlice(exRefsRaw, &exRefs)
		exRefs = append(exRefs, createdRef)
		exRefsJSON, _ := json.Marshal(exRefs)

		_, err = tx.ExecContext(
			ctx,
			`UPDATE orders SET total = ?, exchange_refs = ?, updated_at = UTC_TIMESTAMP(3) WHERE id = ?`,
			newOrderTotal, string(exRefsJSON), orderInternalID,
		)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindExchangeByRef(ctx, createdRef)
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
