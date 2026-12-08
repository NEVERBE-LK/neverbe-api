package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
)

// MarketingRepository manages combos, coupons, coupon_usage, and promotions in MySQL.
type MarketingRepository struct {
	db            *sql.DB
	encryptionKey string
}

// NewMarketingRepository creates a MarketingRepository.
func NewMarketingRepository(db *sql.DB, encryptionKey string) *MarketingRepository {
	return &MarketingRepository{db: db, encryptionKey: encryptionKey}
}

// ==================== Combos ====================

func (r *MarketingRepository) ListCombos(ctx context.Context, page, size int, activeOnly bool) ([]domain.ComboProduct, int, error) {
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	where := "WHERE is_deleted = 0"
	var args []any
	if activeOnly {
		where += " AND UPPER(status) = 'ACTIVE' AND (start_date IS NULL OR start_date <= UTC_TIMESTAMP(3)) AND (end_date IS NULL OR end_date >= UTC_TIMESTAMP(3))"
	}

	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM combo_products `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * size
	queryArgs := append(append([]any{}, args...), size, offset)
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, ref, name, COALESCE(description,''), COALESCE(thumbnail_url,''), COALESCE(thumbnail_file,''),
		        original_price, combo_price, savings, type, buy_quantity, get_quantity, get_discount,
		        status, start_date, end_date, is_deleted, created_at, updated_at
		 FROM combo_products `+where+` ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var combos []domain.ComboProduct
	comboIDs := make([]uint64, 0)
	idToIdx := make(map[uint64]int)
	for rows.Next() {
		var internalID uint64
		var c domain.ComboProduct
		var thumbURL, thumbFile string
		var buyQty, getQty sql.NullInt64
		var getDisc sql.NullFloat64
		var stDate, endDate, crAt, upAt sql.NullTime
		if err := rows.Scan(
			&internalID, &c.ID, &c.Name, &c.Description, &thumbURL, &thumbFile,
			&c.OriginalPrice, &c.ComboPrice, &c.Savings, &c.Type, &buyQty, &getQty, &getDisc,
			&c.Status, &stDate, &endDate, &c.IsDeleted, &crAt, &upAt,
		); err != nil {
			return nil, 0, err
		}
		if thumbURL != "" || thumbFile != "" {
			c.Thumbnail = &domain.ImageInfo{URL: thumbURL, File: thumbFile, Order: 0}
			c.PreviewThumbnail = thumbURL
		}
		c.BuyQuantity = nullIntPtr(buyQty)
		c.GetQuantity = nullIntPtr(getQty)
		c.GetDiscount = nullFloatPtr(getDisc)
		c.IsActive = strings.EqualFold(c.Status, "ACTIVE")
		c.StartDate = formatTime(stDate)
		c.EndDate = formatTime(endDate)
		c.CreatedAt = formatTime(crAt)
		c.UpdatedAt = formatTime(upAt)
		c.Items = []domain.ComboItem{}

		idToIdx[internalID] = len(combos)
		comboIDs = append(comboIDs, internalID)
		combos = append(combos, c)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(comboIDs) == 0 {
		return []domain.ComboProduct{}, total, nil
	}

	if err := r.hydrateComboItems(ctx, combos, comboIDs, idToIdx, false); err != nil {
		return nil, 0, err
	}
	return combos, total, nil
}

func (r *MarketingRepository) FindComboByRef(ctx context.Context, ref string) (*domain.ComboProduct, error) {
	var internalID uint64
	var c domain.ComboProduct
	var thumbURL, thumbFile string
	var buyQty, getQty sql.NullInt64
	var getDisc sql.NullFloat64
	var stDate, endDate, crAt, upAt sql.NullTime

	err := r.db.QueryRowContext(
		ctx,
		`SELECT id, ref, name, COALESCE(description,''), COALESCE(thumbnail_url,''), COALESCE(thumbnail_file,''),
		        original_price, combo_price, savings, type, buy_quantity, get_quantity, get_discount,
		        status, start_date, end_date, is_deleted, created_at, updated_at
		 FROM combo_products WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	).Scan(
		&internalID, &c.ID, &c.Name, &c.Description, &thumbURL, &thumbFile,
		&c.OriginalPrice, &c.ComboPrice, &c.Savings, &c.Type, &buyQty, &getQty, &getDisc,
		&c.Status, &stDate, &endDate, &c.IsDeleted, &crAt, &upAt,
	)
	if err != nil {
		return nil, err
	}
	if thumbURL != "" || thumbFile != "" {
		c.Thumbnail = &domain.ImageInfo{URL: thumbURL, File: thumbFile, Order: 0}
		c.PreviewThumbnail = thumbURL
	}
	c.BuyQuantity = nullIntPtr(buyQty)
	c.GetQuantity = nullIntPtr(getQty)
	c.GetDiscount = nullFloatPtr(getDisc)
	c.IsActive = strings.EqualFold(c.Status, "ACTIVE")
	c.StartDate = formatTime(stDate)
	c.EndDate = formatTime(endDate)
	c.CreatedAt = formatTime(crAt)
	c.UpdatedAt = formatTime(upAt)
	c.Items = []domain.ComboItem{}

	combos := []domain.ComboProduct{c}
	if err := r.hydrateComboItems(ctx, combos, []uint64{internalID}, map[uint64]int{internalID: 0}, true); err != nil {
		return nil, err
	}
	return &combos[0], nil
}

