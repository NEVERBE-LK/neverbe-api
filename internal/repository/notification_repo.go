package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
)

// NotificationRepository handles ERP notifications and POS processing counts.
type NotificationRepository struct {
	db *sql.DB
}

// NewNotificationRepository creates a new NotificationRepository.
func NewNotificationRepository(db *sql.DB) *NotificationRepository {
	return &NotificationRepository{db: db}
}

func (r *NotificationRepository) ListERP(ctx context.Context, limit int) ([]domain.Notification, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, type, title, COALESCE(message, ''), metadata, is_read, created_at
		 FROM erp_notifications
		 ORDER BY created_at DESC
		 LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.Notification, 0)
	for rows.Next() {
		var item domain.Notification
		var metaRaw []byte
		var createdAt sql.NullTime
		if err := rows.Scan(
			&item.ID,
			&item.Type,
			&item.Title,
			&item.Message,
			&metaRaw,
			&item.Read,
			&createdAt,
		); err != nil {
			continue
		}
		if len(metaRaw) > 0 && string(metaRaw) != "null" {
			_ = json.Unmarshal(metaRaw, &item.Metadata)
		}
		if createdAt.Valid {
			item.CreatedAt = createdAt.Time.UTC().Format(time.RFC3339)
		}
		list = append(list, item)
	}
	return list, nil
}

func (r *NotificationRepository) MarkAllERPRead(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, `UPDATE erp_notifications SET is_read = 1 WHERE is_read = 0`)
	return err
}

func (r *NotificationRepository) MarkERPRead(ctx context.Context, idOrRef string) error {
	if numericID, err := strconv.ParseUint(idOrRef, 10, 64); err == nil {
		_, err = r.db.ExecContext(
			ctx,
			`UPDATE erp_notifications SET is_read = 1 WHERE ref = ? OR id = ?`,
			idOrRef, numericID,
		)
		return err
	}
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE erp_notifications SET is_read = 1 WHERE ref = ?`,
		idOrRef,
	)
	return err
}

func (r *NotificationRepository) DeleteERPNotification(ctx context.Context, idOrRef string) error {
	if numericID, err := strconv.ParseUint(idOrRef, 10, 64); err == nil {
		_, err = r.db.ExecContext(
			ctx,
			`DELETE FROM erp_notifications WHERE ref = ? OR id = ?`,
			idOrRef, numericID,
		)
		return err
	}
	_, err := r.db.ExecContext(
		ctx,
		`DELETE FROM erp_notifications WHERE ref = ?`,
		idOrRef,
	)
	return err
}

func (r *NotificationRepository) DeleteAllERPNotifications(ctx context.Context, readOnly bool) (int64, error) {
	query := `DELETE FROM erp_notifications`
	if readOnly {
		query = `DELETE FROM erp_notifications WHERE is_read = 1`
	}
	res, err := r.db.ExecContext(ctx, query)
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	return affected, nil
}

// CountProcessingWebsiteOrders counts current Asia/Colombo month Website orders in Processing status.
func (r *NotificationRepository) CountProcessingWebsiteOrders(ctx context.Context) (int, error) {
	colomboNow := time.Now().In(colomboZone)
	monthStart := time.Date(colomboNow.Year(), colomboNow.Month(), 1, 0, 0, 0, 0, colomboZone)
	nextMonthStart := monthStart.AddDate(0, 1, 0)

	var count int
	err := r.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM orders
		 WHERE LOWER(COALESCE(source_from,'')) IN ('website', 'online')
		   AND UPPER(status) = 'PROCESSING'
		   AND created_at >= ? AND created_at < ?`,
		monthStart.UTC(), nextMonthStart.UTC(),
	).Scan(&count)
	return count, err
}

func (r *NotificationRepository) CreateERPNotification(ctx context.Context, typ, title, message string, metadata map[string]any) error {
	metaJSON := "{}"
	if len(metadata) > 0 {
		if b, err := json.Marshal(metadata); err == nil {
			metaJSON = string(b)
		}
	}
	return database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO erp_notifications (ref, type, title, message, metadata, is_read, created_at)
			 VALUES (?, ?, ?, ?, ?, 0, UTC_TIMESTAMP(3))`,
			auth.NewTempRef(), typ, title, message, metaJSON,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		_, err = database.AssignRefTx(ctx, tx, "erp_notifications", id, auth.RefPrefixERPNotification)
		return err
	})
}

func (r *NotificationRepository) ListNotificationsSentByOrder(ctx context.Context, orderRef string) ([]map[string]any, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, COALESCE(order_ref,''), type, to_recipient, COALESCE(content,''), COALESCE(status,''), created_at
		 FROM notifications_sent WHERE order_ref = ? ORDER BY created_at DESC`,
		orderRef,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var ref, ordRef, typ, to, content, status string
		var dt sql.NullTime
		if rows.Scan(&ref, &ordRef, &typ, &to, &content, &status, &dt) != nil {
			continue
		}
		var ts int64
		if dt.Valid {
			ts = dt.Time.UTC().UnixMilli()
		}
		out = append(out, map[string]any{
			"id":        ref,
			"orderId":   ordRef,
			"type":      typ,
			"to":        to,
			"content":   content,
			"status":    status,
			"createdAt": ts,
		})
	}
	return out, rows.Err()
}

func (r *NotificationRepository) ListAllNotificationsSent(ctx context.Context, page, pageSize int, search string) ([]map[string]any, int, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	where := "WHERE 1=1"
	var args []any
	if strings.TrimSpace(search) != "" {
		like := "%" + strings.ToLower(strings.TrimSpace(search)) + "%"
		where += " AND (LOWER(COALESCE(order_ref,'')) LIKE ? OR LOWER(to_recipient) LIKE ? OR LOWER(type) LIKE ? OR LOWER(COALESCE(content,'')) LIKE ?)"
		args = append(args, like, like, like, like)
	}
	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications_sent `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := (page - 1) * pageSize
	queryArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, COALESCE(order_ref,''), type, to_recipient, COALESCE(content,''), COALESCE(status,''), created_at
		 FROM notifications_sent `+where+` ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var ref, ordRef, typ, to, content, status string
		var dt sql.NullTime
		if rows.Scan(&ref, &ordRef, &typ, &to, &content, &status, &dt) != nil {
			continue
		}
		var ts int64
		if dt.Valid {
			ts = dt.Time.UTC().UnixMilli()
		}
		out = append(out, map[string]any{
			"id":        ref,
			"orderId":   ordRef,
			"type":      typ,
			"to":        to,
			"content":   content,
			"status":    status,
			"createdAt": ts,
		})
	}
	return out, total, rows.Err()
}
