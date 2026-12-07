package database

import (
	"context"
	"database/sql"
	"fmt"

	"server/internal/auth"
)

var allowedRefTables = map[string]bool{
	"bank_accounts":         true,
	"brands":                true,
	"categories":            true,
	"combo_products":        true,
	"coupon_usage":          true,
	"coupons":               true,
	"credit_notes":          true,
	"erp_notifications":     true,
	"exchanges":             true,
	"expense_categories":    true,
	"expenses":              true,
	"grns":                  true,
	"inventory_adjustments": true,
	"notifications_sent":    true,
	"order_returns":         true,
	"otp_verifications":     true,
	"payment_methods":       true,
	"payment_records":       true,
	"pos_cart":              true,
	"product_variants":      true,
	"products":              true,
	"promotions":            true,
	"purchase_orders":       true,
	"reviews":               true,
	"roles":                 true,
	"shipping_rules":        true,
	"sizes":                 true,
	"spammers":              true,
	"stock_inventory":       true,
	"stocks":                true,
	"storefront_media":      true,
	"supplier_invoices":     true,
	"suppliers":             true,
	"users":                 true,
}

// AssignRefTx updates an inserted row's ref using its database AUTO_INCREMENT id
// inside the active transaction so generated refs are strictly collision-free.
func AssignRefTx(ctx context.Context, tx *sql.Tx, table string, id int64, prefix string) (string, error) {
	if !allowedRefTables[table] {
		return "", fmt.Errorf("assign ref: unsupported table %q", table)
	}
	if id <= 0 {
		return "", fmt.Errorf("assign ref: invalid id %d for table %s", id, table)
	}
	ref := auth.FormatRef(prefix, uint64(id))
	if _, err := tx.ExecContext(ctx, "UPDATE "+table+" SET ref = ? WHERE id = ?", ref, id); err != nil {
		return "", fmt.Errorf("assign ref on %s: %w", table, err)
	}
	return ref, nil
}

// Querier abstracts *sql.DB and *sql.Tx so repositories can compose across transactions.
type Querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// WithTx executes fn inside a SQL transaction, committing on success and rolling back on error or panic.
func WithTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	if db == nil {
		return fmt.Errorf("database connection is nil")
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}

	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback()
			panic(r)
		}
	}()

	if err := fn(tx); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return fmt.Errorf("%w (rollback failed: %v)", err, rbErr)
		}
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}
