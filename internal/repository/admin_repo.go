package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
)

// AdminRepository manages MySQL persistence for users, roles, and spammers.
type AdminRepository struct {
	db *sql.DB
}

// NewAdminRepository creates an AdminRepository.
func NewAdminRepository(db *sql.DB) *AdminRepository {
	return &AdminRepository{db: db}
}

// ==================== Users ====================

func (r *AdminRepository) ListUsers(ctx context.Context, page, size int, search, roleFilter, statusFilter string) ([]domain.User, int, error) {
	clauses := []string{"u.is_deleted = 0"}
	args := make([]any, 0)

	if roleFilter != "" && !strings.EqualFold(roleFilter, "all") {
		clauses = append(clauses, "LOWER(u.role_ref) = LOWER(?)")
		args = append(args, roleFilter)
	}
	if statusFilter == "active" || statusFilter == "true" {
		clauses = append(clauses, "u.status = 1")
	} else if statusFilter == "inactive" || statusFilter == "false" {
		clauses = append(clauses, "u.status = 0")
	}
	if strings.TrimSpace(search) != "" {
		like := "%" + strings.ToLower(strings.TrimSpace(search)) + "%"
		clauses = append(clauses, "(LOWER(u.username) LIKE ? OR LOWER(u.email) LIKE ? OR LOWER(u.ref) LIKE ?)")
		args = append(args, like, like, like)
	}

	where := " WHERE " + strings.Join(clauses, " AND ")

	var total int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users u"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * size
	queryArgs := append(args, size, offset)
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT u.id, u.ref, u.username, u.email, COALESCE(u.phone_number, ''), COALESCE(u.photo_url, ''),
		        u.role_id, u.role_ref, COALESCE(r.permissions, '[]'), u.status, u.created_at, u.updated_at
		 FROM users u
		 LEFT JOIN roles r ON r.id = u.role_id`+where+` ORDER BY u.created_at DESC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]domain.User, 0)
	for rows.Next() {
		var u domain.User
		var permsRaw []byte
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(
			&u.ID, &u.UserID, &u.Username, &u.Email, &u.PhoneNumber, &u.PhotoURL,
			&u.RoleID, &u.Role, &permsRaw, &u.Status, &createdAt, &updatedAt,
		); err != nil {
			return nil, 0, err
		}
		u.Permissions = []string{}
		_ = json.Unmarshal(permsRaw, &u.Permissions)
		u.CreatedAt = formatTime(createdAt)
		u.UpdatedAt = formatTime(updatedAt)
		list = append(list, u)
	}
	return list, total, rows.Err()
}

func (r *AdminRepository) FindUserByRefOrEmail(ctx context.Context, refOrEmail string) (*domain.User, error) {
	var u domain.User
	var permsRaw []byte
	var createdAt, updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT u.id, u.ref, u.username, u.email, COALESCE(u.phone_number, ''), COALESCE(u.photo_url, ''),
		        u.role_id, u.role_ref, COALESCE(r.permissions, '[]'), u.status, u.created_at, u.updated_at
		 FROM users u
		 LEFT JOIN roles r ON r.id = u.role_id
		 WHERE (u.ref = ? OR LOWER(u.email) = LOWER(?)) AND u.is_deleted = 0
		 LIMIT 1`,
		refOrEmail, refOrEmail,
	).Scan(
		&u.ID, &u.UserID, &u.Username, &u.Email, &u.PhoneNumber, &u.PhotoURL,
		&u.RoleID, &u.Role, &permsRaw, &u.Status, &createdAt, &updatedAt,
	)
	if err != nil {
		return nil, err
	}
	u.Permissions = []string{}
	_ = json.Unmarshal(permsRaw, &u.Permissions)
	u.CreatedAt = formatTime(createdAt)
	u.UpdatedAt = formatTime(updatedAt)
	return &u, nil
}

func (r *AdminRepository) CreateUser(ctx context.Context, _ string, username, email, phone, photoURL, roleRef, passwordHash string, status bool) (string, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var roleID uint64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM roles WHERE LOWER(ref) = LOWER(?) LIMIT 1`, roleRef).Scan(&roleID); err != nil {
			return err
		}

		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO users (ref, username, email, phone_number, role_id, role_ref, password_hash, photo_url, auth_provider, email_verified, status, is_deleted, created_at, updated_at)
			 VALUES (?, ?, LOWER(?), ?, ?, LOWER(?), ?, ?, 'password', 1, ?, 0, ?, ?)`,
			auth.NewTempRef(), username, email, emptyToNull(phone), roleID, roleRef, emptyToNull(passwordHash), emptyToNull(photoURL), boolToTinyInt(status), now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "users", id, auth.RefPrefixUser)
		return err
	})
	return createdRef, err
}

func (r *AdminRepository) UpdateUser(ctx context.Context, ref string, username, email, phone, photoURL, roleRef string, roleID *uint64, passwordHash string, status *bool) error {
	return database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		sets := []string{"updated_at = UTC_TIMESTAMP(3)"}
		args := make([]any, 0)

		if username != "" {
			sets = append(sets, "username = ?")
			args = append(args, username)
		}
		if email != "" {
			sets = append(sets, "email = LOWER(?)")
			args = append(args, email)
		}
		if phone != "" {
			sets = append(sets, "phone_number = ?")
			args = append(args, phone)
		}
		if photoURL != "" {
			sets = append(sets, "photo_url = ?")
			args = append(args, photoURL)
		}
		if roleID != nil && roleRef != "" {
			sets = append(sets, "role_id = ?, role_ref = LOWER(?)")
			args = append(args, *roleID, roleRef)
		}
		if passwordHash != "" {
			sets = append(sets, "password_hash = ?")
			args = append(args, passwordHash)
		}
		if status != nil {
			sets = append(sets, "status = ?")
			args = append(args, boolToTinyInt(*status))
		}

		args = append(args, ref)
		if _, err := tx.ExecContext(ctx, "UPDATE users SET "+strings.Join(sets, ", ")+" WHERE ref = ? AND is_deleted = 0", args...); err != nil {
			return err
		}

		if (status != nil && !*status) || passwordHash != "" {
			_, _ = tx.ExecContext(
				ctx,
				`UPDATE user_sessions us INNER JOIN users u ON u.id = us.user_id SET us.revoked_at = UTC_TIMESTAMP(3) WHERE u.ref = ? AND us.revoked_at IS NULL`,
				ref,
			)
		}
		return nil
	})
}

func (r *AdminRepository) SoftDeleteUser(ctx context.Context, ref string) error {
	return database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		_, _ = tx.ExecContext(
			ctx,
			`UPDATE user_sessions us INNER JOIN users u ON u.id = us.user_id SET us.revoked_at = UTC_TIMESTAMP(3) WHERE u.ref = ? AND us.revoked_at IS NULL`,
			ref,
		)
		_, err := tx.ExecContext(
			ctx,
			`UPDATE users SET is_deleted = 1, status = 0, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`,
			ref,
		)
		return err
	})
}

// ==================== Roles ====================

func (r *AdminRepository) ListRoles(ctx context.Context) ([]domain.Role, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, name, COALESCE(description, ''), permissions, is_system, created_at, updated_at
		 FROM roles ORDER BY is_system DESC, name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.Role, 0)
	for rows.Next() {
		var rl domain.Role
		var permsRaw []byte
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(&rl.ID, &rl.Name, &rl.Description, &permsRaw, &rl.IsSystem, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		rl.Permissions = []string{}
		_ = json.Unmarshal(permsRaw, &rl.Permissions)
		rl.CreatedAt = formatTime(createdAt)
		rl.UpdatedAt = formatTime(updatedAt)
		list = append(list, rl)
	}
	return list, rows.Err()
}

func (r *AdminRepository) FindRoleByRef(ctx context.Context, ref string) (uint64, *domain.Role, error) {
	var internalID uint64
	var rl domain.Role
	var permsRaw []byte
	var createdAt, updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT id, ref, name, COALESCE(description, ''), permissions, is_system, created_at, updated_at
		 FROM roles WHERE LOWER(ref) = LOWER(?) LIMIT 1`,
		ref,
	).Scan(&internalID, &rl.ID, &rl.Name, &rl.Description, &permsRaw, &rl.IsSystem, &createdAt, &updatedAt)
	if err != nil {
		return 0, nil, err
	}
	rl.Permissions = []string{}
	_ = json.Unmarshal(permsRaw, &rl.Permissions)
	rl.CreatedAt = formatTime(createdAt)
	rl.UpdatedAt = formatTime(updatedAt)
	return internalID, &rl, nil
}

