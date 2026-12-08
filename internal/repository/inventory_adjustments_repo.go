package repository

import (
	"context"
	"database/sql"
	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
	"strings"
	"time"
)

// ==================== Inventory Adjustments ====================

func (r *InventoryRepository) ListAdjustments(ctx context.Context, page, size int, search, adjType, status string) ([]domain.InventoryAdjustment, int, error) {
	clauses := []string{"1=1"}
	args := make([]any, 0)
	if adjType != "" {
		normType := strings.ToLower(strings.TrimSpace(adjType))
		clauses = append(clauses, "(LOWER(type) = ? OR EXISTS (SELECT 1 FROM inventory_adjustment_items iai WHERE iai.adjustment_id = inventory_adjustments.id AND LOWER(COALESCE(iai.type,'')) = ?))")
		args = append(args, normType, normType)
	}
	if status != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, status)
	}
	if strings.TrimSpace(search) != "" {
		like := "%" + strings.ToLower(strings.TrimSpace(search)) + "%"
		clauses = append(clauses, "(LOWER(ref) LIKE ? OR LOWER(COALESCE(reason,'')) LIKE ?)")
		args = append(args, like, like)
	}
	where := " WHERE " + strings.Join(clauses, " AND ")

	var total int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM inventory_adjustments"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * size
	queryArgs := append(args, size, offset)
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, ref, type, COALESCE(reason,''), COALESCE(notes,''),
		        COALESCE(adjusted_by,''), COALESCE(adjusted_by_name,''),
		        COALESCE(approved_by,''), COALESCE(approved_by_name,''), approved_at,
		        COALESCE(rejected_by,''), COALESCE(rejected_by_name,''), rejected_at,
		        status, created_at, updated_at
		 FROM inventory_adjustments`+where+` ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]domain.InventoryAdjustment, 0)
	idMap := make(map[uint64]int)
	idArgs := make([]any, 0)
	for rows.Next() {
		var internalID uint64
		var a domain.InventoryAdjustment
		var appAt, rejAt, crAt, upAt sql.NullTime
		if err := rows.Scan(
			&internalID, &a.ID, &a.Type, &a.Reason, &a.Notes,
			&a.AdjustedBy, &a.AdjustedByName,
			&a.ApprovedBy, &a.ApprovedByName, &appAt,
			&a.RejectedBy, &a.RejectedByName, &rejAt,
			&a.Status, &crAt, &upAt,
		); err != nil {
			return nil, 0, err
		}
		a.ApprovedAt = formatTime(appAt)
		a.RejectedAt = formatTime(rejAt)
		a.CreatedAt = formatTime(crAt)
		a.UpdatedAt = formatTime(upAt)
		a.Items = []domain.AdjustmentItem{}
		idMap[internalID] = len(list)
		idArgs = append(idArgs, internalID)
		list = append(list, a)
	}
	if err := rows.Err(); err != nil || len(idArgs) == 0 {
		return list, total, err
	}

	itemRows, err := r.db.QueryContext(
		ctx,
		`SELECT adjustment_id, COALESCE(type,''), product_ref, COALESCE(product_name,''), COALESCE(variant_ref,''), COALESCE(variant_name,''), COALESCE(size,''), quantity, COALESCE(stock_ref,''), COALESCE(stock_name,''), COALESCE(destination_stock_ref,''), COALESCE(destination_stock_name,'')
		 FROM inventory_adjustment_items WHERE adjustment_id IN (`+placeholders(len(idArgs))+`) ORDER BY id ASC`,
		idArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var adjID uint64
		var it domain.AdjustmentItem
		if itemRows.Scan(&adjID, &it.Type, &it.ProductID, &it.ProductName, &it.VariantID, &it.VariantName, &it.Size, &it.Quantity, &it.StockID, &it.StockName, &it.DestinationStockID, &it.DestinationStockName) == nil {
			if it.Type == "" {
				it.Type = list[idMap[adjID]].Type
			}
			list[idMap[adjID]].Items = append(list[idMap[adjID]].Items, it)
		}
	}
	return list, total, itemRows.Err()
}