func (r *MarketingRepository) hydrateComboItems(ctx context.Context, combos []domain.ComboProduct, comboIDs []uint64, idToIdx map[uint64]int, populateProducts bool) error {
	args := make([]any, 0, len(comboIDs))
	for _, id := range comboIDs {
		args = append(args, id)
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ci.combo_id, p.ref, p.name, COALESCE(p.thumbnail_url,''), p.selling_price, p.market_price, p.discount,
		        COALESCE(ci.variant_mode,''), ci.variant_refs, ci.quantity, ci.required
		 FROM combo_items ci
		 INNER JOIN products p ON p.id = ci.product_id
		 WHERE ci.combo_id IN (`+placeholders(len(args))+`)
		 ORDER BY ci.id ASC`,
		args...,
	)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var comboID uint64
		var pRef, pName, pThumb, varMode string
		var sellP, mktP, disc float64
		var varRefsRaw []byte
		var qty int
		var required bool
		if err := rows.Scan(&comboID, &pRef, &pName, &pThumb, &sellP, &mktP, &disc, &varMode, &varRefsRaw, &qty, &required); err != nil {
			return err
		}
		var varRefs []string
		unmarshalJSONSlice(varRefsRaw, &varRefs)

		item := domain.ComboItem{
			ProductID:   pRef,
			VariantMode: varMode,
			VariantIDs:  varRefs,
			Quantity:    qty,
			Required:    required,
		}
		if len(varRefs) == 1 {
			item.VariantID = varRefs[0]
		}
		if populateProducts {
			item.Product = &domain.Product{
				ID:           pRef,
				ProductID:    pRef,
				Name:         pName,
				Thumbnail:    domain.ImageInfo{URL: pThumb},
				SellingPrice: sellP,
				MarketPrice:  mktP,
				Discount:     disc,
			}
		}
		idx := idToIdx[comboID]
		combos[idx].Items = append(combos[idx].Items, item)
		if combos[idx].PreviewThumbnail == "" && pThumb != "" {
			combos[idx].PreviewThumbnail = pThumb
		}
	}
	return rows.Err()
}

func (r *MarketingRepository) CreateCombo(ctx context.Context, c domain.ComboProduct) (*domain.ComboProduct, error) {
	now := time.Now().UTC()
	var thumbURL, thumbFile string
	if c.Thumbnail != nil {
		thumbURL = c.Thumbnail.URL
		thumbFile = c.Thumbnail.File
	}
	status := c.Status
	if status == "" {
		if c.IsActive {
			status = "ACTIVE"
		} else {
			status = "INACTIVE"
		}
	}
	cType := c.Type
	if cType == "" {
		cType = "BUNDLE"
	}

	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO combo_products (
			    ref, name, description, thumbnail_url, thumbnail_file,
			    original_price, combo_price, savings, type, buy_quantity, get_quantity, get_discount,
			    status, start_date, end_date, is_deleted, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), c.Name, emptyToNull(c.Description), emptyToNull(thumbURL), emptyToNull(thumbFile),
			c.OriginalPrice, c.ComboPrice, c.Savings, cType,
			intPtrToAny(c.BuyQuantity), intPtrToAny(c.GetQuantity), floatPtrToAny(c.GetDiscount),
			status, parseNullableTime(c.StartDate), parseNullableTime(c.EndDate), now, now,
		)
		if err != nil {
			return err
		}
		comboID, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "combo_products", comboID, auth.RefPrefixCombo)
		if err != nil {
			return err
		}
		return replaceComboItemsTx(ctx, tx, uint64(comboID), c.Items)
	})
	if err != nil {
		return nil, err
	}
	return r.FindComboByRef(ctx, createdRef)
}

func (r *MarketingRepository) UpdateCombo(ctx context.Context, ref string, c domain.ComboProduct) (*domain.ComboProduct, error) {
	var thumbURL, thumbFile string
	if c.Thumbnail != nil {
		thumbURL = c.Thumbnail.URL
		thumbFile = c.Thumbnail.File
	}
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var comboID uint64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM combo_products WHERE ref = ? AND is_deleted = 0 FOR UPDATE`, ref).Scan(&comboID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE combo_products SET
			    name = ?, description = ?, thumbnail_url = ?, thumbnail_file = ?,
			    original_price = ?, combo_price = ?, savings = ?, type = ?,
			    buy_quantity = ?, get_quantity = ?, get_discount = ?, status = ?,
			    start_date = ?, end_date = ?, updated_at = UTC_TIMESTAMP(3)
			 WHERE id = ?`,
			c.Name, emptyToNull(c.Description), emptyToNull(thumbURL), emptyToNull(thumbFile),
			c.OriginalPrice, c.ComboPrice, c.Savings, c.Type,
			intPtrToAny(c.BuyQuantity), intPtrToAny(c.GetQuantity), floatPtrToAny(c.GetDiscount), c.Status,
			parseNullableTime(c.StartDate), parseNullableTime(c.EndDate), comboID,
		); err != nil {
			return err
		}
		if c.Items != nil {
			return replaceComboItemsTx(ctx, tx, comboID, c.Items)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.FindComboByRef(ctx, ref)
}

func replaceComboItemsTx(ctx context.Context, tx *sql.Tx, comboID uint64, items []domain.ComboItem) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM combo_items WHERE combo_id = ?`, comboID); err != nil {
		return err
	}
	for _, it := range items {
		var productID uint64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM products WHERE ref = ? AND is_deleted = 0 LIMIT 1`, it.ProductID).Scan(&productID); err != nil {
			return err
		}
		varRefs := it.VariantIDs
		if len(varRefs) == 0 && it.VariantID != "" {
			varRefs = []string{it.VariantID}
		}
		varMode := it.VariantMode
		if varMode == "" {
			if len(varRefs) > 0 {
				varMode = "SPECIFIC_VARIANTS"
			} else {
				varMode = "ALL_VARIANTS"
			}
		}
		qty := it.Quantity
		if qty <= 0 {
			qty = 1
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO combo_items (combo_id, product_id, variant_mode, variant_refs, quantity, required)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			comboID, productID, varMode, marshalJSONOrNull(varRefs), qty, boolToTinyInt(it.Required),
		); err != nil {
			return err
		}
	}
	return nil
}

func (r *MarketingRepository) SoftDeleteCombo(ctx context.Context, ref string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE combo_products SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ? AND is_deleted = 0`, ref)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func applyMarketingStatusFilter(where *string, statusFilter string, args *[]any) {
	sf := strings.ToUpper(strings.TrimSpace(statusFilter))
	switch sf {
	case "", "ALL":
		return
	case "ACTIVE", "TRUE", "1":
		*where += " AND is_active = 1"
	case "INACTIVE", "FALSE", "0":
		*where += " AND is_active = 0"
	default:
		*where += " AND UPPER(status) = ?"
		*args = append(*args, sf)
	}
}

// ==================== Coupons ====================

func (r *MarketingRepository) ListCoupons(ctx context.Context, page, size int, statusFilter, search string, activePublicOnly bool) ([]domain.Coupon, int, error) {
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	where := "WHERE is_deleted = 0"
	var args []any
	if activePublicOnly {
		where += " AND is_active = 1 AND UPPER(status) = 'ACTIVE' AND (start_date IS NULL OR start_date <= UTC_TIMESTAMP(3)) AND (end_date IS NULL OR end_date >= UTC_TIMESTAMP(3))"
	} else {
		applyMarketingStatusFilter(&where, statusFilter, &args)
	}
	if search != "" {
		like := "%" + strings.ToLower(strings.TrimSpace(search)) + "%"
		where += " AND (LOWER(code) LIKE ? OR LOWER(name) LIKE ?)"
		args = append(args, like, like)
	}

	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM coupons `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * size
	queryArgs := append(append([]any{}, args...), size, offset)
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, code, name, COALESCE(description,''), discount_type, discount_value,
		        max_discount, min_order_amount, min_quantity,
		        applicable_products, applicable_product_variants, applicable_categories,
		        excluded_products, restricted_to_users, usage_limit, usage_count, per_user_limit,
		        first_order_only, start_date, end_date, status, is_active, is_deleted, created_at, updated_at
		 FROM coupons `+where+` ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]domain.Coupon, 0)
	for rows.Next() {
		c, err := scanCouponRow(rows)
		if err != nil {
			return nil, 0, err
		}
		list = append(list, c)
	}
	return list, total, rows.Err()
}

func (r *MarketingRepository) FindCouponByRef(ctx context.Context, ref string) (*domain.Coupon, error) {
	row := r.db.QueryRowContext(
		ctx,
		`SELECT ref, code, name, COALESCE(description,''), discount_type, discount_value,
		        max_discount, min_order_amount, min_quantity,
		        applicable_products, applicable_product_variants, applicable_categories,
		        excluded_products, restricted_to_users, usage_limit, usage_count, per_user_limit,
		        first_order_only, start_date, end_date, status, is_active, is_deleted, created_at, updated_at
		 FROM coupons WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	)
	c, err := scanCouponRow(row)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *MarketingRepository) FindCouponByCode(ctx context.Context, code string) (*domain.Coupon, error) {
	row := r.db.QueryRowContext(
		ctx,
		`SELECT ref, code, name, COALESCE(description,''), discount_type, discount_value,
		        max_discount, min_order_amount, min_quantity,
		        applicable_products, applicable_product_variants, applicable_categories,
		        excluded_products, restricted_to_users, usage_limit, usage_count, per_user_limit,
		        first_order_only, start_date, end_date, status, is_active, is_deleted, created_at, updated_at
		 FROM coupons WHERE UPPER(code) = UPPER(?) AND is_deleted = 0 LIMIT 1`,
		strings.TrimSpace(code),
	)
	c, err := scanCouponRow(row)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanCouponRow(s scanner) (domain.Coupon, error) {
	var c domain.Coupon
	var maxD, minOrd sql.NullFloat64
	var minQty, usageLim, perUser sql.NullInt64
	var appProd, appVar, appCat, exclProd, restrUsers []byte
	var stDate, endDate, crAt, upAt sql.NullTime

	err := s.Scan(
		&c.ID, &c.Code, &c.Name, &c.Description, &c.DiscountType, &c.DiscountValue,
		&maxD, &minOrd, &minQty,
		&appProd, &appVar, &appCat,
		&exclProd, &restrUsers, &usageLim, &c.UsageCount, &perUser,
		&c.FirstOrderOnly, &stDate, &endDate, &c.Status, &c.IsActive, &c.IsDeleted, &crAt, &upAt,
	)
	if err != nil {
		return c, err
	}
	c.MaxDiscount = nullFloatPtr(maxD)
	c.MinOrderAmount = nullFloatPtr(minOrd)
	c.MinQuantity = nullIntPtr(minQty)
	c.UsageLimit = nullIntPtr(usageLim)
	c.PerUserLimit = nullIntPtr(perUser)
	unmarshalJSONSlice(appProd, &c.ApplicableProducts)
	unmarshalJSONSlice(appVar, &c.ApplicableProductVariants)
	unmarshalJSONSlice(appCat, &c.ApplicableCategories)
	unmarshalJSONSlice(exclProd, &c.ExcludedProducts)
	unmarshalJSONSlice(restrUsers, &c.RestrictedToUsers)
	c.StartDate = formatTime(stDate)
	c.EndDate = formatTime(endDate)
	c.CreatedAt = formatTime(crAt)
	c.UpdatedAt = formatTime(upAt)
	return c, nil
}

func (r *MarketingRepository) CreateCoupon(ctx context.Context, c domain.Coupon) (*domain.Coupon, error) {
	now := time.Now().UTC()
	status := c.Status
	if status == "" {
		if c.IsActive {
			status = "ACTIVE"
		} else {
			status = "INACTIVE"
		}
	}
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO coupons (
			    ref, code, name, description, discount_type, discount_value,
			    max_discount, min_order_amount, min_quantity,
			    applicable_products, applicable_product_variants, applicable_categories,
			    excluded_products, restricted_to_users, usage_limit, usage_count, per_user_limit,
			    first_order_only, start_date, end_date, status, is_active, is_deleted, created_at, updated_at
			) VALUES (?, UPPER(?), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), strings.TrimSpace(c.Code), c.Name, emptyToNull(c.Description), c.DiscountType, c.DiscountValue,
			floatPtrToAny(c.MaxDiscount), floatPtrToAny(c.MinOrderAmount), intPtrToAny(c.MinQuantity),
			marshalJSONOrNull(c.ApplicableProducts), marshalJSONOrNull(c.ApplicableProductVariants), marshalJSONOrNull(c.ApplicableCategories),
			marshalJSONOrNull(c.ExcludedProducts), marshalJSONOrNull(c.RestrictedToUsers), intPtrToAny(c.UsageLimit), intPtrToAny(c.PerUserLimit),
			boolToTinyInt(c.FirstOrderOnly), parseNullableTime(c.StartDate), parseNullableTime(c.EndDate),
			status, boolToTinyInt(c.IsActive), now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "coupons", id, auth.RefPrefixCoupon)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindCouponByRef(ctx, createdRef)
}

