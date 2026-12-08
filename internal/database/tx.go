package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/go-sql-driver/mysql"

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

const maxTxRetries = 5

func isRetryableTxErr(err error) bool {
	if err == nil {
		return false
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		return mysqlErr.Number == 1020 || mysqlErr.Number == 1213
	}
	return false
}

// WithTx executes fn inside a SQL transaction, committing on success and rolling back on error or panic.
// Transient serialization/concurrency errors (MariaDB ER_CHECKREAD 1020 and deadlock 1213) are retried
// with brief jittered backoff up to maxTxRetries times. Callers must make fn safe to re-run from scratch.
func WithTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	if db == nil {
		return fmt.Errorf("database connection is nil")
	}
	return execWithRetry(ctx, func() error {
		return execTxOnce(ctx, db, fn)
	})
}

func execWithRetry(ctx context.Context, attemptFn func() error) error {
	var lastErr error
	for attempt := 0; attempt < maxTxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}

		err := attemptFn()
		if err == nil {
			return nil
		}
		lastErr = err
		if !isRetryableTxErr(err) || attempt == maxTxRetries-1 {
			return err
		}

		backoff := time.Duration(5*(attempt+1)+rand.IntN(10)) * time.Millisecond
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return lastErr
}

func execTxOnce(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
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
