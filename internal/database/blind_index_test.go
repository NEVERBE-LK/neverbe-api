package database_test

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"server/internal/auth"
	"server/internal/config"
	"server/internal/database"
)

func TestEnsureOrderBlindIndexesIdempotentAndBackfill(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN not set; skipping MySQL integration test")
	}

	encKey := "test-blind-index-encryption-key-2026"
	cfg := config.Config{
		MySQLDSN:          dsn,
		MySQLMaxOpenConns: 5,
		MySQLMaxIdleConns: 2,
		MySQLConnMaxLife:  time.Minute,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := database.Connect(ctx, cfg)
	if err != nil {
		t.Fatalf("connect test MySQL: %v", err)
	}
	defer db.Close()

	// Ensure columns/indexes exist cleanly (safe on repeated runs and against pre-migration DBs).
	if err := database.EnsureOrderBlindIndexes(ctx, db, ""); err != nil {
		t.Fatalf("EnsureOrderBlindIndexes schema check failed: %v", err)
	}

	// Track pre-existing unhashed rows so running against populated local neverbe_testing leaves no key mismatch.
	preRows, err := db.QueryContext(ctx, `SELECT id FROM orders WHERE customer_email_hash IS NULL OR customer_phone_hash IS NULL OR shipping_phone_hash IS NULL`)
	if err != nil {
		t.Fatalf("query pre-existing unhashed rows: %v", err)
	}
	var preUnhashedIDs []uint64
	for preRows.Next() {
		var id uint64
		if preRows.Scan(&id) == nil {
			preUnhashedIDs = append(preUnhashedIDs, id)
		}
	}
	_ = preRows.Close()
	if len(preUnhashedIDs) > 0 {
		t.Cleanup(func() {
			stmt, err := db.Prepare(`UPDATE orders SET customer_email_hash = NULL, customer_phone_hash = NULL, shipping_phone_hash = NULL WHERE id = ?`)
			if err != nil {
				return
			}
			defer stmt.Close()
			for _, id := range preUnhashedIDs {
				_, _ = stmt.Exec(id)
			}
		})
	}

	ordRef := "TBIX" + auth.NewRef("", 6, true)
	encEmail := auth.EncryptOrderText("Backfill.User+tag@GoogleMail.com", encKey, ordRef)
	encPhone := auth.EncryptOrderText("+94 77 555 8899", encKey, ordRef)
	encShipPhone := auth.EncryptOrderText("071-222-3344", encKey, ordRef)

	if _, err := db.ExecContext(
		ctx,
		`INSERT INTO orders (ref, payment_status, payment_method, total, status, source_from, customer_email, customer_phone, shipping_phone, created_at, updated_at)
		 VALUES (?, 'Pending', 'COD', 5000, 'Processing', 'Website', ?, ?, ?, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		ordRef, encEmail, encPhone, encShipPhone,
	); err != nil {
		t.Fatalf("insert test order: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM orders WHERE ref = ?`, ordRef)
	})

	if err := database.EnsureOrderBlindIndexes(ctx, db, encKey); err != nil {
		t.Fatalf("EnsureOrderBlindIndexes backfill failed: %v", err)
	}

	var gotEmailHash, gotPhoneHash, gotShipHash sql.NullString
	if err := db.QueryRowContext(
		ctx,
		`SELECT customer_email_hash, customer_phone_hash, shipping_phone_hash FROM orders WHERE ref = ?`,
		ordRef,
	).Scan(&gotEmailHash, &gotPhoneHash, &gotShipHash); err != nil {
		t.Fatalf("query backfilled order hashes: %v", err)
	}

	wantEmail := auth.OrderEmailBlindIndex("backfilluser@gmail.com", encKey)
	wantPhone := auth.OrderPhoneBlindIndex("0775558899", encKey)
	wantShip := auth.OrderPhoneBlindIndex("94712223344", encKey)

	if !gotEmailHash.Valid || gotEmailHash.String != wantEmail {
		t.Fatalf("customer_email_hash mismatch: got=%+v want=%q", gotEmailHash, wantEmail)
	}
	if !gotPhoneHash.Valid || gotPhoneHash.String != wantPhone {
		t.Fatalf("customer_phone_hash mismatch: got=%+v want=%q", gotPhoneHash, wantPhone)
	}
	if !gotShipHash.Valid || gotShipHash.String != wantShip {
		t.Fatalf("shipping_phone_hash mismatch: got=%+v want=%q", gotShipHash, wantShip)
	}
}