func (r *MarketingRepository) UpdateCoupon(ctx context.Context, ref string, c domain.Coupon) (*domain.Coupon, error) {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE coupons SET
		    code = UPPER(?), name = ?, description = ?, discount_type = ?, discount_value = ?,
		    max_discount = ?, min_order_amount = ?, min_quantity = ?,
		    applicable_products = ?, applicable_product_variants = ?, applicable_categories = ?,
		    excluded_products = ?, restricted_to_users = ?, usage_limit = ?, per_user_limit = ?,
		    first_order_only = ?, start_date = ?, end_date = ?, status = ?, is_active = ?,
		    updated_at = UTC_TIMESTAMP(3)
		 WHERE ref = ? AND is_deleted = 0`,
		strings.TrimSpace(c.Code), c.Name, emptyToNull(c.Description), c.DiscountType, c.DiscountValue,
		floatPtrToAny(c.MaxDiscount), floatPtrToAny(c.MinOrderAmount), intPtrToAny(c.MinQuantity),
		marshalJSONOrNull(c.ApplicableProducts), marshalJSONOrNull(c.ApplicableProductVariants), marshalJSONOrNull(c.ApplicableCategories),
		marshalJSONOrNull(c.ExcludedProducts), marshalJSONOrNull(c.RestrictedToUsers), intPtrToAny(c.UsageLimit), intPtrToAny(c.PerUserLimit),
		boolToTinyInt(c.FirstOrderOnly), parseNullableTime(c.StartDate), parseNullableTime(c.EndDate),
		c.Status, boolToTinyInt(c.IsActive), ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindCouponByRef(ctx, ref)
}

func (r *MarketingRepository) SoftDeleteCoupon(ctx context.Context, ref string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE coupons SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ? AND is_deleted = 0`, ref)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (r *MarketingRepository) CountCouponUsageByIdentifier(ctx context.Context, couponRef, identifier string) (int, error) {
	return countCouponUsageForCustomerDB(ctx, r.db, r.encryptionKey, "", couponRef, identifier, identifier, identifier)
}

