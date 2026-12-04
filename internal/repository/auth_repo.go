package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"server/internal/database"
	"server/internal/domain"
)

// AuthRepository encapsulates MySQL persistence for users and stateful JWT sessions.
type AuthRepository struct {
	db *sql.DB
}

// NewAuthRepository creates a new AuthRepository.
func NewAuthRepository(db *sql.DB) *AuthRepository {
	return &AuthRepository{db: db}
}

func (r *AuthRepository) FindUserByIdentifier(ctx context.Context, identifier string) (*domain.User, string, error) {
	return r.scanUser(
		ctx,
		`SELECT u.id, u.ref, u.username, u.email, COALESCE(u.phone_number, ''), COALESCE(u.photo_url, ''),
		        u.role_id, u.role_ref, COALESCE(u.password_hash, ''), COALESCE(r.permissions, '[]'), u.status,
		        u.created_at, u.updated_at
		 FROM users u
		 LEFT JOIN roles r ON r.id = u.role_id
		 WHERE (LOWER(u.email) = LOWER(?) OR LOWER(u.username) = LOWER(?) OR LOWER(u.ref) = LOWER(?))
		   AND u.is_deleted = 0
		 LIMIT 1`,
		identifier, identifier, identifier,
	)
}

func (r *AuthRepository) FindUserByID(ctx context.Context, userID uint64) (*domain.User, string, error) {
	return r.scanUser(
		ctx,
		`SELECT u.id, u.ref, u.username, u.email, COALESCE(u.phone_number, ''), COALESCE(u.photo_url, ''),
		        u.role_id, u.role_ref, COALESCE(u.password_hash, ''), COALESCE(r.permissions, '[]'), u.status,
		        u.created_at, u.updated_at
		 FROM users u
		 LEFT JOIN roles r ON r.id = u.role_id
		 WHERE u.id = ? AND u.is_deleted = 0
		 LIMIT 1`,
		userID,
	)
}

func (r *AuthRepository) scanUser(ctx context.Context, query string, args ...any) (*domain.User, string, error) {
	var u domain.User
	var passwordHash string
	var permsRaw []byte
	var createdAt, updatedAt sql.NullTime

	err := r.db.QueryRowContext(ctx, query, args...).Scan(
		&u.ID,
		&u.UserID,
		&u.Username,
		&u.Email,
		&u.PhoneNumber,
		&u.PhotoURL,
		&u.RoleID,
		&u.Role,
		&passwordHash,
		&permsRaw,
		&u.Status,
		&createdAt,
		&updatedAt,
	)
	if err != nil {
		return nil, "", err
	}

	u.Permissions = []string{}
	_ = json.Unmarshal(permsRaw, &u.Permissions)
	if createdAt.Valid {
		u.CreatedAt = createdAt.Time.UTC().Format(time.RFC3339)
	}
	if updatedAt.Valid {
		u.UpdatedAt = updatedAt.Time.UTC().Format(time.RFC3339)
	}
	return &u, passwordHash, nil
}

func (r *AuthRepository) UpdatePasswordHash(ctx context.Context, userID uint64, hash string) error {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE users SET password_hash = ?, updated_at = UTC_TIMESTAMP(3) WHERE id = ?`,
		hash, userID,
	)
	return err
}

func (r *AuthRepository) CreateSession(ctx context.Context, sess domain.SessionRecord) error {
	return database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO user_sessions (jti, user_id, user_agent, ip_address, expires_at, last_used_at, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			sess.JTI, sess.UserID, sess.UserAgent, sess.IPAddress, sess.ExpiresAt, sess.Now, sess.Now,
		); err != nil {
			return err
		}
		_, err := tx.ExecContext(
			ctx,
			`UPDATE users SET last_login_at = ? WHERE id = ?`,
			sess.Now, sess.UserID,
		)
		return err
	})
}

func (r *AuthRepository) RevokeSession(ctx context.Context, jti string) error {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE user_sessions SET revoked_at = UTC_TIMESTAMP(3) WHERE jti = ? AND revoked_at IS NULL`,
		jti,
	)
	return err
}
