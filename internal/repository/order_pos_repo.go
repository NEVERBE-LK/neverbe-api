package repository

import (
	"context"
	"database/sql"
	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
	"sort"
	"strings"
	"time"
)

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
			`UPDATE pos_cart SET quantity = quantity + ?, discount = discount + ?, is_minus_stock = ? WHERE id = ?`,
			qty, item.Discount, boolToTinyInt(curMinus || isMinus), cartID,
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
		var rawEmail, rawPhone string
		if o.Customer != nil {
			custRef = emptyToNull(o.Customer.ID)
			custName = emptyToNull(o.Customer.Name)
			rawEmail = o.Customer.Email
			rawPhone = o.Customer.Phone
			custEmail = emptyToNull(auth.EncryptOrderText(o.Customer.Email, r.encryptionKey, o.OrderID))
			custPhone = emptyToNull(auth.EncryptOrderText(o.Customer.Phone, r.encryptionKey, o.OrderID))
			custAddr = emptyToNull(auth.EncryptOrderText(o.Customer.Address, r.encryptionKey, o.OrderID))
			custCity = emptyToNull(o.Customer.City)
			custZip = emptyToNull(o.Customer.Zip)
		}
		custEmailHash, custPhoneHash, shipPhoneHash := orderContactBlindHashes(r.encryptionKey, rawEmail, rawPhone, "")
		promoRefsJSON := marshalJSONOrNull(o.AppliedPromotionIDs)

		seenPromo := make(map[string]struct{}, len(o.AppliedPromotionIDs)+1)
		var promoRefs []string
		for _, pr := range o.AppliedPromotionIDs {
			pr = strings.TrimSpace(pr)
			if pr != "" {
				if _, ok := seenPromo[pr]; !ok {
					seenPromo[pr] = struct{}{}
					promoRefs = append(promoRefs, pr)
				}
			}
		}
		if o.AppliedPromotionID != "" {
			if _, ok := seenPromo[o.AppliedPromotionID]; !ok {
				promoRefs = append(promoRefs, o.AppliedPromotionID)
			}
		}
		sort.Strings(promoRefs)
		if len(promoRefs) > 0 {
			if err := applyPromotionsTx(ctx, tx, promoRefs); err != nil {
				return err
			}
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
			    customer_ref, customer_name, customer_email, customer_phone, customer_email_hash, customer_phone_hash,
			    customer_address, customer_city, customer_zip, shipping_phone_hash,
			    applied_promotion_ref, applied_promotion_refs, promotion_discount,
			    completed_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, 1, ?, ?, ?, ?, ?, 'Store', 'POS', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			o.OrderID, uidVal, emptyToNull(uRef), emptyToNull(o.PaymentID), payStatus, emptyToNull(o.PaymentMethod), emptyToNull(o.PaymentMethodID),
			round2Money(o.Total), paidAmount, round2Money(o.Total),
			round2Money(o.Discount), round2Money(o.ShippingFee), round2Money(o.TransactionFeeCharge), round2Money(o.Fee), status,
			emptyToNull(o.StoreName), stockID, emptyToNull(o.StockID),
			custRef, custName, custEmail, custPhone, custEmailHash, custPhoneHash, custAddr, custCity, custZip, shipPhoneHash,
			emptyToNull(o.AppliedPromotionID), promoRefsJSON, round2Money(o.PromotionDiscount),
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