func (r *MarketingRepository) CountCouponUsageForCustomer(ctx context.Context, couponRef, userID, email, phone string) (int, error) {
	return countCouponUsageForCustomerDB(ctx, r.db, r.encryptionKey, "", couponRef, userID, email, phone)
}

func isTrackableUserRef(uid string) bool {
	u := strings.TrimSpace(uid)
	return u != "" && !strings.EqualFold(u, "guest")
}

func firstNonEmptyRepo(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func countCouponUsageForCustomerDB(ctx context.Context, q database.Querier, encryptionKey, excludeOrderRef, couponRef, userID, email, phone string) (int, error) {
	uid := strings.TrimSpace(userID)
	targetEmail := auth.CanonicalEmail(email)
	targetPhone := auth.NormalizePhoneLast9(phone)
	emailHash := auth.OrderBlindIndex("email", targetEmail, encryptionKey)
	phoneHash := auth.OrderBlindIndex("phone", targetPhone, encryptionKey)

	seenOrders := make(map[string]struct{})

	// 1. Check direct coupon_usage identifiers (user_ref / email / phone) excluding cancelled/refunded orders.
	var identCandidates []string
	if isTrackableUserRef(uid) {
		identCandidates = append(identCandidates, uid)
	}
	if rawEmail := strings.ToLower(strings.TrimSpace(email)); rawEmail != "" {
		identCandidates = append(identCandidates, rawEmail)
	}
	if targetEmail != "" && targetEmail != strings.ToLower(strings.TrimSpace(email)) {
		identCandidates = append(identCandidates, targetEmail)
	}
	if rawPhone := strings.TrimSpace(phone); rawPhone != "" && !strings.EqualFold(rawPhone, "guest") {
		identCandidates = append(identCandidates, rawPhone)
	}
	for _, ident := range identCandidates {
		rows, err := q.QueryContext(
			ctx,
			`SELECT COALESCE(NULLIF(cu.order_ref, ''), cu.ref)
			 FROM coupon_usage cu
			 INNER JOIN coupons c ON c.id = cu.coupon_id
			 LEFT JOIN orders o ON o.ref = cu.order_ref
			 WHERE c.ref = ? AND LOWER(cu.user_ref) = LOWER(?)
			   AND (o.id IS NULL OR LOWER(o.status) NOT IN ('cancelled','refunded'))`,
			couponRef, ident,
		)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
			var ordKey string
			if rows.Scan(&ordKey) == nil && ordKey != "" {
				seenOrders[strings.ToLower(ordKey)] = struct{}{}
			}
		}
		_ = rows.Close()
	}

	// 2. Check active orders that redeemed this coupon using blind-index digests when present,
	// falling back to AES decryption only on unbackfilled rows where hash columns are still NULL.
	if isTrackableUserRef(uid) || targetEmail != "" || targetPhone != "" {
		rows, err := q.QueryContext(
			ctx,
			`SELECT ref, COALESCE(user_ref,''),
			        COALESCE(customer_email,''), COALESCE(customer_phone,''), COALESCE(shipping_phone,''),
			        customer_email_hash, customer_phone_hash, shipping_phone_hash
			 FROM orders
			 WHERE applied_coupon_ref = ? AND LOWER(status) NOT IN ('cancelled','refunded')
			   AND (? = '' OR ref <> ?)`,
			couponRef, excludeOrderRef, excludeOrderRef,
		)
		if err != nil {
			return 0, err
		}
		defer rows.Close()
		for rows.Next() {
			var ordRef, ordUserRef, rawEmail, rawPhone, rawShipPhone string
			var rowEmailHash, rowPhoneHash, rowShipPhoneHash sql.NullString
			if rows.Scan(&ordRef, &ordUserRef, &rawEmail, &rawPhone, &rawShipPhone, &rowEmailHash, &rowPhoneHash, &rowShipPhoneHash) != nil {
				continue
			}
			matched := false
			if isTrackableUserRef(uid) && isTrackableUserRef(ordUserRef) && strings.EqualFold(strings.TrimSpace(ordUserRef), uid) {
				matched = true
			}
			if !matched && targetEmail != "" {
				if rowEmailHash.Valid && emailHash != "" {
					matched = rowEmailHash.String == emailHash
				} else if !rowEmailHash.Valid {
					matched = auth.CanonicalEmail(auth.DecryptOrderText(rawEmail, encryptionKey, ordRef)) == targetEmail
				}
			}
			if !matched && targetPhone != "" {
				if rowPhoneHash.Valid && phoneHash != "" && rowPhoneHash.String == phoneHash {
					matched = true
				} else if rowShipPhoneHash.Valid && phoneHash != "" && rowShipPhoneHash.String == phoneHash {
					matched = true
				} else if !rowPhoneHash.Valid || !rowShipPhoneHash.Valid {
					decPhone := auth.NormalizePhoneLast9(auth.DecryptOrderText(rawPhone, encryptionKey, ordRef))
					decShipPhone := auth.NormalizePhoneLast9(auth.DecryptOrderText(rawShipPhone, encryptionKey, ordRef))
					if decPhone == targetPhone || decShipPhone == targetPhone {
						matched = true
					}
				}
			}
			if matched && ordRef != "" {
				seenOrders[strings.ToLower(ordRef)] = struct{}{}
			}
		}
	}

	return len(seenOrders), nil
}

