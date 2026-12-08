package database

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func TestIsRetryableTxErr(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "mariadb 1020 ER_CHECKREAD", err: &mysql.MySQLError{Number: 1020, Message: "Record has changed since last read"}, want: true},
		{name: "wrapped 1020", err: fmt.Errorf("commit tx: %w", &mysql.MySQLError{Number: 1020}), want: true},
		{name: "deadlock 1213", err: &mysql.MySQLError{Number: 1213, Message: "Deadlock found"}, want: true},
		{name: "wrapped 1213 with rollback note", err: fmt.Errorf("%w (rollback failed: none)", &mysql.MySQLError{Number: 1213}), want: true},
		{name: "duplicate entry 1062 not retryable", err: &mysql.MySQLError{Number: 1062, Message: "Duplicate entry"}, want: false},
		{name: "arbitrary error not retryable", err: errors.New("insufficient stock"), want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRetryableTxErr(tc.err); got != tc.want {
				t.Fatalf("isRetryableTxErr(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestExecWithRetry(t *testing.T) {
	t.Run("retries transient 1020 and 1213 until success", func(t *testing.T) {
		attempts := 0
		err := execWithRetry(context.Background(), func() error {
			attempts++
			if attempts == 1 {
				return &mysql.MySQLError{Number: 1020, Message: "Record has changed since last read"}
			}
			if attempts == 2 {
				return fmt.Errorf("lock: %w", &mysql.MySQLError{Number: 1213})
			}
			return nil
		})
		if err != nil {
			t.Fatalf("expected success after transient retries, got %v", err)
		}
		if attempts != 3 {
			t.Fatalf("expected 3 attempts, got %d", attempts)
		}
	})

	t.Run("does not retry non-transient errors", func(t *testing.T) {
		attempts := 0
		sentinel := errors.New("business validation failed")
		err := execWithRetry(context.Background(), func() error {
			attempts++
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("expected sentinel error, got %v", err)
		}
		if attempts != 1 {
			t.Fatalf("expected 1 attempt without retry, got %d", attempts)
		}
	})

	t.Run("caps retries at maxTxRetries", func(t *testing.T) {
		attempts := 0
		err := execWithRetry(context.Background(), func() error {
			attempts++
			return &mysql.MySQLError{Number: 1020}
		})
		if err == nil {
			t.Fatal("expected error when retries exhausted")
		}
		if attempts != maxTxRetries {
			t.Fatalf("expected %d attempts, got %d", maxTxRetries, attempts)
		}
	})

	t.Run("respects context cancellation during backoff", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Millisecond)
		defer cancel()
		err := execWithRetry(ctx, func() error {
			return &mysql.MySQLError{Number: 1020}
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
	})
}
