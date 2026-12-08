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

// CatalogRepository manages MySQL/MariaDB persistence for brands, categories, sizes, stocks, products, and variants.
type CatalogRepository struct {
	db *sql.DB
}

// NewCatalogRepository creates a CatalogRepository.
func NewCatalogRepository(db *sql.DB) *CatalogRepository {
	return &CatalogRepository{db: db}
}

// ==================== Brands ====================

func (r *CatalogRepository) ListBrands(ctx context.Context, page, size int, search, status string) ([]domain.Brand, int, error) {
	where, args := buildCatalogWhere("brands", search, status, true)

	var total int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM brands"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * size
	queryArgs := append(args, size, offset)
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, name, COALESCE(description, ''), status, is_deleted, created_at, updated_at
		 FROM brands`+where+` ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]domain.Brand, 0)
	for rows.Next() {
		var b domain.Brand
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(&b.ID, &b.Name, &b.Description, &b.Status, &b.IsDeleted, &createdAt, &updatedAt); err != nil {
			return nil, 0, err
		}
		b.CreatedAt = formatTime(createdAt)
		b.UpdatedAt = formatTime(updatedAt)
		list = append(list, b)
	}
	return list, total, rows.Err()
}

func (r *CatalogRepository) ListActiveBrands(ctx context.Context) ([]domain.Brand, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, name, COALESCE(description, ''), status, is_deleted, created_at, updated_at
		 FROM brands WHERE status = 1 AND is_deleted = 0 ORDER BY name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.Brand, 0)
	for rows.Next() {
		var b domain.Brand
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(&b.ID, &b.Name, &b.Description, &b.Status, &b.IsDeleted, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		b.CreatedAt = formatTime(createdAt)
		b.UpdatedAt = formatTime(updatedAt)
		list = append(list, b)
	}
	return list, rows.Err()
}

func (r *CatalogRepository) FindBrandDropdown(ctx context.Context) ([]domain.BrandDropdownOption, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, name
		 FROM brands WHERE status = 1 AND is_deleted = 0 ORDER BY name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.BrandDropdownOption, 0)
	for rows.Next() {
		var item domain.BrandDropdownOption
		if err := rows.Scan(&item.ID, &item.Name); err != nil {
			return nil, err
		}
		item.Label = item.Name
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *CatalogRepository) FindBrandByRef(ctx context.Context, ref string) (*domain.Brand, error) {
	var b domain.Brand
	var createdAt, updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, name, COALESCE(description, ''), status, is_deleted, created_at, updated_at
		 FROM brands WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	).Scan(&b.ID, &b.Name, &b.Description, &b.Status, &b.IsDeleted, &createdAt, &updatedAt)
	if err != nil {
		return nil, err
	}
	b.CreatedAt = formatTime(createdAt)
	b.UpdatedAt = formatTime(updatedAt)
	return &b, nil
}

func (r *CatalogRepository) CreateBrand(ctx context.Context, b domain.Brand) (*domain.Brand, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO brands (ref, name, description, status, is_deleted, created_at, updated_at)
			 VALUES (?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), b.Name, emptyToNull(b.Description), boolToTinyInt(b.Status), now, now,
		)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		createdRef, err = database.AssignRefTx(ctx, tx, "brands", id, auth.RefPrefixBrand)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindBrandByRef(ctx, createdRef)
}

