package repository

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
)

// InventoryRepository manages MySQL persistence for stock_inventory, suppliers, POs, GRNs, and adjustments.
type InventoryRepository struct {
	db *sql.DB
}

// NewInventoryRepository creates an InventoryRepository.
func NewInventoryRepository(db *sql.DB) *InventoryRepository {
	return &InventoryRepository{db: db}
}

// ==================== Atomic Stock Helpers (usable inside *sql.Tx) ====================

func resolveProductAndStockIDs(ctx context.Context, q database.Querier, productRef, stockRef string) (uint64, uint64, error) {
	var prodID, stockID uint64
	if err := q.QueryRowContext(ctx, `SELECT id FROM products WHERE ref = ? AND is_deleted = 0 LIMIT 1`, productRef).Scan(&prodID); err != nil {
		return 0, 0, err
	}
	if err := q.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? AND is_deleted = 0 LIMIT 1`, stockRef).Scan(&stockID); err != nil {
		return 0, 0, err
	}
	return prodID, stockID, nil
}

// UpsertStockDeltaTx adds (positive) delta to stock_inventory (creating the row if absent) and recalculates product total_stock.
func UpsertStockDeltaTx(ctx context.Context, tx *sql.Tx, productRef, variantRef, size, stockRef string, delta int) error {
	prodID, stockID, err := resolveProductAndStockIDs(ctx, tx, productRef, stockRef)
	if err != nil {
		return err
	}
	var invID uint64
	err = tx.QueryRowContext(
		ctx,
		`SELECT id FROM stock_inventory WHERE product_id = ? AND variant_ref = ? AND size = ? AND stock_id = ? FOR UPDATE`,
		prodID, variantRef, size, stockID,
	).Scan(&invID)
	now := time.Now().UTC()

	if err == sql.ErrNoRows {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO stock_inventory (ref, product_id, variant_ref, size, stock_id, quantity, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			auth.NewTempRef(), prodID, variantRef, size, stockID, delta, now, now,
		)
		if err != nil {
			return err
		}
		newInvID, _ := res.LastInsertId()
		if _, err := database.AssignRefTx(ctx, tx, "stock_inventory", newInvID, auth.RefPrefixInventory); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE stock_inventory SET quantity = quantity + ?, updated_at = ? WHERE id = ?`,
			delta, now, invID,
		); err != nil {
			return err
		}
	}
	return RecalculateProductStockTx(ctx, tx, prodID)
}

// DeductStockTx subtracts qty from stock_inventory (allowing minus stock if missing/low) and recalculates product total_stock.
func DeductStockTx(ctx context.Context, tx *sql.Tx, productRef, variantRef, size, stockRef string, qty int) (bool, error) {
	prodID, stockID, err := resolveProductAndStockIDs(ctx, tx, productRef, stockRef)
	if err != nil {
		return false, err
	}
	var invID uint64
	var curQty int
	err = tx.QueryRowContext(
		ctx,
		`SELECT id, quantity FROM stock_inventory WHERE product_id = ? AND variant_ref = ? AND size = ? AND stock_id = ? FOR UPDATE`,
		prodID, variantRef, size, stockID,
	).Scan(&invID, &curQty)
	now := time.Now().UTC()

	isMinus := false
	if err == sql.ErrNoRows {
		isMinus = true
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO stock_inventory (ref, product_id, variant_ref, size, stock_id, quantity, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			auth.NewTempRef(), prodID, variantRef, size, stockID, -qty, now, now,
		)
		if err != nil {
			return isMinus, err
		}
		newInvID, _ := res.LastInsertId()
		if _, err := database.AssignRefTx(ctx, tx, "stock_inventory", newInvID, auth.RefPrefixInventory); err != nil {
			return isMinus, err
		}
	} else if err != nil {
		return false, err
	} else {
		isMinus = curQty <= 0
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE stock_inventory SET quantity = quantity - ?, updated_at = ? WHERE id = ?`,
			qty, now, invID,
		); err != nil {
			return isMinus, err
		}
	}
	return isMinus, RecalculateProductStockTx(ctx, tx, prodID)
}

// RestoreStockTx restores qty back into stock_inventory, capping at 0 when reversing a zero/minus-stock item.
func RestoreStockTx(ctx context.Context, tx *sql.Tx, productRef, variantRef, size, stockRef string, qty int, capAtZero bool) error {
	prodID, stockID, err := resolveProductAndStockIDs(ctx, tx, productRef, stockRef)
	if err != nil {
		return err
	}
	var invID uint64
	var curQty int
	err = tx.QueryRowContext(
		ctx,
		`SELECT id, quantity FROM stock_inventory WHERE product_id = ? AND variant_ref = ? AND size = ? AND stock_id = ? FOR UPDATE`,
		prodID, variantRef, size, stockID,
	).Scan(&invID, &curQty)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	newQty := curQty + qty
	if capAtZero || curQty < 0 {
		if newQty > 0 {
			newQty = 0
		}
	}
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE stock_inventory SET quantity = ?, updated_at = UTC_TIMESTAMP(3) WHERE id = ?`,
		newQty, invID,
	); err != nil {
		return err
	}
	return RecalculateProductStockTx(ctx, tx, prodID)
}

