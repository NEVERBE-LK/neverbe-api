package repository

import (
	"context"
	"database/sql"
	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
	"strings"
	"time"
)

// ==================== Suppliers ====================

func (r *InventoryRepository) ListSuppliers(ctx context.Context, statusFilter, search string) ([]domain.Supplier, error) {
	clauses := []string{"is_deleted = 0"}
	args := make([]any, 0)
	if statusFilter == "active" || statusFilter == "true" {
		clauses = append(clauses, "status = 1")
	} else if statusFilter == "inactive" || statusFilter == "false" {
		clauses = append(clauses, "status = 0")
	}
	if strings.TrimSpace(search) != "" {
		like := "%" + strings.ToLower(strings.TrimSpace(search)) + "%"
		clauses = append(clauses, "(LOWER(name) LIKE ? OR LOWER(COALESCE(email,'')) LIKE ? OR LOWER(COALESCE(contact_person,'')) LIKE ? OR COALESCE(phone,'') LIKE ?)")
		args = append(args, like, like, like, like)
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, name, COALESCE(contact_person,''), COALESCE(email,''), COALESCE(phone,''),
		        COALESCE(address,''), COALESCE(city,''), COALESCE(payment_terms,''), COALESCE(notes,''),
		        status, is_deleted, created_at, updated_at
		 FROM suppliers WHERE `+strings.Join(clauses, " AND ")+` ORDER BY name ASC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.Supplier, 0)
	for rows.Next() {
		var sup domain.Supplier
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(
			&sup.ID, &sup.Name, &sup.ContactPerson, &sup.Email, &sup.Phone,
			&sup.Address, &sup.City, &sup.PaymentTerms, &sup.Notes,
			&sup.Status, &sup.IsDeleted, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		sup.CreatedAt = formatTime(createdAt)
		sup.UpdatedAt = formatTime(updatedAt)
		list = append(list, sup)
	}
	return list, rows.Err()
}

func (r *InventoryRepository) FindSupplierDropdown(ctx context.Context) ([]domain.DropdownOption, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT ref, name FROM suppliers WHERE status = 1 AND is_deleted = 0 ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.DropdownOption, 0)
	for rows.Next() {
		var o domain.DropdownOption
		if rows.Scan(&o.ID, &o.Label) == nil {
			out = append(out, o)
		}
	}
	return out, rows.Err()
}

func (r *InventoryRepository) FindSupplierByRef(ctx context.Context, ref string) (*domain.Supplier, error) {
	var sup domain.Supplier
	var createdAt, updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, name, COALESCE(contact_person,''), COALESCE(email,''), COALESCE(phone,''),
		        COALESCE(address,''), COALESCE(city,''), COALESCE(payment_terms,''), COALESCE(notes,''),
		        status, is_deleted, created_at, updated_at
		 FROM suppliers WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	).Scan(
		&sup.ID, &sup.Name, &sup.ContactPerson, &sup.Email, &sup.Phone,
		&sup.Address, &sup.City, &sup.PaymentTerms, &sup.Notes,
		&sup.Status, &sup.IsDeleted, &createdAt, &updatedAt,
	)
	if err != nil {
		return nil, err
	}
	sup.CreatedAt = formatTime(createdAt)
	sup.UpdatedAt = formatTime(updatedAt)
	return &sup, nil
}

func (r *InventoryRepository) CreateSupplier(ctx context.Context, sup domain.Supplier) (*domain.Supplier, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO suppliers (ref, name, contact_person, email, phone, address, city, payment_terms, notes, status, is_deleted, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), sup.Name, emptyToNull(sup.ContactPerson), emptyToNull(sup.Email), emptyToNull(sup.Phone),
			emptyToNull(sup.Address), emptyToNull(sup.City), emptyToNull(sup.PaymentTerms), emptyToNull(sup.Notes),
			boolToTinyInt(sup.Status), now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "suppliers", id, auth.RefPrefixSupplier)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindSupplierByRef(ctx, createdRef)
}

func (r *InventoryRepository) UpdateSupplier(ctx context.Context, ref string, sup domain.Supplier) (*domain.Supplier, error) {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE suppliers SET name=?, contact_person=?, email=?, phone=?, address=?, city=?, payment_terms=?, notes=?, status=?, updated_at=UTC_TIMESTAMP(3)
		 WHERE ref = ? AND is_deleted = 0`,
		sup.Name, emptyToNull(sup.ContactPerson), emptyToNull(sup.Email), emptyToNull(sup.Phone),
		emptyToNull(sup.Address), emptyToNull(sup.City), emptyToNull(sup.PaymentTerms), emptyToNull(sup.Notes),
		boolToTinyInt(sup.Status), ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindSupplierByRef(ctx, ref)
}

func (r *InventoryRepository) SoftDeleteSupplier(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE suppliers SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, ref)
	return err
}
