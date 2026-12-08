package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
	"strings"
	"time"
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
