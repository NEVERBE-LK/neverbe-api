package database_test

import (
	"context"
	"os"
	"testing"
	"time"

	"server/internal/config"
	"server/internal/database"
)

func TestConnectAndSchema(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN not set; skipping MySQL integration test")
	}

	cfg := config.Config{
		MySQLDSN:          dsn,
		MySQLMaxOpenConns: 5,
		MySQLMaxIdleConns: 2,
		MySQLConnMaxLife:  time.Minute,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	db, err := database.Connect(ctx, cfg)
	if err != nil {
		t.Fatalf("connect to test MySQL: %v", err)
	}
	defer db.Close()

	var one int
	if err := db.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("SELECT 1 failed: one=%d err=%v", one, err)
	}

	var tableCount int
	if err := db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM information_schema.tables
		WHERE table_schema = DATABASE()
	`).Scan(&tableCount); err != nil {
		t.Fatalf("count schema tables: %v", err)
	}

	if tableCount != 48 {
		t.Fatalf("expected 48 tables in test database, got %d", tableCount)
	}
}