// RecalculateProductStockTx updates products.total_stock and products.in_stock from positive stock_inventory
// quantities across active stock locations and active product variants so minus stock in one size never hides
// positive sellable stock in another size.
func RecalculateProductStockTx(ctx context.Context, tx *sql.Tx, prodID uint64) error {
	_, err := tx.ExecContext(
		ctx,
		`UPDATE products p
		 SET total_stock = COALESCE((
		         SELECT SUM(CASE WHEN si.quantity > 0 THEN si.quantity ELSE 0 END)
		         FROM stock_inventory si
		         INNER JOIN stocks s ON s.id = si.stock_id
		         LEFT JOIN product_variants pv ON pv.product_id = si.product_id AND pv.ref = si.variant_ref
		         WHERE si.product_id = p.id
		           AND s.is_deleted = 0 AND s.status = 1
		           AND (pv.id IS NULL OR (pv.is_deleted = 0 AND pv.status = 1))
		     ), 0),
		     in_stock = CASE WHEN EXISTS (
		         SELECT 1
		         FROM stock_inventory si
		         INNER JOIN stocks s ON s.id = si.stock_id
		         LEFT JOIN product_variants pv ON pv.product_id = si.product_id AND pv.ref = si.variant_ref
		         WHERE si.product_id = p.id
		           AND s.is_deleted = 0 AND s.status = 1
		           AND (pv.id IS NULL OR (pv.is_deleted = 0 AND pv.status = 1))
		           AND si.quantity > 0
		     ) THEN 1 ELSE 0 END,
		     updated_at = UTC_TIMESTAMP(3)
		 WHERE p.id = ?`,
		prodID,
	)
	return err
}

// ==================== Stock Inventory CRUD ====================

func (r *InventoryRepository) ListInventory(ctx context.Context, page, size int, productRef, variantRef, variantSize, stockRef string) ([]domain.InventoryItem, int, error) {
	clauses := []string{"p.is_deleted = 0", "s.is_deleted = 0"}
	args := make([]any, 0)

	if productRef != "" {
		clauses = append(clauses, "p.ref = ?")
		args = append(args, productRef)
	}
	if variantRef != "" {
		clauses = append(clauses, "si.variant_ref = ?")
		args = append(args, variantRef)
	}
	if variantSize != "" {
		clauses = append(clauses, "si.size = ?")
		args = append(args, variantSize)
	}
	if stockRef != "" {
		clauses = append(clauses, "s.ref = ?")
		args = append(args, stockRef)
	}
	where := " WHERE " + strings.Join(clauses, " AND ")

	var total int
	if err := r.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM stock_inventory si
		 INNER JOIN products p ON p.id = si.product_id
		 INNER JOIN stocks s ON s.id = si.stock_id`+where,
		args...,
	).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * size
	queryArgs := append(args, size, offset)
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT si.ref, p.ref, p.name, si.variant_ref, COALESCE(pv.variant_name, ''), si.size,
		        s.ref, s.name, si.quantity,
		        COALESCE((SELECT pvi.url FROM product_variant_images pvi WHERE pvi.product_variant_id = pv.id ORDER BY pvi.sort_order ASC LIMIT 1), p.thumbnail_url, ''),
		        si.created_at, si.updated_at
		 FROM stock_inventory si
		 INNER JOIN products p ON p.id = si.product_id
		 INNER JOIN stocks s ON s.id = si.stock_id
		 LEFT JOIN product_variants pv ON pv.product_id = p.id AND pv.ref = si.variant_ref AND pv.is_deleted = 0`+where+`
		 ORDER BY si.updated_at DESC, si.id DESC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]domain.InventoryItem, 0)
	for rows.Next() {
		var it domain.InventoryItem
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(
			&it.ID, &it.ProductID, &it.ProductName, &it.VariantID, &it.VariantName, &it.Size,
			&it.StockID, &it.StockName, &it.Quantity, &it.Thumbnail, &createdAt, &updatedAt,
		); err != nil {
			return nil, 0, err
		}
		it.CreatedAt = formatTime(createdAt)
		it.UpdatedAt = formatTime(updatedAt)
		list = append(list, it)
	}
	return list, total, rows.Err()
}

func (r *InventoryRepository) FindInventoryByRef(ctx context.Context, ref string) (*domain.InventoryItem, error) {
	var it domain.InventoryItem
	var createdAt, updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT si.ref, p.ref, si.variant_ref, si.size, s.ref, si.quantity, si.created_at, si.updated_at
		 FROM stock_inventory si
		 INNER JOIN products p ON p.id = si.product_id
		 INNER JOIN stocks s ON s.id = si.stock_id
		 WHERE si.ref = ? LIMIT 1`,
		ref,
	).Scan(&it.ID, &it.ProductID, &it.VariantID, &it.Size, &it.StockID, &it.Quantity, &createdAt, &updatedAt)
	if err != nil {
		return nil, err
	}
	it.CreatedAt = formatTime(createdAt)
	it.UpdatedAt = formatTime(updatedAt)
	return &it, nil
}