func (r *InventoryRepository) FindAdjustmentByRef(ctx context.Context, ref string) (*domain.InventoryAdjustment, error) {
	list, _, err := r.ListAdjustmentByWhere(ctx, "ref = ?", ref)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, sql.ErrNoRows
	}
	return &list[0], nil
}

func (r *InventoryRepository) ListAdjustmentByWhere(ctx context.Context, where string, args ...any) ([]domain.InventoryAdjustment, int, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, ref, type, COALESCE(reason,''), COALESCE(notes,''),
		        COALESCE(adjusted_by,''), COALESCE(adjusted_by_name,''),
		        COALESCE(approved_by,''), COALESCE(approved_by_name,''), approved_at,
		        COALESCE(rejected_by,''), COALESCE(rejected_by_name,''), rejected_at,
		        status, created_at, updated_at
		 FROM inventory_adjustments WHERE `+where+` LIMIT 1`,
		args...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	list := make([]domain.InventoryAdjustment, 0)
	var adjID uint64
	for rows.Next() {
		var a domain.InventoryAdjustment
		var appAt, rejAt, crAt, upAt sql.NullTime
		if err := rows.Scan(
			&adjID, &a.ID, &a.Type, &a.Reason, &a.Notes,
			&a.AdjustedBy, &a.AdjustedByName,
			&a.ApprovedBy, &a.ApprovedByName, &appAt,
			&a.RejectedBy, &a.RejectedByName, &rejAt,
			&a.Status, &crAt, &upAt,
		); err != nil {
			return nil, 0, err
		}
		a.ApprovedAt = formatTime(appAt)
		a.RejectedAt = formatTime(rejAt)
		a.CreatedAt = formatTime(crAt)
		a.UpdatedAt = formatTime(upAt)
		a.Items = []domain.AdjustmentItem{}
		list = append(list, a)
	}
	if len(list) == 0 {
		return list, 0, rows.Err()
	}
	itemRows, err := r.db.QueryContext(
		ctx,
		`SELECT COALESCE(type,''), product_ref, COALESCE(product_name,''), COALESCE(variant_ref,''), COALESCE(variant_name,''), COALESCE(size,''), quantity, COALESCE(stock_ref,''), COALESCE(stock_name,''), COALESCE(destination_stock_ref,''), COALESCE(destination_stock_name,'')
		 FROM inventory_adjustment_items WHERE adjustment_id = ? ORDER BY id ASC`,
		adjID,
	)
	if err != nil {
		return nil, 0, err
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var it domain.AdjustmentItem
		if itemRows.Scan(&it.Type, &it.ProductID, &it.ProductName, &it.VariantID, &it.VariantName, &it.Size, &it.Quantity, &it.StockID, &it.StockName, &it.DestinationStockID, &it.DestinationStockName) == nil {
			if it.Type == "" {
				it.Type = list[0].Type
			}
			list[0].Items = append(list[0].Items, it)
		}
	}
	return list, len(list), itemRows.Err()
}

func (r *InventoryRepository) CreateAdjustment(ctx context.Context, a domain.InventoryAdjustment) (*domain.InventoryAdjustment, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO inventory_adjustments (ref, type, reason, notes, adjusted_by, adjusted_by_name, status, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			auth.NewTempRef(), a.Type, emptyToNull(a.Reason), emptyToNull(a.Notes),
			emptyToNull(a.AdjustedBy), emptyToNull(a.AdjustedByName), a.Status, now, now,
		)
		if err != nil {
			return err
		}
		adjID, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "inventory_adjustments", adjID, auth.RefPrefixAdjustment)
		if err != nil {
			return err
		}
		for _, it := range a.Items {
			itemType := strings.ToLower(strings.TrimSpace(it.Type))
			if itemType == "" {
				itemType = a.Type
			}
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO inventory_adjustment_items (adjustment_id, type, product_ref, product_name, variant_ref, variant_name, size, quantity, stock_ref, stock_name, destination_stock_ref, destination_stock_name)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				adjID, emptyToNull(itemType), it.ProductID, emptyToNull(it.ProductName), emptyToNull(it.VariantID), emptyToNull(it.VariantName),
				emptyToNull(it.Size), it.Quantity, emptyToNull(it.StockID), emptyToNull(it.StockName),
				emptyToNull(it.DestinationStockID), emptyToNull(it.DestinationStockName),
			); err != nil {
				return err
			}
		}
		if a.Status == "COMPLETED" || a.Status == "APPROVED" {
			return applyAdjustmentItemsTx(ctx, tx, a.Type, a.Items)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.FindAdjustmentByRef(ctx, createdRef)
}

func (r *InventoryRepository) UpdateAdjustmentStatus(ctx context.Context, ref, status, actorRef, actorName string) error {
	return database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var adjID uint64
		var adjType string
		if err := tx.QueryRowContext(ctx, `SELECT id, type FROM inventory_adjustments WHERE ref = ? FOR UPDATE`, ref).Scan(&adjID, &adjType); err != nil {
			return err
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE inventory_adjustments SET
			    status = ?,
			    approved_by = CASE WHEN ? IN ('APPROVED','COMPLETED') AND approved_by IS NULL THEN ? ELSE approved_by END,
			    approved_by_name = CASE WHEN ? IN ('APPROVED','COMPLETED') AND approved_by_name IS NULL THEN ? ELSE approved_by_name END,
			    approved_at = CASE WHEN ? IN ('APPROVED','COMPLETED') AND approved_at IS NULL THEN UTC_TIMESTAMP(3) ELSE approved_at END,
			    rejected_by = CASE WHEN ? = 'REJECTED' AND rejected_by IS NULL THEN ? ELSE rejected_by END,
			    rejected_by_name = CASE WHEN ? = 'REJECTED' AND rejected_by_name IS NULL THEN ? ELSE rejected_by_name END,
			    rejected_at = CASE WHEN ? = 'REJECTED' AND rejected_at IS NULL THEN UTC_TIMESTAMP(3) ELSE rejected_at END,
			    updated_at = UTC_TIMESTAMP(3)
			 WHERE id = ?`,
			status,
			status, emptyToNull(actorRef), status, emptyToNull(actorName), status,
			status, emptyToNull(actorRef), status, emptyToNull(actorName), status,
			adjID,
		); err != nil {
			return err
		}
		if status == "APPROVED" || status == "COMPLETED" {
			rows, err := tx.QueryContext(
				ctx,
				`SELECT COALESCE(type,''), product_ref, COALESCE(variant_ref,''), COALESCE(size,''), quantity, COALESCE(stock_ref,''), COALESCE(destination_stock_ref,'')
				 FROM inventory_adjustment_items WHERE adjustment_id = ?`,
				adjID,
			)
			if err != nil {
				return err
			}
			var items []domain.AdjustmentItem
			for rows.Next() {
				var it domain.AdjustmentItem
				if rows.Scan(&it.Type, &it.ProductID, &it.VariantID, &it.Size, &it.Quantity, &it.StockID, &it.DestinationStockID) == nil {
					items = append(items, it)
				}
			}
			rows.Close()
			return applyAdjustmentItemsTx(ctx, tx, adjType, items)
		}
		return nil
	})
}