func (r *MarketingRepository) HasPriorOrder(ctx context.Context, userID, email, phone string) (bool, error) {
	return hasPriorOrderDB(ctx, r.db, r.encryptionKey, "", userID, email, phone)
}

func hasPriorOrderDB(ctx context.Context, q database.Querier, encryptionKey, excludeOrderRef, userID, email, phone string) (bool, error) {
	uid := strings.TrimSpace(userID)
	if isTrackableUserRef(uid) {
		var exists int
		err := q.QueryRowContext(
			ctx,
			`SELECT 1 FROM orders WHERE user_ref = ? AND LOWER(status) NOT IN ('cancelled','refunded') AND (? = '' OR ref <> ?) LIMIT 1`,
			uid, excludeOrderRef, excludeOrderRef,
		).Scan(&exists)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}

	targetEmail := auth.CanonicalEmail(email)
	targetPhone := auth.NormalizePhoneLast9(phone)
	if targetEmail == "" && targetPhone == "" {
		return false, nil
	}

	// 1. O(1) indexed HMAC-SHA256 blind-index lookups.
	if emailHash := auth.OrderBlindIndex("email", targetEmail, encryptionKey); emailHash != "" {
		var exists int
		err := q.QueryRowContext(
			ctx,
			`SELECT 1 FROM orders WHERE customer_email_hash = ? AND LOWER(status) NOT IN ('cancelled','refunded') AND (? = '' OR ref <> ?) LIMIT 1`,
			emailHash, excludeOrderRef, excludeOrderRef,
		).Scan(&exists)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	if phoneHash := auth.OrderBlindIndex("phone", targetPhone, encryptionKey); phoneHash != "" {
		for _, qry := range []string{
			`SELECT 1 FROM orders WHERE customer_phone_hash = ? AND LOWER(status) NOT IN ('cancelled','refunded') AND (? = '' OR ref <> ?) LIMIT 1`,
			`SELECT 1 FROM orders WHERE shipping_phone_hash = ? AND LOWER(status) NOT IN ('cancelled','refunded') AND (? = '' OR ref <> ?) LIMIT 1`,
		} {
			var exists int
			err := q.QueryRowContext(ctx, qry, phoneHash, excludeOrderRef, excludeOrderRef).Scan(&exists)
			if err == nil {
				return true, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return false, err
			}
		}
	}

	// 2. Bounded fallback strictly for legacy/unbackfilled rows where hash columns remain NULL
	// (each UNION ALL branch hits a single-column index on NULL -> 0 rows after backfill).
	rows, err := q.QueryContext(
		ctx,
		`SELECT DISTINCT id, ref, COALESCE(customer_email,''), COALESCE(customer_phone,''), COALESCE(shipping_phone,'')
		 FROM (
		     SELECT id, ref, customer_email, customer_phone, shipping_phone
		     FROM orders WHERE customer_email_hash IS NULL AND LOWER(status) NOT IN ('cancelled','refunded')
		     UNION ALL
		     SELECT id, ref, customer_email, customer_phone, shipping_phone
		     FROM orders WHERE customer_phone_hash IS NULL AND LOWER(status) NOT IN ('cancelled','refunded')
		     UNION ALL
		     SELECT id, ref, customer_email, customer_phone, shipping_phone
		     FROM orders WHERE shipping_phone_hash IS NULL AND LOWER(status) NOT IN ('cancelled','refunded')
		 ) unhashed
		 WHERE (? = '' OR ref <> ?)`,
		excludeOrderRef, excludeOrderRef,
	)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var oid uint64
		var ordRef, rawEmail, rawPhone, rawShipPhone string
		if rows.Scan(&oid, &ordRef, &rawEmail, &rawPhone, &rawShipPhone) != nil {
			continue
		}
		if targetEmail != "" && auth.CanonicalEmail(auth.DecryptOrderText(rawEmail, encryptionKey, ordRef)) == targetEmail {
			return true, nil
		}
		if targetPhone != "" {
			decPhone := auth.NormalizePhoneLast9(auth.DecryptOrderText(rawPhone, encryptionKey, ordRef))
			decShipPhone := auth.NormalizePhoneLast9(auth.DecryptOrderText(rawShipPhone, encryptionKey, ordRef))
			if decPhone == targetPhone || decShipPhone == targetPhone {
				return true, nil
			}
		}
	}
	return false, rows.Err()
}