func (r *CatalogRepository) UpdateBrand(ctx context.Context, ref string, b domain.Brand) (*domain.Brand, error) {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE brands SET name = ?, description = ?, status = ?, updated_at = UTC_TIMESTAMP(3)
		 WHERE ref = ? AND is_deleted = 0`,
		b.Name, emptyToNull(b.Description), boolToTinyInt(b.Status), ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindBrandByRef(ctx, ref)
}

func (r *CatalogRepository) SoftDeleteBrand(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE brands SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, ref)
	return err
}

// ==================== Categories ====================

func (r *CatalogRepository) ListCategories(ctx context.Context, page, size int, search, status string) ([]domain.Category, int, error) {
	where, args := buildCatalogWhere("categories", search, status, true)

	var total int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM categories"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * size
	queryArgs := append(args, size, offset)
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, name, COALESCE(description, ''), status, is_deleted, created_at, updated_at
		 FROM categories`+where+` ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]domain.Category, 0)
	for rows.Next() {
		var c domain.Category
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(&c.ID, &c.Name, &c.Description, &c.Status, &c.IsDeleted, &createdAt, &updatedAt); err != nil {
			return nil, 0, err
		}
		c.Active = c.Status
		c.CreatedAt = formatTime(createdAt)
		c.UpdatedAt = formatTime(updatedAt)
		list = append(list, c)
	}
	return list, total, rows.Err()
}

func (r *CatalogRepository) FindCategoryDropdown(ctx context.Context) ([]domain.DropdownOption, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT ref, name FROM categories WHERE status = 1 AND is_deleted = 0 ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.DropdownOption, 0)
	for rows.Next() {
		var opt domain.DropdownOption
		if err := rows.Scan(&opt.ID, &opt.Label); err != nil {
			return nil, err
		}
		out = append(out, opt)
	}
	return out, rows.Err()
}

func (r *CatalogRepository) FindCategoryByRef(ctx context.Context, ref string) (*domain.Category, error) {
	var c domain.Category
	var createdAt, updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, name, COALESCE(description, ''), status, is_deleted, created_at, updated_at
		 FROM categories WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	).Scan(&c.ID, &c.Name, &c.Description, &c.Status, &c.IsDeleted, &createdAt, &updatedAt)
	if err != nil {
		return nil, err
	}
	c.Active = c.Status
	c.CreatedAt = formatTime(createdAt)
	c.UpdatedAt = formatTime(updatedAt)
	return &c, nil
}

func (r *CatalogRepository) CreateCategory(ctx context.Context, c domain.Category) (*domain.Category, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO categories (ref, name, description, status, is_deleted, created_at, updated_at)
			 VALUES (?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), c.Name, emptyToNull(c.Description), boolToTinyInt(c.Status), now, now,
		)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		createdRef, err = database.AssignRefTx(ctx, tx, "categories", id, auth.RefPrefixCategory)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindCategoryByRef(ctx, createdRef)
}

func (r *CatalogRepository) UpdateCategory(ctx context.Context, ref string, c domain.Category) (*domain.Category, error) {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE categories SET name = ?, description = ?, status = ?, updated_at = UTC_TIMESTAMP(3)
		 WHERE ref = ? AND is_deleted = 0`,
		c.Name, emptyToNull(c.Description), boolToTinyInt(c.Status), ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindCategoryByRef(ctx, ref)
}

func (r *CatalogRepository) SoftDeleteCategory(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE categories SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, ref)
	return err
}

// ==================== Sizes ====================

func (r *CatalogRepository) ListSizes(ctx context.Context, page, size int, search, status string) ([]domain.Size, int, error) {
	where, args := buildCatalogWhere("sizes", search, status, true)

	var total int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sizes"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * size
	queryArgs := append(args, size, offset)
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, name, name_lower, status, is_deleted, created_at, updated_at
		 FROM sizes`+where+` ORDER BY name ASC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]domain.Size, 0)
	for rows.Next() {
		var s domain.Size
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(&s.ID, &s.Name, &s.NameLower, &s.Status, &s.IsDeleted, &createdAt, &updatedAt); err != nil {
			return nil, 0, err
		}
		s.CreatedAt = formatTime(createdAt)
		s.UpdatedAt = formatTime(updatedAt)
		list = append(list, s)
	}
	return list, total, rows.Err()
}

func (r *CatalogRepository) FindSizeDropdown(ctx context.Context) ([]domain.DropdownOption, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT ref, name FROM sizes WHERE status = 1 AND is_deleted = 0 ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.DropdownOption, 0)
	for rows.Next() {
		var opt domain.DropdownOption
		if err := rows.Scan(&opt.ID, &opt.Label); err != nil {
			return nil, err
		}
		out = append(out, opt)
	}
	return out, rows.Err()
}

func (r *CatalogRepository) FindSizeByRef(ctx context.Context, ref string) (*domain.Size, error) {
	var s domain.Size
	var createdAt, updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, name, name_lower, status, is_deleted, created_at, updated_at
		 FROM sizes WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	).Scan(&s.ID, &s.Name, &s.NameLower, &s.Status, &s.IsDeleted, &createdAt, &updatedAt)
	if err != nil {
		return nil, err
	}
	s.CreatedAt = formatTime(createdAt)
	s.UpdatedAt = formatTime(updatedAt)
	return &s, nil
}

func (r *CatalogRepository) CreateSize(ctx context.Context, s domain.Size) (*domain.Size, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO sizes (ref, name, name_lower, status, is_deleted, created_at, updated_at)
			 VALUES (?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), s.Name, strings.ToLower(s.Name), boolToTinyInt(s.Status), now, now,
		)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		createdRef, err = database.AssignRefTx(ctx, tx, "sizes", id, auth.RefPrefixSize)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindSizeByRef(ctx, createdRef)
}

