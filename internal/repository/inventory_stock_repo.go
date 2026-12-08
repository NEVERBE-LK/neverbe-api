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

// InventoryRepository manages MySQL persistence for stock_inventory, suppliers, POs, GRNs, and adjustments.
type InventoryRepository struct {
	db *sql.DB
}

// NewInventoryRepository creates an InventoryRepository.
func NewInventoryRepository(db *sql.DB) *InventoryRepository {
	return &InventoryRepository{db: db}
}

// ==================== Atomic Stock Helpers (usable inside *sql.Tx) ====================

func resolveProductAndStockIDsForUpdate(ctx context.Context, tx *sql.Tx, productRef, stockRef string) (uint64, uint64, error) {
	var prodID, stockID uint64
	// Lock the parent product row first so concurrent stock_inventory gap inserts serialize safely without InnoDB deadlocks.
	if err := tx.QueryRowContext(ctx, `SELECT id FROM products WHERE ref = ? AND is_deleted = 0 LIMIT 1 FOR UPDATE`, productRef).Scan(&prodID); err != nil {
		return 0, 0, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT id FROM stocks WHERE ref = ? AND is_deleted = 0 LIMIT 1 LOCK IN SHARE MODE`, stockRef).Scan(&stockID); err != nil {
		return 0, 0, err
	}
	return prodID, stockID, nil
}

// UpsertStockDeltaTx adds (positive) delta to stock_inventory (creating the row if absent) and recalculates product total_stock.
func UpsertStockDeltaTx(ctx context.Context, tx *sql.Tx, productRef, variantRef, size, stockRef string, delta int) error {
	prodID, stockID, err := resolveProductAndStockIDsForUpdate(ctx, tx, productRef, stockRef)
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
	prodID, stockID, err := resolveProductAndStockIDsForUpdate(ctx, tx, productRef, stockRef)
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
	prodID, stockID, err := resolveProductAndStockIDsForUpdate(ctx, tx, productRef, stockRef)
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
		prodID, stockID, err := resolveProductAndStockIDsForUpdate(ctx, tx, productRef, stockRef)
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