func (r *InventoryRepository) FindInventoryBySpecs(ctx context.Context, productRef, variantRef, size, stockRef string) (*domain.InventoryItem, error) {
	var it domain.InventoryItem
	var createdAt, updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT si.ref, p.ref, si.variant_ref, si.size, s.ref, si.quantity, si.created_at, si.updated_at
		 FROM stock_inventory si
		 INNER JOIN products p ON p.id = si.product_id
		 INNER JOIN stocks s ON s.id = si.stock_id
		 WHERE p.ref = ? AND si.variant_ref = ? AND si.size = ? AND s.ref = ? LIMIT 1`,
		productRef, variantRef, size, stockRef,
	).Scan(&it.ID, &it.ProductID, &it.VariantID, &it.Size, &it.StockID, &it.Quantity, &createdAt, &updatedAt)
	if err != nil {
		return nil, err
	}
	it.CreatedAt = formatTime(createdAt)
	it.UpdatedAt = formatTime(updatedAt)
	return &it, nil
}

func (r *InventoryRepository) ListInventoryByProductAndStock(ctx context.Context, productRef, stockRef string) ([]domain.InventoryItem, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT si.ref, p.ref, si.variant_ref, si.size, s.ref, si.quantity
		 FROM stock_inventory si
		 INNER JOIN products p ON p.id = si.product_id
		 INNER JOIN stocks s ON s.id = si.stock_id
		 WHERE p.ref = ? AND s.ref = ? ORDER BY si.size ASC`,
		productRef, stockRef,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.InventoryItem, 0)
	for rows.Next() {
		var it domain.InventoryItem
		if err := rows.Scan(&it.ID, &it.ProductID, &it.VariantID, &it.Size, &it.StockID, &it.Quantity); err != nil {
			return nil, err
		}
		list = append(list, it)
	}
	return list, rows.Err()
}

