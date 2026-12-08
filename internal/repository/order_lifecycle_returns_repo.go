package repository

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
	"strings"
	"time"
)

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
	ReturnType    string // CUSTOMER_RETURN or RTO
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