func applyAdjustmentItemsTx(ctx context.Context, tx *sql.Tx, adjType string, items []domain.AdjustmentItem) error {
	fallbackType := strings.ToLower(strings.TrimSpace(adjType))
	for _, it := range items {
		if it.Quantity <= 0 {
			continue
		}
		effType := strings.ToLower(strings.TrimSpace(it.Type))
		if effType == "" {
			effType = fallbackType
		}
		switch effType {
		case "add", "return":
			if err := UpsertStockDeltaTx(ctx, tx, it.ProductID, it.VariantID, it.Size, it.StockID, it.Quantity); err != nil {
				return err
			}
		case "remove", "damage":
			if _, err := DeductStockTx(ctx, tx, it.ProductID, it.VariantID, it.Size, it.StockID, it.Quantity); err != nil {
				return err
			}
		case "transfer":
			if _, err := DeductStockTx(ctx, tx, it.ProductID, it.VariantID, it.Size, it.StockID, it.Quantity); err != nil {
				return err
			}
			if it.DestinationStockID != "" {
				if err := UpsertStockDeltaTx(ctx, tx, it.ProductID, it.VariantID, it.Size, it.DestinationStockID, it.Quantity); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (r *InventoryRepository) DeleteAdjustment(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM inventory_adjustments WHERE ref = ?`, ref)
	return err
}
