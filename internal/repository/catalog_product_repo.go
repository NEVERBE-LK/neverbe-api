package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
	"strings"
	"time"
)

// ==================== Products & Variants ====================

func (r *CatalogRepository) QueryProducts(ctx context.Context, f domain.ProductFilter) ([]domain.Product, error) {
	clauses := []string{"is_deleted = 0"}
	args := make([]any, 0)

	if f.Brand != "" {
		clauses = append(clauses, "LOWER(COALESCE(brand, '')) = LOWER(?)")
		args = append(args, f.Brand)
	}
	if f.Category != "" {
		clauses = append(clauses, "LOWER(COALESCE(category, '')) = LOWER(?)")
		args = append(args, f.Category)
	}
	if f.Status != nil {
		clauses = append(clauses, "status = ?")
		args = append(args, boolToTinyInt(*f.Status))
	}
	if f.Listing != nil {
		clauses = append(clauses, "listing = ?")
		args = append(args, boolToTinyInt(*f.Listing))
	}
	if f.InStock != nil {
		clauses = append(clauses, "in_stock = ?")
		args = append(args, boolToTinyInt(*f.InStock))
	}
	if f.OnlyNew {
		ninetyDaysAgo := time.Now().UTC().AddDate(0, 0, -90)
		clauses = append(clauses, "created_at >= ?")
		args = append(args, ninetyDaysAgo)
	}

	where := " WHERE " + strings.Join(clauses, " AND ")
	orderBy := "created_at DESC"
	if f.OnlyNew {
		orderBy = "created_at DESC, updated_at DESC"
	}

	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, ref, name, name_lower, COALESCE(category, ''), COALESCE(brand, ''), COALESCE(description, ''),
		        COALESCE(thumbnail_url, ''), COALESCE(thumbnail_file, ''), COALESCE(thumbnail_order, 0),
		        weight, buying_price, selling_price, market_price, discount,
		        listing, status, is_deleted, tags, gender, occasion, style, season,
		        COALESCE(fit, ''), COALESCE(material, ''), available_sizes, total_stock, in_stock,
		        created_at, updated_at
		 FROM products`+where+` ORDER BY `+orderBy,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	products, err := r.scanProducts(rows)
	if err != nil {
		return nil, err
	}
	if err := r.hydrateVariants(ctx, products, f.ActiveVarSec); err != nil {
		return nil, err
	}
	return products, nil
}

func (r *CatalogRepository) FindProductByRef(ctx context.Context, ref string, onlyListed bool, activeVarOnly bool) (*domain.Product, error) {
	where := "WHERE ref = ? AND is_deleted = 0"
	if onlyListed {
		where += " AND status = 1 AND listing = 1"
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, ref, name, name_lower, COALESCE(category, ''), COALESCE(brand, ''), COALESCE(description, ''),
		        COALESCE(thumbnail_url, ''), COALESCE(thumbnail_file, ''), COALESCE(thumbnail_order, 0),
		        weight, buying_price, selling_price, market_price, discount,
		        listing, status, is_deleted, tags, gender, occasion, style, season,
		        COALESCE(fit, ''), COALESCE(material, ''), available_sizes, total_stock, in_stock,
		        created_at, updated_at
		 FROM products `+where+` LIMIT 1`,
		ref,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list, err := r.scanProducts(rows)
	if err != nil || len(list) == 0 {
		return nil, sql.ErrNoRows
	}
	if err := r.hydrateVariants(ctx, list, activeVarOnly); err != nil {
		return nil, err
	}
	return &list[0], nil
}

