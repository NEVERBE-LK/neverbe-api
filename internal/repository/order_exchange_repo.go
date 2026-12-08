package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
	"strings"
	"time"
)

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
