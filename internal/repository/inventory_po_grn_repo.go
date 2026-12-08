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

// ==================== Purchase Orders ====================

func (r *InventoryRepository) ListPurchaseOrders(ctx context.Context, status, supplierRef string) ([]domain.PurchaseOrder, error) {
	clauses := []string{"1=1"}
	args := make([]any, 0)
	if status != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, status)
	}
	if supplierRef != "" {
		clauses = append(clauses, "supplier_ref = ?")
		args = append(args, supplierRef)
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, ref, supplier_ref, COALESCE(supplier_name,''), COALESCE(stock_ref,''), COALESCE(stock_name,''),
		        status, total_amount, COALESCE(notes,''), expected_date,
		        COALESCE(created_by,''), COALESCE(created_by_name,''),
		        COALESCE(approved_by,''), COALESCE(approved_by_name,''), approved_at,
		        COALESCE(rejected_by,''), COALESCE(rejected_by_name,''), rejected_at,
		        created_at, updated_at
		 FROM purchase_orders WHERE `+strings.Join(clauses, " AND ")+` ORDER BY created_at DESC LIMIT 1000`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.PurchaseOrder, 0)
	idMap := make(map[uint64]int)
	idArgs := make([]any, 0)

	for rows.Next() {
		var internalID uint64
		var po domain.PurchaseOrder
		var expDate, appAt, rejAt, crAt, upAt sql.NullTime
		if err := rows.Scan(
			&internalID, &po.ID, &po.SupplierID, &po.SupplierName, &po.StockID, &po.StockName,
			&po.Status, &po.TotalAmount, &po.Notes, &expDate,
			&po.CreatedBy, &po.CreatedByName,
			&po.ApprovedBy, &po.ApprovedByName, &appAt,
			&po.RejectedBy, &po.RejectedByName, &rejAt,
			&crAt, &upAt,
		); err != nil {
			return nil, err
		}
		if expDate.Valid {
			po.ExpectedDate = expDate.Time.UTC().Format("2006-01-02")
		}
		po.ApprovedAt = formatTime(appAt)
		po.RejectedAt = formatTime(rejAt)
		po.CreatedAt = formatTime(crAt)
		po.UpdatedAt = formatTime(upAt)
		po.Items = []domain.PurchaseOrderItem{}
		idMap[internalID] = len(list)
		idArgs = append(idArgs, internalID)
		list = append(list, po)
	}
	if err := rows.Err(); err != nil || len(idArgs) == 0 {
		return list, err
	}

	itemRows, err := r.db.QueryContext(
		ctx,
		`SELECT purchase_order_id, product_ref, COALESCE(product_name,''), COALESCE(variant_ref,''), COALESCE(variant_name,''), COALESCE(size,''), quantity, received_quantity, unit_cost, total_cost
		 FROM purchase_order_items WHERE purchase_order_id IN (`+placeholders(len(idArgs))+`) ORDER BY id ASC`,
		idArgs...,
	)
	if err != nil {
		return nil, err
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var poID uint64
		var it domain.PurchaseOrderItem
		if itemRows.Scan(&poID, &it.ProductID, &it.ProductName, &it.VariantID, &it.VariantName, &it.Size, &it.Quantity, &it.ReceivedQuantity, &it.UnitCost, &it.TotalCost) == nil {
			list[idMap[poID]].Items = append(list[idMap[poID]].Items, it)
		}
	}
	return list, itemRows.Err()
}

func (r *InventoryRepository) FindPurchaseOrderByRef(ctx context.Context, ref string) (*domain.PurchaseOrder, error) {
	list, err := r.ListPurchaseOrdersByWhere(ctx, "ref = ?", ref)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, sql.ErrNoRows
	}
	return &list[0], nil
}

func (r *InventoryRepository) ListPurchaseOrdersByWhere(ctx context.Context, where string, args ...any) ([]domain.PurchaseOrder, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, ref, supplier_ref, COALESCE(supplier_name,''), COALESCE(stock_ref,''), COALESCE(stock_name,''),
		        status, total_amount, COALESCE(notes,''), expected_date,
		        COALESCE(created_by,''), COALESCE(created_by_name,''),
		        COALESCE(approved_by,''), COALESCE(approved_by_name,''), approved_at,
		        COALESCE(rejected_by,''), COALESCE(rejected_by_name,''), rejected_at,
		        created_at, updated_at
		 FROM purchase_orders WHERE `+where+` LIMIT 1`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.PurchaseOrder, 0)
	var poID uint64
	for rows.Next() {
		var po domain.PurchaseOrder
		var expDate, appAt, rejAt, crAt, upAt sql.NullTime
		if err := rows.Scan(
			&poID, &po.ID, &po.SupplierID, &po.SupplierName, &po.StockID, &po.StockName,
			&po.Status, &po.TotalAmount, &po.Notes, &expDate,
			&po.CreatedBy, &po.CreatedByName,
			&po.ApprovedBy, &po.ApprovedByName, &appAt,
			&po.RejectedBy, &po.RejectedByName, &rejAt,
			&crAt, &upAt,
		); err != nil {
			return nil, err
		}
		if expDate.Valid {
			po.ExpectedDate = expDate.Time.UTC().Format("2006-01-02")
		}
		po.ApprovedAt = formatTime(appAt)
		po.RejectedAt = formatTime(rejAt)
		po.CreatedAt = formatTime(crAt)
		po.UpdatedAt = formatTime(upAt)
		po.Items = []domain.PurchaseOrderItem{}
		list = append(list, po)
	}
	if len(list) == 0 {
		return list, rows.Err()
	}

	itemRows, err := r.db.QueryContext(
		ctx,
		`SELECT product_ref, COALESCE(product_name,''), COALESCE(variant_ref,''), COALESCE(variant_name,''), COALESCE(size,''), quantity, received_quantity, unit_cost, total_cost
		 FROM purchase_order_items WHERE purchase_order_id = ? ORDER BY id ASC`,
		poID,
	)
	if err != nil {
		return nil, err
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var it domain.PurchaseOrderItem
		if itemRows.Scan(&it.ProductID, &it.ProductName, &it.VariantID, &it.VariantName, &it.Size, &it.Quantity, &it.ReceivedQuantity, &it.UnitCost, &it.TotalCost) == nil {
			list[0].Items = append(list[0].Items, it)
		}
	}
	return list, itemRows.Err()
}