// ==================== Promotions ====================

func (r *MarketingRepository) ListPromotions(ctx context.Context, page, size int, statusFilter, search, promoType string, activeOnly bool) ([]domain.Promotion, int, error) {
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	where := "WHERE is_deleted = 0"
	var args []any
	if activeOnly {
		where += " AND is_active = 1 AND UPPER(status) = 'ACTIVE' AND (start_date IS NULL OR start_date <= UTC_TIMESTAMP(3)) AND (end_date IS NULL OR end_date >= UTC_TIMESTAMP(3))"
	} else {
		applyMarketingStatusFilter(&where, statusFilter, &args)
	}
	if pt := strings.TrimSpace(promoType); pt != "" && !strings.EqualFold(pt, "ALL") {
		where += " AND UPPER(type) = ?"
		args = append(args, strings.ToUpper(pt))
	}
	if search != "" {
		like := "%" + strings.ToLower(strings.TrimSpace(search)) + "%"
		where += " AND (LOWER(name) LIKE ? OR LOWER(COALESCE(description,'')) LIKE ?)"
		args = append(args, like, like)
	}

	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM promotions `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * size
	queryArgs := append(append([]any{}, args...), size, offset)
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, name, COALESCE(description,''), type, status, start_date, end_date,
		        COALESCE(banner_url,''), COALESCE(banner_title,''), COALESCE(banner_description,''),
		        conditions, actions, usage_limit, usage_count, per_user_limit,
		        applicable_products, applicable_product_variants, applicable_categories,
		        applicable_brands, excluded_products, stackable, priority, is_active, is_deleted,
		        created_at, updated_at
		 FROM promotions `+where+` ORDER BY priority DESC, created_at DESC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]domain.Promotion, 0)
	for rows.Next() {
		p, err := scanPromotionRow(rows)
		if err != nil {
			return nil, 0, err
		}
		list = append(list, p)
	}
	return list, total, rows.Err()
}

func (r *MarketingRepository) FindPromotionByRef(ctx context.Context, ref string) (*domain.Promotion, error) {
	row := r.db.QueryRowContext(
		ctx,
		`SELECT ref, name, COALESCE(description,''), type, status, start_date, end_date,
		        COALESCE(banner_url,''), COALESCE(banner_title,''), COALESCE(banner_description,''),
		        conditions, actions, usage_limit, usage_count, per_user_limit,
		        applicable_products, applicable_product_variants, applicable_categories,
		        applicable_brands, excluded_products, stackable, priority, is_active, is_deleted,
		        created_at, updated_at
		 FROM promotions WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	)
	p, err := scanPromotionRow(row)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func scanPromotionRow(s scanner) (domain.Promotion, error) {
	var p domain.Promotion
	var stDate, endDate, crAt, upAt sql.NullTime
	var condRaw, actRaw, appProd, appVar, appCat, appBrands, exclProd []byte
	var usageLim, perUser sql.NullInt64

	err := s.Scan(
		&p.ID, &p.Name, &p.Description, &p.Type, &p.Status, &stDate, &endDate,
		&p.BannerURL, &p.BannerTitle, &p.BannerDescription,
		&condRaw, &actRaw, &usageLim, &p.UsageCount, &perUser,
		&appProd, &appVar, &appCat, &appBrands, &exclProd,
		&p.Stackable, &p.Priority, &p.IsActive, &p.IsDeleted, &crAt, &upAt,
	)
	if err != nil {
		return p, err
	}
	p.UsageLimit = nullIntPtr(usageLim)
	p.PerUserLimit = nullIntPtr(perUser)
	p.Conditions = []map[string]any{}
	p.Actions = []map[string]any{}
	unmarshalJSONSlice(condRaw, &p.Conditions)
	unmarshalJSONSlice(actRaw, &p.Actions)
	unmarshalJSONSlice(appProd, &p.ApplicableProducts)
	unmarshalJSONSlice(appVar, &p.ApplicableProductVariants)
	unmarshalJSONSlice(appCat, &p.ApplicableCategories)
	unmarshalJSONSlice(appBrands, &p.ApplicableBrands)
	unmarshalJSONSlice(exclProd, &p.ExcludedProducts)
	p.Link = p.BannerDescription
	p.StartDate = formatTime(stDate)
	p.EndDate = formatTime(endDate)
	p.CreatedAt = formatTime(crAt)
	p.UpdatedAt = formatTime(upAt)
	return p, nil
}

