package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"server/internal/auth"
	"server/internal/database"
	"strings"

	"github.com/go-sql-driver/mysql"
)

// NotificationDedupeKey builds a fixed-length deterministic deduplication key for notifications_sent.
func NotificationDedupeKey(parts ...string) string {
	h := sha256.New()
	for i, p := range parts {
		if i > 0 {
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte(p))
	}
	return "ns:" + hex.EncodeToString(h.Sum(nil))[:48]
}

func isDuplicateNotificationKeyErr(err error) bool {
	if err == nil {
		return false
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
		return strings.Contains(mysqlErr.Message, "uq_notifications_sent_dedupe") ||
			strings.Contains(mysqlErr.Message, "dedupe_key")
	}
	return false
}

func (r *OrderRepository) HasSentNotification(ctx context.Context, orderRef, hashVal, notifType string) (bool, error) {
	var count int
	err := r.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM notifications_sent
		 WHERE order_ref = ? AND hash_value = ? AND type = ? AND COALESCE(status, '') IN ('SENDING', 'SENT')`,
		orderRef, hashVal, notifType,
	).Scan(&count)
	return count > 0, err
}

// ClaimNotification atomically reserves delivery in notifications_sent before dispatching externally.
// Returns (claimRef, true, nil) if this caller owns delivery, or ("", false, nil) if an identical non-failed notification exists.
func (r *OrderRepository) ClaimNotification(
	ctx context.Context,
	orderRef, notifType, to, content, hashVal, dedupeKey string,
) (string, bool, error) {
	dedupeKey = strings.TrimSpace(dedupeKey)
	if dedupeKey == "" {
		return "", false, errors.New("dedupeKey is required")
	}

	var claimRef string
	claimed := false
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		trimmedOrder := strings.TrimSpace(orderRef)
		if trimmedOrder != "" {
			var oid uint64
			err := tx.QueryRowContext(ctx, `SELECT id FROM orders WHERE ref = ? FOR UPDATE`, trimmedOrder).Scan(&oid)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if strings.TrimSpace(hashVal) != "" {
				var existing int
				if err := tx.QueryRowContext(
					ctx,
					`SELECT COUNT(*) FROM notifications_sent
					 WHERE order_ref = ? AND type = ? AND hash_value = ? AND COALESCE(status, '') IN ('SENDING', 'SENT')`,
					trimmedOrder, notifType, hashVal,
				).Scan(&existing); err != nil {
					return err
				}
				if existing > 0 {
					return nil
				}
			}
		}

		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO notifications_sent (ref, order_ref, type, to_recipient, content, status, hash_value, dedupe_key, created_at)
			 VALUES (?, ?, ?, ?, ?, 'SENDING', ?, ?, UTC_TIMESTAMP(3))`,
			auth.NewTempRef(), emptyToNull(trimmedOrder), notifType, to, emptyToNull(content), emptyToNull(hashVal), dedupeKey,
		)
		if err != nil {
			if isDuplicateNotificationKeyErr(err) {
				return nil
			}
			return err
		}
		id, _ := res.LastInsertId()
		ref, err := database.AssignRefTx(ctx, tx, "notifications_sent", id, auth.RefPrefixNotification)
		if err != nil {
			return err
		}
		claimRef = ref
		claimed = true
		return nil
	})
	if err != nil {
		return "", false, err
	}
	return claimRef, claimed, nil
}

// FinalizeNotificationClaim marks a claimed notification SENT or FAILED.
// Marking FAILED clears dedupe_key so legitimate retries remain possible while keeping audit history.
func (r *OrderRepository) FinalizeNotificationClaim(ctx context.Context, claimRef, status, content string) error {
	if strings.TrimSpace(claimRef) == "" {
		return nil
	}
	st := strings.ToUpper(strings.TrimSpace(status))
	if st == "FAILED" {
		_, err := r.db.ExecContext(
			ctx,
			`UPDATE notifications_sent SET status = 'FAILED', dedupe_key = NULL, content = COALESCE(NULLIF(?, ''), content) WHERE ref = ?`,
			content, claimRef,
		)
		return err
	}
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE notifications_sent SET status = ?, content = COALESCE(NULLIF(?, ''), content) WHERE ref = ?`,
		st, content, claimRef,
	)
	return err
}

func (r *OrderRepository) LogSentNotification(ctx context.Context, orderRef, notifType, to, content, status, hashVal string) error {
	return database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO notifications_sent (ref, order_ref, type, to_recipient, content, status, hash_value, dedupe_key, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, NULL, UTC_TIMESTAMP(3))`,
			auth.NewTempRef(), emptyToNull(orderRef), notifType, to, emptyToNull(content), emptyToNull(status), emptyToNull(hashVal),
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		_, err = database.AssignRefTx(ctx, tx, "notifications_sent", id, auth.RefPrefixNotification)
		return err
	})
}