func (r *CatalogRepository) FindProductsByRefs(ctx context.Context, refs []string, activeVarOnly bool) ([]domain.Product, error) {
	if len(refs) == 0 {
		return []domain.Product{}, nil
	}
	args := make([]any, 0, len(refs))
	for _, id := range refs {
		args = append(args, id)
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, ref, name, name_lower, COALESCE(category, ''), COALESCE(brand, ''), COALESCE(description, ''),
		        COALESCE(thumbnail_url, ''), COALESCE(thumbnail_file, ''), COALESCE(thumbnail_order, 0),
		        weight, buying_price, selling_price, market_price, discount,
		        listing, status, is_deleted, tags, gender, occasion, style, season,
		        COALESCE(fit, ''), COALESCE(material, ''), available_sizes, total_stock, in_stock,
		        created_at, updated_at
		 FROM products
		 WHERE ref IN (`+placeholders(len(refs))+`) AND is_deleted = 0`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	products, err := r.scanProducts(rows)
	if err != nil {
		return nil, err
	}
	if err := r.hydrateVariants(ctx, products, activeVarOnly); err != nil {
		return nil, err
	}
	return products, nil
}

func (r *CatalogRepository) CreateProduct(ctx context.Context, p domain.Product) (*domain.Product, error) {
	now := time.Now().UTC()
	buying := 0.0
	if p.BuyingPrice != nil {
		buying = *p.BuyingPrice
	}

	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO products (
			    ref, name, name_lower, category, brand, description,
			    thumbnail_url, thumbnail_file, thumbnail_order,
			    weight, buying_price, selling_price, market_price, discount,
			    listing, status, is_deleted, tags, gender, occasion, style, season,
			    fit, material, available_sizes, total_stock, in_stock,
			    created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			auth.NewTempRef(), p.Name, strings.ToLower(p.Name), emptyToNull(p.Category), emptyToNull(p.Brand), emptyToNull(p.Description),
			emptyToNull(p.Thumbnail.URL), emptyToNull(p.Thumbnail.File), p.Thumbnail.Order,
			p.Weight, buying, p.SellingPrice, p.MarketPrice, p.Discount,
			boolToTinyInt(p.Listing), boolToTinyInt(p.Status),
			marshalJSONRequired(p.Tags, "[]"),
			marshalJSONOrNull(p.Gender),
			marshalJSONOrNull(p.Occasion),
			marshalJSONOrNull(p.Style),
			marshalJSONOrNull(p.Season),
			emptyToNull(p.Fit), emptyToNull(p.Material),
			marshalJSONRequired(p.AvailableSizes, "[]"),
			p.TotalStock, boolToTinyInt(p.InStock),
			now, now,
		)
		if err != nil {
			return err
		}
		prodID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		createdRef, err = database.AssignRefTx(ctx, tx, "products", prodID, auth.RefPrefixProduct)
		if err != nil {
			return err
		}
		return syncVariantsTx(ctx, tx, uint64(prodID), p.Variants)
	})
	if err != nil {
		return nil, err
	}
	return r.FindProductByRef(ctx, createdRef, false, false)
}

func (r *CatalogRepository) UpdateProduct(ctx context.Context, ref string, p domain.Product) (*domain.Product, error) {
	buying := 0.0
	if p.BuyingPrice != nil {
		buying = *p.BuyingPrice
	}

	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM products WHERE ref = ? AND is_deleted = 0 LIMIT 1`, ref).Scan(&internalID); err != nil {
			return err
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE products SET
			    name = ?, name_lower = ?, category = ?, brand = ?, description = ?,
			    thumbnail_url = ?, thumbnail_file = ?, thumbnail_order = ?,
			    weight = ?, buying_price = ?, selling_price = ?, market_price = ?, discount = ?,
			    listing = ?, status = ?, tags = ?, gender = ?, occasion = ?, style = ?, season = ?,
			    fit = ?, material = ?, available_sizes = ?,
			    updated_at = UTC_TIMESTAMP(3)
			 WHERE id = ?`,
			p.Name, strings.ToLower(p.Name), emptyToNull(p.Category), emptyToNull(p.Brand), emptyToNull(p.Description),
			emptyToNull(p.Thumbnail.URL), emptyToNull(p.Thumbnail.File), p.Thumbnail.Order,
			p.Weight, buying, p.SellingPrice, p.MarketPrice, p.Discount,
			boolToTinyInt(p.Listing), boolToTinyInt(p.Status),
			marshalJSONRequired(p.Tags, "[]"),
			marshalJSONOrNull(p.Gender),
			marshalJSONOrNull(p.Occasion),
			marshalJSONOrNull(p.Style),
			marshalJSONOrNull(p.Season),
			emptyToNull(p.Fit), emptyToNull(p.Material),
			marshalJSONRequired(p.AvailableSizes, "[]"),
			internalID,
		); err != nil {
			return err
		}

		if p.Variants != nil {
			if err := syncVariantsTx(ctx, tx, internalID, p.Variants); err != nil {
				return err
			}
			var hasInv int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM stock_inventory WHERE product_id = ?`, internalID).Scan(&hasInv); err == nil && hasInv > 0 {
				return RecalculateProductStockTx(ctx, tx, internalID)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.FindProductByRef(ctx, ref, false, false)
}

func (r *CatalogRepository) SoftDeleteProduct(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE products SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, ref)
	return err
}