func (r *MarketingRepository) CreatePromotion(ctx context.Context, p domain.Promotion) (*domain.Promotion, error) {
	now := time.Now().UTC()
	status := p.Status
	if status == "" {
		if p.IsActive {
			status = "ACTIVE"
		} else {
			status = "INACTIVE"
		}
	}
	bannerDesc := p.BannerDescription
	if bannerDesc == "" && p.Link != "" {
		bannerDesc = p.Link
	}
	condJSON, _ := json.Marshal(p.Conditions)
	actJSON, _ := json.Marshal(p.Actions)
	if len(p.Conditions) == 0 {
		condJSON = []byte("[]")
	}
	if len(p.Actions) == 0 {
		actJSON = []byte("[]")
	}

	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO promotions (
			    ref, name, description, type, status, start_date, end_date,
			    banner_url, banner_title, banner_description, conditions, actions,
			    usage_limit, usage_count, per_user_limit,
			    applicable_products, applicable_product_variants, applicable_categories,
			    applicable_brands, excluded_products, stackable, priority, is_active, is_deleted,
			    created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), p.Name, emptyToNull(p.Description), p.Type, status, parseNullableTime(p.StartDate), parseNullableTime(p.EndDate),
			emptyToNull(p.BannerURL), emptyToNull(p.BannerTitle), emptyToNull(bannerDesc), string(condJSON), string(actJSON),
			intPtrToAny(p.UsageLimit), intPtrToAny(p.PerUserLimit),
			marshalJSONOrNull(p.ApplicableProducts), marshalJSONOrNull(p.ApplicableProductVariants), marshalJSONOrNull(p.ApplicableCategories),
			marshalJSONOrNull(p.ApplicableBrands), marshalJSONOrNull(p.ExcludedProducts),
			boolToTinyInt(p.Stackable), p.Priority, boolToTinyInt(p.IsActive), now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "promotions", id, auth.RefPrefixPromotion)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindPromotionByRef(ctx, createdRef)
}

