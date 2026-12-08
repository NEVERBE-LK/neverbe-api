package repository

import (
	"context"
	"database/sql"
	"server/internal/domain"
)

// ==================== Read Queries for Returns & Credit Notes ====================

func (r *OrderRepository) ListOrderReturns(ctx context.Context, orderRef string) ([]domain.OrderReturn, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT r.id, r.ref, r.order_ref, r.return_type, r.status, COALESCE(r.reason,''), COALESCE(r.notes,''),
		        r.return_total, r.refund_amount, r.restocked_qty, r.damaged_qty, COALESCE(r.stock_ref,''),
		        COALESCE(r.processed_by,''), COALESCE(r.processed_by_name,''),
		        COALESCE((SELECT cn.ref FROM credit_notes cn WHERE cn.return_id = r.id ORDER BY cn.id ASC LIMIT 1), ''),
		        r.created_at, r.updated_at
		 FROM order_returns r
		 WHERE r.order_ref = ?
		 ORDER BY r.created_at DESC`,
		orderRef,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.OrderReturn, 0)
	idMap := make(map[uint64]int)
	idArgs := make([]any, 0)
	for rows.Next() {
		var internalID uint64
		var ret domain.OrderReturn
		var crAt, upAt sql.NullTime
		if err := rows.Scan(
			&internalID, &ret.ID, &ret.OrderID, &ret.ReturnType, &ret.Status, &ret.Reason, &ret.Notes,
			&ret.ReturnTotal, &ret.RefundAmount, &ret.RestockedQty, &ret.DamagedQty, &ret.StockID,
			&ret.ProcessedBy, &ret.ProcessedByName, &ret.CreditNoteID, &crAt, &upAt,
		); err != nil {
			return nil, err
		}
		ret.CreatedAt = formatTime(crAt)
		ret.UpdatedAt = formatTime(upAt)
		ret.Items = []domain.OrderReturnItem{}
		idMap[internalID] = len(list)
		idArgs = append(idArgs, internalID)
		list = append(list, ret)
	}
	if err := rows.Err(); err != nil || len(idArgs) == 0 {
		return list, err
	}

	itemRows, err := r.db.QueryContext(
		ctx,
		`SELECT return_id, item_ref, COALESCE(variant_ref,''), COALESCE(name,''), COALESCE(variant_name,''), COALESCE(size,''),
		        quantity, unit_price, buying_price, discount, line_total, item_condition, restocked, COALESCE(stock_ref,'')
		 FROM order_return_items WHERE return_id IN (`+placeholders(len(idArgs))+`) ORDER BY id ASC`,
		idArgs...,
	)
	if err != nil {
		return nil, err
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var retID uint64
		var it domain.OrderReturnItem
		var restockedInt int
		if itemRows.Scan(
			&retID, &it.ItemID, &it.VariantID, &it.Name, &it.VariantName, &it.Size,
			&it.Quantity, &it.UnitPrice, &it.BuyingPrice, &it.Discount, &it.LineTotal,
			&it.Condition, &restockedInt, &it.StockID,
		) == nil {
			it.Restocked = restockedInt == 1
			if idx, ok := idMap[retID]; ok {
				list[idx].Items = append(list[idx].Items, it)
			}
		}
	}
	return list, itemRows.Err()
}

func (r *OrderRepository) FindReturnByRef(ctx context.Context, ref string) (*domain.OrderReturn, error) {
	var orderRef string
	if err := r.db.QueryRowContext(ctx, `SELECT order_ref FROM order_returns WHERE ref = ? LIMIT 1`, ref).Scan(&orderRef); err != nil {
		return nil, err
	}
	list, err := r.ListOrderReturns(ctx, orderRef)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == ref {
			return &list[i], nil
		}
	}
	return nil, sql.ErrNoRows
}

func (r *OrderRepository) ListOrderCreditNotes(ctx context.Context, orderRef string) ([]domain.CreditNote, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, order_ref, COALESCE(return_ref,''), COALESCE(exchange_ref,''),
		        type, amount, refund_method, COALESCE(bank_account_ref,''), COALESCE(bank_account_name,''),
		        COALESCE(reference_no,''), COALESCE(reason,''), COALESCE(notes,''), status,
		        COALESCE(issued_by,''), COALESCE(issued_by_name,''), created_at, updated_at
		 FROM credit_notes
		 WHERE order_ref = ?
		 ORDER BY created_at DESC`,
		orderRef,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.CreditNote, 0)
	for rows.Next() {
		var cn domain.CreditNote
		var crAt, upAt sql.NullTime
		if err := rows.Scan(
			&cn.ID, &cn.OrderID, &cn.ReturnID, &cn.ExchangeID,
			&cn.Type, &cn.Amount, &cn.RefundMethod, &cn.BankAccountID, &cn.BankAccountName,
			&cn.ReferenceNo, &cn.Reason, &cn.Notes, &cn.Status,
			&cn.IssuedBy, &cn.IssuedByName, &crAt, &upAt,
		); err != nil {
			return nil, err
		}
		cn.CreatedAt = formatTime(crAt)
		cn.UpdatedAt = formatTime(upAt)
		list = append(list, cn)
	}
	return list, rows.Err()
}

func (r *OrderRepository) FindCreditNoteByRef(ctx context.Context, ref string) (*domain.CreditNote, error) {
	var cn domain.CreditNote
	var crAt, upAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, order_ref, COALESCE(return_ref,''), COALESCE(exchange_ref,''),
		        type, amount, refund_method, COALESCE(bank_account_ref,''), COALESCE(bank_account_name,''),
		        COALESCE(reference_no,''), COALESCE(reason,''), COALESCE(notes,''), status,
		        COALESCE(issued_by,''), COALESCE(issued_by_name,''), created_at, updated_at
		 FROM credit_notes WHERE ref = ? LIMIT 1`,
		ref,
	).Scan(
		&cn.ID, &cn.OrderID, &cn.ReturnID, &cn.ExchangeID,
		&cn.Type, &cn.Amount, &cn.RefundMethod, &cn.BankAccountID, &cn.BankAccountName,
		&cn.ReferenceNo, &cn.Reason, &cn.Notes, &cn.Status,
		&cn.IssuedBy, &cn.IssuedByName, &crAt, &upAt,
	)
	if err != nil {
		return nil, err
	}
	cn.CreatedAt = formatTime(crAt)
	cn.UpdatedAt = formatTime(upAt)
	return &cn, nil
}
