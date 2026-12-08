package database

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"

	"server/internal/auth"
)

type blindIndexColumnSpec struct {
	name      string
	afterCol  string
	indexName string
}

var orderBlindIndexSpecs = []blindIndexColumnSpec{
	{name: "customer_email_hash", afterCol: "customer_phone", indexName: "idx_orders_customer_email_hash"},
	{name: "customer_phone_hash", afterCol: "customer_email_hash", indexName: "idx_orders_customer_phone_hash"},
	{name: "shipping_phone_hash", afterCol: "shipping_phone", indexName: "idx_orders_shipping_phone_hash"},
}

// EnsureOrderBlindIndexes idempotently creates the orders email/phone HMAC-SHA256 blind-index columns
// and indexes (compatible with MySQL 8.4 and MariaDB 11.8) and backfills any unhashed rows in batches.
func EnsureOrderBlindIndexes(ctx context.Context, db *sql.DB, encryptionKey string) error {
	if db == nil {
		return nil
	}

	for _, spec := range orderBlindIndexSpecs {
		var colExists int
		if err := db.QueryRowContext(
			ctx,
			`SELECT COUNT(*) FROM information_schema.columns
			 WHERE table_schema = DATABASE() AND table_name = 'orders' AND column_name = ?`,
			spec.name,
		).Scan(&colExists); err != nil {
			return fmt.Errorf("check orders.%s column: %w", spec.name, err)
		}
		if colExists == 0 {
			stmt := fmt.Sprintf("ALTER TABLE `orders` ADD COLUMN `%s` CHAR(64) NULL AFTER `%s`", spec.name, spec.afterCol)
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("add orders.%s column: %w", spec.name, err)
			}
			slog.Info("added orders blind-index column", "column", spec.name)
		}

		var idxExists int
		if err := db.QueryRowContext(
			ctx,
			`SELECT COUNT(*) FROM information_schema.statistics
			 WHERE table_schema = DATABASE() AND table_name = 'orders' AND index_name = ?`,
			spec.indexName,
		).Scan(&idxExists); err != nil {
			return fmt.Errorf("check %s index: %w", spec.indexName, err)
		}
		if idxExists == 0 {
			stmt := fmt.Sprintf("CREATE INDEX `%s` ON `orders` (`%s`)", spec.indexName, spec.name)
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("create %s index: %w", spec.indexName, err)
			}
			slog.Info("created orders blind-index index", "index", spec.indexName)
		}
	}

	if strings.TrimSpace(encryptionKey) == "" {
		return nil
	}

	totalBackfilled, err := backfillOrderBlindIndexes(ctx, db, encryptionKey)
	if err != nil {
		return err
	}
	if totalBackfilled > 0 {
		slog.Info("backfilled orders blind-index digests", "rows", totalBackfilled)
	}
	return nil
}

func backfillOrderBlindIndexes(ctx context.Context, db *sql.DB, encryptionKey string) (int, error) {
	const batchSize = 500
	total := 0

	for {
		type backfillRow struct {
			id       uint64
			ref      string
			cEmail   string
			cPhone   string
			sPhone   string
			emailIdx string
			phoneIdx string
			shipIdx  string
		}

		rows, err := db.QueryContext(
			ctx,
			`SELECT id, ref, COALESCE(customer_email, ''), COALESCE(customer_phone, ''), COALESCE(shipping_phone, '')
			 FROM orders
			 WHERE customer_email_hash IS NULL OR customer_phone_hash IS NULL OR shipping_phone_hash IS NULL
			 ORDER BY id ASC
			 LIMIT ?`,
			batchSize,
		)
		if err != nil {
			return total, fmt.Errorf("query unhashed orders: %w", err)
		}

		var batch []backfillRow
		for rows.Next() {
			var r backfillRow
			if err := rows.Scan(&r.id, &r.ref, &r.cEmail, &r.cPhone, &r.sPhone); err != nil {
				_ = rows.Close()
				return total, fmt.Errorf("scan unhashed order: %w", err)
			}
			decEmail := auth.DecryptOrderText(r.cEmail, encryptionKey, r.ref)
			decPhone := auth.DecryptOrderText(r.cPhone, encryptionKey, r.ref)
			decShipPhone := auth.DecryptOrderText(r.sPhone, encryptionKey, r.ref)
			r.emailIdx = auth.OrderEmailBlindIndex(decEmail, encryptionKey)
			r.phoneIdx = auth.OrderPhoneBlindIndex(decPhone, encryptionKey)
			r.shipIdx = auth.OrderPhoneBlindIndex(decShipPhone, encryptionKey)
			batch = append(batch, r)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return total, fmt.Errorf("iterate unhashed orders: %w", err)
		}
		_ = rows.Close()

		if len(batch) == 0 {
			return total, nil
		}

		if err := WithTx(ctx, db, func(tx *sql.Tx) error {
			stmt, err := tx.PrepareContext(
				ctx,
				`UPDATE orders
				 SET customer_email_hash = ?, customer_phone_hash = ?, shipping_phone_hash = ?
				 WHERE id = ?`,
			)
			if err != nil {
				return err
			}
			defer stmt.Close()

			for _, r := range batch {
				if _, err := stmt.ExecContext(ctx, r.emailIdx, r.phoneIdx, r.shipIdx, r.id); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return total, fmt.Errorf("update orders blind indexes: %w", err)
		}

		total += len(batch)
		if len(batch) < batchSize {
			return total, nil
		}
	}
}