func (r *InventoryRepository) CreatePurchaseOrder(ctx context.Context, po domain.PurchaseOrder) (*domain.PurchaseOrder, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var supID, stockID any
		var sid uint64
		if tx.QueryRowContext(ctx, `SELECT id FROM suppliers WHERE ref = ? LIMIT 1`, po.SupplierID).Scan(&sid) == nil {
			supID = sid
		}
		if po.StockID != "" {
			var stID uint64
			if tx.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? LIMIT 1`, po.StockID).Scan(&stID) == nil {
				stockID = stID
			}
		}

		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO purchase_orders (
			    ref, supplier_id, supplier_ref, supplier_name, stock_id, stock_ref, stock_name,
			    status, total_amount, notes, expected_date, created_by, created_by_name, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			auth.NewTempRef(), supID, po.SupplierID, emptyToNull(po.SupplierName), stockID, emptyToNull(po.StockID), emptyToNull(po.StockName),
			po.Status, po.TotalAmount, emptyToNull(po.Notes), emptyToNull(po.ExpectedDate), emptyToNull(po.CreatedBy), emptyToNull(po.CreatedByName), now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "purchase_orders", id, auth.RefPrefixPO)
		if err != nil {
			return err
		}
		return replacePOItemsTx(ctx, tx, uint64(id), po.Items)
	})
	if err != nil {
		return nil, err
	}
	return r.FindPurchaseOrderByRef(ctx, createdRef)
}

func (r *InventoryRepository) UpdatePurchaseOrder(ctx context.Context, ref string, po domain.PurchaseOrder, actorRef, actorName string) (*domain.PurchaseOrder, error) {
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM purchase_orders WHERE ref = ? LIMIT 1`, ref).Scan(&internalID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE purchase_orders SET
			    supplier_ref = ?, supplier_name = ?, stock_ref = ?, stock_name = ?,
			    status = ?, total_amount = ?, notes = ?, expected_date = ?,
			    approved_by = CASE WHEN ? = 'APPROVED' AND approved_by IS NULL THEN ? ELSE approved_by END,
			    approved_by_name = CASE WHEN ? = 'APPROVED' AND approved_by_name IS NULL THEN ? ELSE approved_by_name END,
			    approved_at = CASE WHEN ? = 'APPROVED' AND approved_at IS NULL THEN UTC_TIMESTAMP(3) ELSE approved_at END,
			    rejected_by = CASE WHEN ? = 'REJECTED' AND rejected_by IS NULL THEN ? ELSE rejected_by END,
			    rejected_by_name = CASE WHEN ? = 'REJECTED' AND rejected_by_name IS NULL THEN ? ELSE rejected_by_name END,
			    rejected_at = CASE WHEN ? = 'REJECTED' AND rejected_at IS NULL THEN UTC_TIMESTAMP(3) ELSE rejected_at END,
			    updated_at = UTC_TIMESTAMP(3)
			 WHERE id = ?`,
			po.SupplierID, emptyToNull(po.SupplierName), emptyToNull(po.StockID), emptyToNull(po.StockName),
			po.Status, po.TotalAmount, emptyToNull(po.Notes), emptyToNull(po.ExpectedDate),
			po.Status, emptyToNull(actorRef), po.Status, emptyToNull(actorName), po.Status,
			po.Status, emptyToNull(actorRef), po.Status, emptyToNull(actorName), po.Status,
			internalID,
		); err != nil {
			return err
		}
		if po.Items != nil {
			return replacePOItemsTx(ctx, tx, internalID, po.Items)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.FindPurchaseOrderByRef(ctx, ref)
}

func (r *InventoryRepository) DeletePurchaseOrder(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM purchase_orders WHERE ref = ?`, ref)
	return err
}