func (r *CatalogRepository) SoftDeleteVariant(ctx context.Context, productRef, variantRef string) (bool, error) {
	var deleted bool
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var prodID uint64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM products WHERE ref = ? AND is_deleted = 0 LIMIT 1`, productRef).Scan(&prodID); err != nil {
			if err == sql.ErrNoRows {
				return nil
			}
			return err
		}
		res, err := tx.ExecContext(
			ctx,
			`UPDATE product_variants
			 SET is_deleted = 1
			 WHERE product_id = ? AND ref = ? AND is_deleted = 0`,
			prodID, variantRef,
		)
		if err != nil {
			return err
		}
		affected, _ := res.RowsAffected()
		if affected > 0 {
			deleted = true
			return RecalculateProductStockTx(ctx, tx, prodID)
		}
		return nil
	})
	return deleted, err
}

func (r *CatalogRepository) FindApprovedPOProductRefs(ctx context.Context) (map[string]bool, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT DISTINCT poi.product_ref
		 FROM purchase_order_items poi
		 INNER JOIN purchase_orders po ON po.id = poi.purchase_order_id
		 WHERE po.status IN ('APPROVED', 'ORDERED', 'PENDING')`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	set := make(map[string]bool)
	for rows.Next() {
		var ref string
		if rows.Scan(&ref) == nil && ref != "" {
			set[ref] = true
		}
	}
	return set, nil
}

func (r *CatalogRepository) FindActivePromoProductRefs(ctx context.Context) (map[string]bool, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT applicable_products, applicable_product_variants, conditions
		 FROM promotions
		 WHERE is_active = 1 AND is_deleted = 0 AND status = 'ACTIVE'`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	set := make(map[string]bool)
	for rows.Next() {
		var appProdRaw, appVarRaw, condRaw []byte
		if rows.Scan(&appProdRaw, &appVarRaw, &condRaw) != nil {
			continue
		}
		var prodRefs []string
		unmarshalJSONSlice(appProdRaw, &prodRefs)
		for _, id := range prodRefs {
			if id != "" {
				set[id] = true
			}
		}
		var varTargets []struct {
			ProductID string `json:"productId"`
		}
		unmarshalJSONSlice(appVarRaw, &varTargets)
		for _, vt := range varTargets {
			if vt.ProductID != "" {
				set[vt.ProductID] = true
			}
		}
		var conds []struct {
			Type       string   `json:"type"`
			Value      string   `json:"value"`
			ProductIDs []string `json:"productIds"`
		}
		unmarshalJSONSlice(condRaw, &conds)
		for _, c := range conds {
			if c.Type == "SPECIFIC_PRODUCT" {
				if c.Value != "" {
					set[c.Value] = true
				}
				for _, id := range c.ProductIDs {
					if id != "" {
						set[id] = true
					}
				}
			}
		}
	}
	return set, nil
}

func (r *CatalogRepository) FindTopSoldProductRefs(ctx context.Context, start, end time.Time, limit int) ([]struct {
	Ref       string
	SoldCount int
}, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT oi.item_ref, SUM(oi.quantity) AS sold
		 FROM order_items oi
		 INNER JOIN orders o ON o.id = oi.order_id
		 WHERE LOWER(o.payment_status) = 'paid'
		   AND o.created_at BETWEEN ? AND ?
		   AND oi.item_ref <> ''
		 GROUP BY oi.item_ref
		 ORDER BY sold DESC
		 LIMIT ?`,
		start.UTC(), end.UTC(), limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []struct {
		Ref       string
		SoldCount int
	}
	for rows.Next() {
		var row struct {
			Ref       string
			SoldCount int
		}
		if rows.Scan(&row.Ref, &row.SoldCount) == nil {
			out = append(out, row)
		}
	}
	return out, rows.Err()
}

func (r *CatalogRepository) GetOnlineStockRef(ctx context.Context) string {
	var raw []byte
	err := r.db.QueryRowContext(ctx, `SELECT payload FROM app_settings WHERE ref = 'erp_settings' LIMIT 1`).Scan(&raw)
	if err == nil && len(raw) > 0 {
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			for _, key := range []string{"onlineStockId", "stockId", "defaultStockId"} {
				if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
					var activeRef string
					if r.db.QueryRowContext(ctx, `SELECT ref FROM stocks WHERE ref = ? AND status = 1 AND is_deleted = 0 LIMIT 1`, strings.TrimSpace(v)).Scan(&activeRef) == nil && activeRef != "" {
						return activeRef
					}
				}
			}
		}
	}
	var fallbackRef string
	if r.db.QueryRowContext(ctx, `SELECT ref FROM stocks WHERE status = 1 AND is_deleted = 0 ORDER BY id ASC LIMIT 1`).Scan(&fallbackRef) == nil && fallbackRef != "" {
		return fallbackRef
	}
	return "MAIN"
}