func (r *CatalogRepository) UpdateSize(ctx context.Context, ref string, s domain.Size) (*domain.Size, error) {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE sizes SET name = ?, name_lower = ?, status = ?, updated_at = UTC_TIMESTAMP(3)
		 WHERE ref = ? AND is_deleted = 0`,
		s.Name, strings.ToLower(s.Name), boolToTinyInt(s.Status), ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindSizeByRef(ctx, ref)
}

func (r *CatalogRepository) SoftDeleteSize(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE sizes SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, ref)
	return err
}

// ==================== Stocks ====================

func (r *CatalogRepository) ListStocks(ctx context.Context, page, size int, search, status string) ([]domain.Stock, int, error) {
	where, args := buildCatalogWhere("stocks", search, status, true)

	var total int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM stocks"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * size
	queryArgs := append(args, size, offset)
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, name, COALESCE(address, ''), tags, status, is_deleted, created_at, updated_at
		 FROM stocks`+where+` ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]domain.Stock, 0)
	for rows.Next() {
		var st domain.Stock
		var tagsRaw []byte
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(&st.ID, &st.Name, &st.Address, &tagsRaw, &st.Status, &st.IsDeleted, &createdAt, &updatedAt); err != nil {
			return nil, 0, err
		}
		unmarshalJSONSlice(tagsRaw, &st.Tags)
		st.CreatedAt = formatTime(createdAt)
		st.UpdatedAt = formatTime(updatedAt)
		list = append(list, st)
	}
	return list, total, rows.Err()
}

func (r *CatalogRepository) FindStockDropdown(ctx context.Context) ([]domain.DropdownOption, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT ref, name FROM stocks WHERE status = 1 AND is_deleted = 0 ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.DropdownOption, 0)
	for rows.Next() {
		var opt domain.DropdownOption
		if err := rows.Scan(&opt.ID, &opt.Label); err != nil {
			return nil, err
		}
		out = append(out, opt)
	}
	return out, rows.Err()
}

func (r *CatalogRepository) FindStockByRef(ctx context.Context, ref string) (*domain.Stock, error) {
	var st domain.Stock
	var tagsRaw []byte
	var createdAt, updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, name, COALESCE(address, ''), tags, status, is_deleted, created_at, updated_at
		 FROM stocks WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	).Scan(&st.ID, &st.Name, &st.Address, &tagsRaw, &st.Status, &st.IsDeleted, &createdAt, &updatedAt)
	if err != nil {
		return nil, err
	}
	unmarshalJSONSlice(tagsRaw, &st.Tags)
	st.CreatedAt = formatTime(createdAt)
	st.UpdatedAt = formatTime(updatedAt)
	return &st, nil
}

func (r *CatalogRepository) CreateStock(ctx context.Context, st domain.Stock) (*domain.Stock, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO stocks (ref, name, address, tags, status, is_deleted, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), st.Name, emptyToNull(st.Address), marshalJSONOrNull(st.Tags), boolToTinyInt(st.Status), now, now,
		)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		createdRef, err = database.AssignRefTx(ctx, tx, "stocks", id, auth.RefPrefixStock)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindStockByRef(ctx, createdRef)
}

func (r *CatalogRepository) UpdateStock(ctx context.Context, ref string, st domain.Stock) (*domain.Stock, error) {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE stocks SET name = ?, address = ?, tags = ?, status = ?, updated_at = UTC_TIMESTAMP(3)
		 WHERE ref = ? AND is_deleted = 0`,
		st.Name, emptyToNull(st.Address), marshalJSONOrNull(st.Tags), boolToTinyInt(st.Status), ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindStockByRef(ctx, ref)
}

func (r *CatalogRepository) SoftDeleteStock(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE stocks SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, ref)
	return err
}

func buildCatalogWhere(table, search, status string, hasName bool) (string, []any) {
	clauses := []string{"is_deleted = 0"}
	args := make([]any, 0)

	if status == "active" || status == "true" {
		clauses = append(clauses, "status = 1")
	} else if status == "inactive" || status == "false" {
		clauses = append(clauses, "status = 0")
	}
	if search != "" && hasName {
		clauses = append(clauses, "LOWER(name) LIKE ?")
		args = append(args, "%"+strings.ToLower(strings.TrimSpace(search))+"%")
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

func emptyToNull(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}