func replacePOItemsTx(ctx context.Context, tx *sql.Tx, poID uint64, items []domain.PurchaseOrderItem) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM purchase_order_items WHERE purchase_order_id = ?`, poID); err != nil {
		return err
	}
	for _, it := range items {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO purchase_order_items (purchase_order_id, product_ref, product_name, variant_ref, variant_name, size, quantity, received_quantity, unit_cost, total_cost)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			poID, it.ProductID, emptyToNull(it.ProductName), emptyToNull(it.VariantID), emptyToNull(it.VariantName),
			emptyToNull(it.Size), it.Quantity, it.ReceivedQuantity, it.UnitCost, it.TotalCost,
		); err != nil {
			return err
		}
	}
	return nil
}

// ==================== GRNs ====================

func (r *InventoryRepository) ListGRNs(ctx context.Context, poRef, status string) ([]domain.GRN, error) {
	clauses := []string{"1=1"}
	args := make([]any, 0)
	if poRef != "" {
		clauses = append(clauses, "purchase_order_ref = ?")
		args = append(args, poRef)
	}
	if status != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, status)
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, ref, COALESCE(purchase_order_ref,''),
		        COALESCE(supplier_ref,''), COALESCE(supplier_name,''), total_amount, COALESCE(notes,''),
		        COALESCE(received_by,''), received_date, inventory_updated, status,
		        COALESCE(approved_by,''), COALESCE(approved_by_name,''), approved_at,
		        COALESCE(rejected_by,''), COALESCE(rejected_by_name,''), rejected_at,
		        created_at, updated_at
		 FROM grns WHERE `+strings.Join(clauses, " AND ")+` ORDER BY created_at DESC LIMIT 1000`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.GRN, 0)
	idMap := make(map[uint64]int)
	idArgs := make([]any, 0)

	for rows.Next() {
		var internalID uint64
		var g domain.GRN
		var recDate, appAt, rejAt, crAt, upAt sql.NullTime
		if err := rows.Scan(
			&internalID, &g.ID, &g.PurchaseOrderID,
			&g.SupplierID, &g.SupplierName, &g.TotalAmount, &g.Notes,
			&g.ReceivedBy, &recDate, &g.InventoryUpdated, &g.Status,
			&g.ApprovedBy, &g.ApprovedByName, &appAt,
			&g.RejectedBy, &g.RejectedByName, &rejAt,
			&crAt, &upAt,
		); err != nil {
			return nil, err
		}
		if recDate.Valid {
			g.ReceivedDate = recDate.Time.UTC().Format("2006-01-02")
		}
		g.ApprovedAt = formatTime(appAt)
		g.RejectedAt = formatTime(rejAt)
		g.CreatedAt = formatTime(crAt)
		g.UpdatedAt = formatTime(upAt)
		g.Items = []domain.GRNItem{}
		idMap[internalID] = len(list)
		idArgs = append(idArgs, internalID)
		list = append(list, g)
	}
	if err := rows.Err(); err != nil || len(idArgs) == 0 {
		return list, err
	}

	itemRows, err := r.db.QueryContext(
		ctx,
		`SELECT grn_id, product_ref, COALESCE(product_name,''), COALESCE(variant_ref,''), COALESCE(variant_name,''), COALESCE(size,''), ordered_quantity, received_quantity, unit_cost, total_cost, COALESCE(stock_ref,'')
		 FROM grn_items WHERE grn_id IN (`+placeholders(len(idArgs))+`) ORDER BY id ASC`,
		idArgs...,
	)
	if err != nil {
		return nil, err
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var grnID uint64
		var it domain.GRNItem
		if itemRows.Scan(&grnID, &it.ProductID, &it.ProductName, &it.VariantID, &it.VariantName, &it.Size, &it.OrderedQuantity, &it.ReceivedQuantity, &it.UnitCost, &it.TotalCost, &it.StockID) == nil {
			list[idMap[grnID]].Items = append(list[idMap[grnID]].Items, it)
		}
	}
	return list, itemRows.Err()
}