func (r *AdminRepository) CreateRole(ctx context.Context, rl domain.Role) error {
	now := time.Now().UTC()
	_, err := r.db.ExecContext(
		ctx,
		`INSERT INTO roles (ref, name, description, permissions, is_system, created_at, updated_at)
		 VALUES (LOWER(?), ?, ?, ?, ?, ?, ?)`,
		rl.ID, rl.Name, emptyToNull(rl.Description), marshalJSONRequired(rl.Permissions, "[]"), boolToTinyInt(rl.IsSystem), now, now,
	)
	return err
}

func (r *AdminRepository) UpdateRole(ctx context.Context, ref string, rl domain.Role) error {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE roles SET name = ?, description = ?, permissions = ?, updated_at = UTC_TIMESTAMP(3) WHERE LOWER(ref) = LOWER(?)`,
		rl.Name, emptyToNull(rl.Description), marshalJSONRequired(rl.Permissions, "[]"), ref,
	)
	return err
}

func (r *AdminRepository) DeleteRole(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM roles WHERE LOWER(ref) = LOWER(?) AND is_system = 0`, ref)
	return err
}

// ==================== Spammers ====================

func (r *AdminRepository) ListSpammers(ctx context.Context) ([]domain.SpammerRecord, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, COALESCE(name, ''), COALESCE(phone, ''), COALESCE(email, ''), COALESCE(address, ''),
		        COALESCE(city, ''), COALESCE(reason, ''), severity, created_at, updated_at
		 FROM spammers ORDER BY created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.SpammerRecord, 0)
	for rows.Next() {
		var s domain.SpammerRecord
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(&s.ID, &s.Name, &s.Phone, &s.Email, &s.Address, &s.City, &s.Reason, &s.Severity, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		s.CreatedAt = formatTime(createdAt)
		s.UpdatedAt = formatTime(updatedAt)
		list = append(list, s)
	}
	return list, rows.Err()
}

func (r *AdminRepository) CreateSpammer(ctx context.Context, s domain.SpammerRecord) (*domain.SpammerRecord, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO spammers (ref, name, phone, email, address, city, reason, severity, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			auth.NewTempRef(), emptyToNull(s.Name), emptyToNull(s.Phone), emptyToNull(s.Email), emptyToNull(s.Address),
			emptyToNull(s.City), emptyToNull(s.Reason), s.Severity, now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "spammers", id, auth.RefPrefixSpammer)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.ID = createdRef
	s.CreatedAt = formatRequiredTime(now)
	s.UpdatedAt = formatRequiredTime(now)
	return &s, nil
}

func (r *AdminRepository) DeleteSpammer(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM spammers WHERE ref = ?`, ref)
	return err
}