// FindPositiveOnlineStockByProductRefs returns total positive sellable stock per product ref
// for products that have stock_inventory records at the configured active stock location.
func (r *CatalogRepository) FindPositiveOnlineStockByProductRefs(ctx context.Context, productRefs []string, onlineStockRef string) (map[string]int, error) {
	if len(productRefs) == 0 {
		return map[string]int{}, nil
	}
	args := make([]any, 0, len(productRefs)+1)
	args = append(args, onlineStockRef)
	for _, ref := range productRefs {
		args = append(args, ref)
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT p.ref, COALESCE(SUM(CASE WHEN si.quantity > 0 THEN si.quantity ELSE 0 END), 0) AS qty
		 FROM stock_inventory si
		 INNER JOIN products p ON p.id = si.product_id
		 INNER JOIN stocks s ON s.id = si.stock_id
		 LEFT JOIN product_variants pv ON pv.product_id = si.product_id AND pv.ref = si.variant_ref
		 WHERE s.is_deleted = 0 AND s.status = 1
		   AND s.ref = ?
		   AND p.ref IN (`+placeholders(len(productRefs))+`)
		   AND (pv.id IS NULL OR (pv.is_deleted = 0 AND pv.status = 1))
		 GROUP BY p.ref`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]int, len(productRefs))
	for rows.Next() {
		var ref string
		var qty int
		if rows.Scan(&ref, &qty) == nil && ref != "" {
			out[ref] = qty
		}
	}
	return out, rows.Err()
}

func (r *CatalogRepository) GetStockQuantity(ctx context.Context, productRef, variantRef, size, stockRef string) (int, error) {
	var qty int
	err := r.db.QueryRowContext(
		ctx,
		`SELECT COALESCE(SUM(si.quantity), 0)
		 FROM stock_inventory si
		 INNER JOIN products p ON p.id = si.product_id
		 INNER JOIN stocks s ON s.id = si.stock_id
		 WHERE p.ref = ? AND si.variant_ref = ? AND si.size = ? AND s.ref = ?`,
		productRef, variantRef, size, stockRef,
	).Scan(&qty)
	if err != nil {
		return 0, err
	}
	return qty, nil
}

// ==================== Internal SQL Helpers ====================

func syncVariantsTx(ctx context.Context, tx *sql.Tx, productID uint64, variants []domain.ProductVariant) error {
	existingIDs := make(map[string]uint64)
	rows, err := tx.QueryContext(ctx, `SELECT id, ref FROM product_variants WHERE product_id = ?`, productID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id uint64
		var ref string
		if rows.Scan(&id, &ref) == nil {
			existingIDs[ref] = id
		}
	}
	rows.Close()

	if _, err := tx.ExecContext(ctx, `UPDATE product_variants SET is_deleted = 1 WHERE product_id = ?`, productID); err != nil {
		return err
	}

	for _, v := range variants {
		if v.IsDeleted {
			continue
		}
		vRef := v.VariantID
		if vRef == "" {
			vRef = v.ID
		}
		if vRef == "" {
			continue
		}

		var variantID uint64
		if existingID, ok := existingIDs[vRef]; ok {
			if _, err := tx.ExecContext(
				ctx,
				`UPDATE product_variants SET variant_name = ?, sizes = ?, status = ?, is_deleted = 0 WHERE id = ?`,
				v.VariantName, marshalJSONRequired(v.Sizes, "[]"), boolToTinyInt(v.Status), existingID,
			); err != nil {
				return err
			}
			variantID = existingID
		} else {
			res, err := tx.ExecContext(
				ctx,
				`INSERT INTO product_variants (ref, product_id, variant_name, sizes, status, is_deleted)
				 VALUES (?, ?, ?, ?, ?, 0)`,
				auth.NewTempRef(), productID, v.VariantName, marshalJSONRequired(v.Sizes, "[]"), boolToTinyInt(v.Status),
			)
			if err != nil {
				return err
			}
			lastID, err := res.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := database.AssignRefTx(ctx, tx, "product_variants", lastID, auth.RefPrefixVariant); err != nil {
				return err
			}
			variantID = uint64(lastID)
		}

		if _, err := tx.ExecContext(ctx, `DELETE FROM product_variant_images WHERE product_variant_id = ?`, variantID); err != nil {
			return err
		}
		for idx, img := range v.Images {
			order := img.Order
			if order == 0 && idx > 0 {
				order = idx
			}
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO product_variant_images (product_variant_id, sort_order, url, file_key)
				 VALUES (?, ?, ?, ?)`,
				variantID, order, img.URL, emptyToNull(img.File),
			); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *CatalogRepository) scanProducts(rows *sql.Rows) ([]domain.Product, error) {
	products := make([]domain.Product, 0)
	for rows.Next() {
		var p domain.Product
		var buying float64
		var tagsRaw, genderRaw, occasionRaw, styleRaw, seasonRaw, sizesRaw []byte
		var createdAt, updatedAt sql.NullTime

		if err := rows.Scan(
			&p.InternalID, &p.ID, &p.Name, &p.NameLower, &p.Category, &p.Brand, &p.Description,
			&p.Thumbnail.URL, &p.Thumbnail.File, &p.Thumbnail.Order,
			&p.Weight, &buying, &p.SellingPrice, &p.MarketPrice, &p.Discount,
			&p.Listing, &p.Status, &p.IsDeleted,
			&tagsRaw, &genderRaw, &occasionRaw, &styleRaw, &seasonRaw,
			&p.Fit, &p.Material, &sizesRaw, &p.TotalStock, &p.InStock,
			&createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		p.ProductID = p.ID
		p.BuyingPrice = &buying
		p.Tags = []string{}
		p.AvailableSizes = []string{}
		p.Variants = []domain.ProductVariant{}
		unmarshalJSONSlice(tagsRaw, &p.Tags)
		unmarshalJSONSlice(genderRaw, &p.Gender)
		unmarshalJSONSlice(occasionRaw, &p.Occasion)
		unmarshalJSONSlice(styleRaw, &p.Style)
		unmarshalJSONSlice(seasonRaw, &p.Season)
		unmarshalJSONSlice(sizesRaw, &p.AvailableSizes)
		p.CreatedAt = formatTime(createdAt)
		p.UpdatedAt = formatTime(updatedAt)
		products = append(products, p)
	}
	return products, rows.Err()
}

func (r *CatalogRepository) hydrateVariants(ctx context.Context, products []domain.Product, activeOnly bool) error {
	if len(products) == 0 {
		return nil
	}

	prodIdxByInternalID := make(map[uint64]int, len(products))
	prodArgs := make([]any, 0, len(products))
	for i, p := range products {
		prodIdxByInternalID[p.InternalID] = i
		prodArgs = append(prodArgs, p.InternalID)
	}

	query := `SELECT id, product_id, ref, variant_name, sizes, status, is_deleted
	          FROM product_variants
	          WHERE product_id IN (` + placeholders(len(products)) + `) AND is_deleted = 0`
	if activeOnly {
		query += ` AND status = 1`
	}
	query += ` ORDER BY id ASC`

	rows, err := r.db.QueryContext(ctx, query, prodArgs...)
	if err != nil {
		return err
	}
	defer rows.Close()

	varIDToLoc := make(map[uint64][2]int)
	varIDs := make([]any, 0)

	for rows.Next() {
		var varID, prodInternalID uint64
		var v domain.ProductVariant
		var sizesRaw []byte
		if err := rows.Scan(&varID, &prodInternalID, &v.VariantID, &v.VariantName, &sizesRaw, &v.Status, &v.IsDeleted); err != nil {
			return err
		}
		v.ID = v.VariantID
		v.Sizes = []string{}
		v.Images = []domain.ImageInfo{}
		unmarshalJSONSlice(sizesRaw, &v.Sizes)

		pIdx := prodIdxByInternalID[prodInternalID]
		vIdx := len(products[pIdx].Variants)
		products[pIdx].Variants = append(products[pIdx].Variants, v)
		varIDToLoc[varID] = [2]int{pIdx, vIdx}
		varIDs = append(varIDs, varID)
	}
	if err := rows.Err(); err != nil || len(varIDs) == 0 {
		return err
	}

	imgRows, err := r.db.QueryContext(
		ctx,
		`SELECT product_variant_id, sort_order, url, COALESCE(file_key, '')
		 FROM product_variant_images
		 WHERE product_variant_id IN (`+placeholders(len(varIDs))+`)
		 ORDER BY sort_order ASC, id ASC`,
		varIDs...,
	)
	if err != nil {
		return err
	}
	defer imgRows.Close()

	for imgRows.Next() {
		var varID uint64
		var img domain.ImageInfo
		if err := imgRows.Scan(&varID, &img.Order, &img.URL, &img.File); err != nil {
			return err
		}
		loc := varIDToLoc[varID]
		products[loc[0]].Variants[loc[1]].Images = append(products[loc[0]].Variants[loc[1]].Images, img)
	}
	return imgRows.Err()
}