func (r *InventoryRepository) FindGRNByRef(ctx context.Context, ref string) (*domain.GRN, error) {
	list, err := r.ListGRNByWhere(ctx, "ref = ?", ref)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, sql.ErrNoRows
	}
	return &list[0], nil
}

func (r *InventoryRepository) ListGRNByWhere(ctx context.Context, where string, args ...any) ([]domain.GRN, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, ref, COALESCE(purchase_order_ref,''),
		        COALESCE(supplier_ref,''), COALESCE(supplier_name,''), total_amount, COALESCE(notes,''),
		        COALESCE(received_by,''), received_date, inventory_updated, status,
		        COALESCE(approved_by,''), COALESCE(approved_by_name,''), approved_at,
		        COALESCE(rejected_by,''), COALESCE(rejected_by_name,''), rejected_at,
		        created_at, updated_at
		 FROM grns WHERE `+where+` LIMIT 1`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.GRN, 0)
	var grnID uint64
	for rows.Next() {
		var g domain.GRN
		var recDate, appAt, rejAt, crAt, upAt sql.NullTime
		if err := rows.Scan(
			&grnID, &g.ID, &g.PurchaseOrderID,
			&g.SupplierID, &g.SupplierName, &g.TotalAmount, &g.Notes,
			&g.ReceivedBy, &recDate, &g.InventoryUpdated, &g.Status,
			&g.ApprovedBy, &g.ApprovedByName, &appAt,
			&g.RejectedBy, &g.RejectedByName, &rejAt,
			&crAt, &upAt,
		); err != nil {
			return nil, err
		}
		if recDate.Valid {
			g.ReceivedDate = recDate.Time.UTC().Format("2006-01-02")
		}
		g.ApprovedAt = formatTime(appAt)
		g.RejectedAt = formatTime(rejAt)
		g.CreatedAt = formatTime(crAt)
		g.UpdatedAt = formatTime(upAt)
		g.Items = []domain.GRNItem{}
		list = append(list, g)
	}
	if len(list) == 0 {
		return list, rows.Err()
	}

	itemRows, err := r.db.QueryContext(
		ctx,
		`SELECT product_ref, COALESCE(product_name,''), COALESCE(variant_ref,''), COALESCE(variant_name,''), COALESCE(size,''), ordered_quantity, received_quantity, unit_cost, total_cost, COALESCE(stock_ref,'')
		 FROM grn_items WHERE grn_id = ? ORDER BY id ASC`,
		grnID,
	)
	if err != nil {
		return nil, err
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var it domain.GRNItem
		if itemRows.Scan(&it.ProductID, &it.ProductName, &it.VariantID, &it.VariantName, &it.Size, &it.OrderedQuantity, &it.ReceivedQuantity, &it.UnitCost, &it.TotalCost, &it.StockID) == nil {
			list[0].Items = append(list[0].Items, it)
		}
	}
	return list, itemRows.Err()
}

func (r *InventoryRepository) CreateGRN(ctx context.Context, g domain.GRN, approveNow bool, actorRef, actorName string) (*domain.GRN, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var poID any
		var pid uint64
		if tx.QueryRowContext(ctx, `SELECT id FROM purchase_orders WHERE ref = ? LIMIT 1`, g.PurchaseOrderID).Scan(&pid) == nil {
			poID = pid
		}
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO grns (
			    ref, purchase_order_id, purchase_order_ref,
			    supplier_ref, supplier_name, total_amount, notes, received_by, received_date,
			    inventory_updated, status, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
			auth.NewTempRef(), poID, emptyToNull(g.PurchaseOrderID),
			emptyToNull(g.SupplierID), emptyToNull(g.SupplierName), g.TotalAmount, emptyToNull(g.Notes),
			emptyToNull(g.ReceivedBy), emptyToNull(g.ReceivedDate), g.Status, now, now,
		)
		if err != nil {
			return err
		}
		grnInternalID, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "grns", grnInternalID, auth.RefPrefixGRN)
		if err != nil {
			return err
		}
		for _, it := range g.Items {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO grn_items (grn_id, product_ref, product_name, variant_ref, variant_name, size, ordered_quantity, received_quantity, unit_cost, total_cost, stock_ref)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				grnInternalID, it.ProductID, emptyToNull(it.ProductName), emptyToNull(it.VariantID), emptyToNull(it.VariantName),
				emptyToNull(it.Size), it.OrderedQuantity, it.ReceivedQuantity, it.UnitCost, it.TotalCost, emptyToNull(it.StockID),
			); err != nil {
				return err
			}
		}

		if approveNow {
			return applyGRNApprovalTx(ctx, tx, uint64(grnInternalID), pid, g.Items, actorRef, actorName)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.FindGRNByRef(ctx, createdRef)
}

func (r *InventoryRepository) UpdateGRNStatus(ctx context.Context, ref, status, actorRef, actorName string) (*domain.GRN, error) {
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var grnID uint64
		var poID sql.NullInt64
		var invUpdated bool
		if err := tx.QueryRowContext(ctx, `SELECT id, purchase_order_id, inventory_updated FROM grns WHERE ref = ? FOR UPDATE`, ref).Scan(&grnID, &poID, &invUpdated); err != nil {
			return err
		}
		if status == "APPROVED" && !invUpdated {
			items, err := loadGRNItemsTx(ctx, tx, grnID)
			if err != nil {
				return err
			}
			var poInternal uint64
			if poID.Valid {
				poInternal = uint64(poID.Int64)
			}
			return applyGRNApprovalTx(ctx, tx, grnID, poInternal, items, actorRef, actorName)
		}
		_, err := tx.ExecContext(
			ctx,
			`UPDATE grns SET
			    status = ?,
			    rejected_by = CASE WHEN ? = 'REJECTED' THEN ? ELSE rejected_by END,
			    rejected_by_name = CASE WHEN ? = 'REJECTED' THEN ? ELSE rejected_by_name END,
			    rejected_at = CASE WHEN ? = 'REJECTED' THEN UTC_TIMESTAMP(3) ELSE rejected_at END,
			    updated_at = UTC_TIMESTAMP(3)
			 WHERE id = ?`,
			status, status, emptyToNull(actorRef), status, emptyToNull(actorName), status, grnID,
		)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindGRNByRef(ctx, ref)
}

func loadGRNItemsTx(ctx context.Context, tx *sql.Tx, grnID uint64) ([]domain.GRNItem, error) {
	rows, err := tx.QueryContext(
		ctx,
		`SELECT product_ref, COALESCE(variant_ref,''), COALESCE(size,''), received_quantity, COALESCE(stock_ref,'')
		 FROM grn_items WHERE grn_id = ?`,
		grnID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []domain.GRNItem
	for rows.Next() {
		var it domain.GRNItem
		if rows.Scan(&it.ProductID, &it.VariantID, &it.Size, &it.ReceivedQuantity, &it.StockID) == nil {
			items = append(items, it)
		}
	}
	return items, rows.Err()
}

func applyGRNApprovalTx(ctx context.Context, tx *sql.Tx, grnID, poID uint64, items []domain.GRNItem, actorRef, actorName string) error {
	for _, it := range items {
		if it.ReceivedQuantity <= 0 {
			continue
		}
		if err := UpsertStockDeltaTx(ctx, tx, it.ProductID, it.VariantID, it.Size, it.StockID, it.ReceivedQuantity); err != nil {
			return err
		}
		if poID > 0 {
			_, _ = tx.ExecContext(
				ctx,
				`UPDATE purchase_order_items
				 SET received_quantity = received_quantity + ?
				 WHERE purchase_order_id = ? AND product_ref = ? AND COALESCE(variant_ref,'') = ? AND COALESCE(size,'') = ?`,
				it.ReceivedQuantity, poID, it.ProductID, it.VariantID, it.Size,
			)
		}
	}
	_, err := tx.ExecContext(
		ctx,
		`UPDATE grns SET status = 'APPROVED', inventory_updated = 1,
		        approved_by = COALESCE(approved_by, ?),
		        approved_by_name = COALESCE(approved_by_name, ?),
		        approved_at = COALESCE(approved_at, UTC_TIMESTAMP(3)),
		        updated_at = UTC_TIMESTAMP(3)
		 WHERE id = ?`,
		emptyToNull(actorRef), emptyToNull(actorName), grnID,
	)
	return err
}