func (r *MarketingRepository) UpdatePromotion(ctx context.Context, ref string, p domain.Promotion) (*domain.Promotion, error) {
	bannerDesc := p.BannerDescription
	if bannerDesc == "" && p.Link != "" {
		bannerDesc = p.Link
	}
	condJSON, _ := json.Marshal(p.Conditions)
	actJSON, _ := json.Marshal(p.Actions)
	if p.Conditions == nil {
		condJSON = []byte("[]")
	}
	if p.Actions == nil {
		actJSON = []byte("[]")
	}
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE promotions SET
		    name = ?, description = ?, type = ?, status = ?, start_date = ?, end_date = ?,
		    banner_url = ?, banner_title = ?, banner_description = ?, conditions = ?, actions = ?,
		    usage_limit = ?, per_user_limit = ?, applicable_products = ?, applicable_product_variants = ?,
		    applicable_categories = ?, applicable_brands = ?, excluded_products = ?,
		    stackable = ?, priority = ?, is_active = ?, updated_at = UTC_TIMESTAMP(3)
		 WHERE ref = ? AND is_deleted = 0`,
		p.Name, emptyToNull(p.Description), p.Type, p.Status, parseNullableTime(p.StartDate), parseNullableTime(p.EndDate),
		emptyToNull(p.BannerURL), emptyToNull(p.BannerTitle), emptyToNull(bannerDesc), string(condJSON), string(actJSON),
		intPtrToAny(p.UsageLimit), intPtrToAny(p.PerUserLimit),
		marshalJSONOrNull(p.ApplicableProducts), marshalJSONOrNull(p.ApplicableProductVariants),
		marshalJSONOrNull(p.ApplicableCategories), marshalJSONOrNull(p.ApplicableBrands), marshalJSONOrNull(p.ExcludedProducts),
		boolToTinyInt(p.Stackable), p.Priority, boolToTinyInt(p.IsActive), ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindPromotionByRef(ctx, ref)
}

func (r *MarketingRepository) SoftDeletePromotion(ctx context.Context, ref string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE promotions SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ? AND is_deleted = 0`, ref)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