func (r *InventoryRepository) SetInventoryQuantity(ctx context.Context, productRef, variantRef, size, stockRef string, qty int) (*domain.InventoryItem, error) {
	var savedRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		prodID, stockID, err := resolveProductAndStockIDs(ctx, tx, productRef, stockRef)
		if err != nil {
			return err
		}
		var invID uint64
		err = tx.QueryRowContext(
			ctx,
			`SELECT id, ref FROM stock_inventory WHERE product_id = ? AND variant_ref = ? AND size = ? AND stock_id = ? FOR UPDATE`,
			prodID, variantRef, size, stockID,
		).Scan(&invID, &savedRef)
		now := time.Now().UTC()
		if err == sql.ErrNoRows {
			res, err := tx.ExecContext(
				ctx,
				`INSERT INTO stock_inventory (ref, product_id, variant_ref, size, stock_id, quantity, created_at, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				auth.NewTempRef(), prodID, variantRef, size, stockID, qty, now, now,
			)
			if err != nil {
				return err
			}
			newInvID, _ := res.LastInsertId()
			savedRef, err = database.AssignRefTx(ctx, tx, "stock_inventory", newInvID, auth.RefPrefixInventory)
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			if _, err := tx.ExecContext(
				ctx,
				`UPDATE stock_inventory SET quantity = ?, updated_at = ? WHERE id = ?`,
				qty, now, invID,
			); err != nil {
				return err
			}
		}
		return RecalculateProductStockTx(ctx, tx, prodID)
	})
	if err != nil {
		return nil, err
	}
	return r.FindInventoryByRef(ctx, savedRef)
}

func (r *InventoryRepository) UpdateInventoryByRef(ctx context.Context, ref string, qty int) (*domain.InventoryItem, error) {
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var prodID uint64
		if err := tx.QueryRowContext(ctx, `SELECT product_id FROM stock_inventory WHERE ref = ? FOR UPDATE`, ref).Scan(&prodID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE stock_inventory SET quantity = ?, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, qty, ref); err != nil {
			return err
		}
		return RecalculateProductStockTx(ctx, tx, prodID)
	})
	if err != nil {
		return nil, err
	}
	return r.FindInventoryByRef(ctx, ref)
}

// ==================== Suppliers ====================

func (r *InventoryRepository) ListSuppliers(ctx context.Context, statusFilter, search string) ([]domain.Supplier, error) {
	clauses := []string{"is_deleted = 0"}
	args := make([]any, 0)
	if statusFilter == "active" || statusFilter == "true" {
		clauses = append(clauses, "status = 1")
	} else if statusFilter == "inactive" || statusFilter == "false" {
		clauses = append(clauses, "status = 0")
	}
	if strings.TrimSpace(search) != "" {
		like := "%" + strings.ToLower(strings.TrimSpace(search)) + "%"
		clauses = append(clauses, "(LOWER(name) LIKE ? OR LOWER(COALESCE(email,'')) LIKE ? OR LOWER(COALESCE(contact_person,'')) LIKE ? OR COALESCE(phone,'') LIKE ?)")
		args = append(args, like, like, like, like)
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, name, COALESCE(contact_person,''), COALESCE(email,''), COALESCE(phone,''),
		        COALESCE(address,''), COALESCE(city,''), COALESCE(payment_terms,''), COALESCE(notes,''),
		        status, is_deleted, created_at, updated_at
		 FROM suppliers WHERE `+strings.Join(clauses, " AND ")+` ORDER BY name ASC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.Supplier, 0)
	for rows.Next() {
		var sup domain.Supplier
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(
			&sup.ID, &sup.Name, &sup.ContactPerson, &sup.Email, &sup.Phone,
			&sup.Address, &sup.City, &sup.PaymentTerms, &sup.Notes,
			&sup.Status, &sup.IsDeleted, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		sup.CreatedAt = formatTime(createdAt)
		sup.UpdatedAt = formatTime(updatedAt)
		list = append(list, sup)
	}
	return list, rows.Err()
}

func (r *InventoryRepository) FindSupplierDropdown(ctx context.Context) ([]domain.DropdownOption, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT ref, name FROM suppliers WHERE status = 1 AND is_deleted = 0 ORDER BY name ASC`)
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

func (r *InventoryRepository) FindSupplierByRef(ctx context.Context, ref string) (*domain.Supplier, error) {
	var sup domain.Supplier
	var createdAt, updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, name, COALESCE(contact_person,''), COALESCE(email,''), COALESCE(phone,''),
		        COALESCE(address,''), COALESCE(city,''), COALESCE(payment_terms,''), COALESCE(notes,''),
		        status, is_deleted, created_at, updated_at
		 FROM suppliers WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	).Scan(
		&sup.ID, &sup.Name, &sup.ContactPerson, &sup.Email, &sup.Phone,
		&sup.Address, &sup.City, &sup.PaymentTerms, &sup.Notes,
		&sup.Status, &sup.IsDeleted, &createdAt, &updatedAt,
	)
	if err != nil {
		return nil, err
	}
	sup.CreatedAt = formatTime(createdAt)
	sup.UpdatedAt = formatTime(updatedAt)
	return &sup, nil
}

func (r *InventoryRepository) CreateSupplier(ctx context.Context, sup domain.Supplier) (*domain.Supplier, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO suppliers (ref, name, contact_person, email, phone, address, city, payment_terms, notes, status, is_deleted, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), sup.Name, emptyToNull(sup.ContactPerson), emptyToNull(sup.Email), emptyToNull(sup.Phone),
			emptyToNull(sup.Address), emptyToNull(sup.City), emptyToNull(sup.PaymentTerms), emptyToNull(sup.Notes),
			boolToTinyInt(sup.Status), now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "suppliers", id, auth.RefPrefixSupplier)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindSupplierByRef(ctx, createdRef)
}

func (r *InventoryRepository) UpdateSupplier(ctx context.Context, ref string, sup domain.Supplier) (*domain.Supplier, error) {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE suppliers SET name=?, contact_person=?, email=?, phone=?, address=?, city=?, payment_terms=?, notes=?, status=?, updated_at=UTC_TIMESTAMP(3)
		 WHERE ref = ? AND is_deleted = 0`,
		sup.Name, emptyToNull(sup.ContactPerson), emptyToNull(sup.Email), emptyToNull(sup.Phone),
		emptyToNull(sup.Address), emptyToNull(sup.City), emptyToNull(sup.PaymentTerms), emptyToNull(sup.Notes),
		boolToTinyInt(sup.Status), ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindSupplierByRef(ctx, ref)
}

func (r *InventoryRepository) SoftDeleteSupplier(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE suppliers SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, ref)
	return err
}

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
