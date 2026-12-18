package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"server/internal/apperror"
	"server/internal/auth"
	"server/internal/domain"
	"server/internal/httputil"
	"strings"
	"time"
)

// ==================== Products & Variants ====================

func (s *CatalogService) ListERPProducts(ctx context.Context, f domain.ProductFilter) (domain.ProductListResult, error) {
	if err := s.requireRepo(); err != nil {
		return domain.ProductListResult{}, err
	}
	all, err := s.repo.QueryProducts(ctx, domain.ProductFilter{
		Brand:      f.Brand,
		Category:   f.Category,
		Status:     f.Status,
		Listing:    f.Listing,
		IncludeBuy: true,
	})
	if err != nil {
		return domain.ProductListResult{}, apperror.Internal("Failed to load products", err)
	}

	filtered := filterProductsInMemory(all, f)
	stats := computeProductStats(filtered)
	total := len(filtered)
	paged := paginateProducts(filtered, f.Page, f.Size)

	for i := range paged {
		paged[i].Gender = deriveGenderFromTags(paged[i].Tags)
	}

	return domain.ProductListResult{
		DataList: paged,
		Total:    total,
		RowCount: total,
		Stats:    &stats,
	}, nil
}

func (s *CatalogService) GetERPProductByID(ctx context.Context, ref string) (*domain.Product, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	p, err := s.repo.FindProductByRef(ctx, ref, false, false)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Product not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load product", err)
	}
	p.Gender = deriveGenderFromTags(p.Tags)
	return p, nil
}

func (s *CatalogService) CreateProduct(ctx context.Context, input domain.Product, thumb *httputil.UploadedFile) (*domain.Product, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Name) == "" {
		return nil, apperror.BadRequest("Product name is required")
	}
	if thumb == nil {
		return nil, apperror.BadRequest("Thumbnail file is required")
	}

	key := fmt.Sprintf("products/uploads/%d_%s/thumb%s", time.Now().UnixMilli(), auth.NewRef("", 8, true), safeFileExt(thumb.Filename))
	url, err := s.uploadFile(ctx, thumb, key)
	if err != nil {
		return nil, err
	}

	input.Thumbnail = domain.ImageInfo{Order: 0, URL: url, File: key}
	input.Tags = syncProductTags(input, input.Tags)
	input.AvailableSizes = collectAvailableSizes(input.Variants)

	created, err := s.repo.CreateProduct(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to create product", err)
	}
	created.Gender = deriveGenderFromTags(created.Tags)
	s.InvalidateCache()
	return created, nil
}

func (s *CatalogService) UpdateProduct(ctx context.Context, ref string, input domain.Product, thumb *httputil.UploadedFile) (*domain.Product, error) {
	existing, err := s.GetERPProductByID(ctx, ref)
	if err != nil {
		return nil, err
	}

	merged := *existing
	if strings.TrimSpace(input.Name) != "" {
		merged.Name = strings.TrimSpace(input.Name)
	}
	if input.Category != "" {
		merged.Category = input.Category
	}
	if input.Brand != "" {
		merged.Brand = input.Brand
	}
	if input.Description != "" {
		merged.Description = input.Description
	}
	if input.Weight >= 0 && input.Weight != 0 {
		merged.Weight = input.Weight
	}
	if input.BuyingPrice != nil {
		merged.BuyingPrice = input.BuyingPrice
	}
	if input.SellingPrice > 0 {
		merged.SellingPrice = input.SellingPrice
	}
	if input.MarketPrice >= 0 {
		merged.MarketPrice = input.MarketPrice
	}
	merged.Discount = input.Discount
	merged.Listing = input.Listing
	merged.Status = input.Status
	if input.Tags != nil {
		merged.Tags = input.Tags
	}
	if input.Gender != nil {
		merged.Gender = input.Gender
	}
	if input.Occasion != nil {
		merged.Occasion = input.Occasion
	}
	if input.Style != nil {
		merged.Style = input.Style
	}
	if input.Season != nil {
		merged.Season = input.Season
	}
	if input.Fit != "" {
		merged.Fit = input.Fit
	}
	if input.Material != "" {
		merged.Material = input.Material
	}
	if input.Variants != nil {
		merged.Variants = input.Variants
	}

	if thumb != nil {
		if existing.Thumbnail.File != "" && s.r2 != nil {
			_ = s.r2.Delete(ctx, existing.Thumbnail.File)
		}
		key := fmt.Sprintf("products/%s/thumbnail/thumb_%d%s", ref, time.Now().UnixMilli(), safeFileExt(thumb.Filename))
		url, err := s.uploadFile(ctx, thumb, key)
		if err != nil {
			return nil, err
		}
		merged.Thumbnail = domain.ImageInfo{Order: 0, URL: url, File: key}
	}

	merged.Tags = syncProductTags(merged, merged.Tags)
	merged.AvailableSizes = collectAvailableSizes(merged.Variants)

	saved, err := s.repo.UpdateProduct(ctx, ref, merged)
	if err != nil {
		return nil, apperror.Internal("Failed to update product", err)
	}
	saved.Gender = deriveGenderFromTags(saved.Tags)
	s.InvalidateCache()
	return saved, nil
}

func (s *CatalogService) DeleteProduct(ctx context.Context, ref string) error {
	if _, err := s.GetERPProductByID(ctx, ref); err != nil {
		return err
	}
	if err := s.repo.SoftDeleteProduct(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete product", err)
	}
	s.InvalidateCache()
	return nil
}

func (s *CatalogService) GetProductDropdown(ctx context.Context) ([]domain.ProductDropdownOption, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	return s.prodDropdownCache.GetOrLoad(ctx, "erp_product_dropdown", func(ctx context.Context) ([]domain.ProductDropdownOption, error) {
		t := true
		all, err := s.repo.QueryProducts(ctx, domain.ProductFilter{Status: &t, Listing: &t})
		if err != nil {
			return nil, apperror.Internal("Failed to load product dropdown", err)
		}
		out := make([]domain.ProductDropdownOption, 0, len(all))
		for _, p := range all {
			buying := 0.0
			if p.BuyingPrice != nil {
				buying = *p.BuyingPrice
			}
			out = append(out, domain.ProductDropdownOption{
				ID:             p.ID,
				Label:          p.Name,
				BuyingPrice:    buying,
				SellingPrice:   p.SellingPrice,
				Variants:       p.Variants,
				AvailableSizes: p.AvailableSizes,
				Thumbnail:      p.Thumbnail,
				Brand:          p.Brand,
				Category:       p.Category,
			})
		}
		return out, nil
	})
}

func (s *CatalogService) GetPopularProducts(ctx context.Context, startDate, endDate string, limit int) ([]domain.PopularItem, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 10
	}
	start, err := parseFlexibleDate(startDate, false)
	if err != nil {
		return []domain.PopularItem{}, nil
	}
	end, err := parseFlexibleDate(endDate, true)
	if err != nil {
		return []domain.PopularItem{}, nil
	}

	topRows, err := s.repo.FindTopSoldProductRefs(ctx, start, end, limit)
	if err != nil {
		return nil, apperror.Internal("Failed to load popular products", err)
	}
	if len(topRows) == 0 {
		return []domain.PopularItem{}, nil
	}

	refs := make([]string, 0, len(topRows))
	for _, r := range topRows {
		refs = append(refs, r.Ref)
	}
	products, err := s.repo.FindProductsByRefs(ctx, refs, false)
	if err != nil {
		return nil, apperror.Internal("Failed to hydrate popular products", err)
	}
	prodByRef := make(map[string]domain.Product, len(products))
	for _, p := range products {
		prodByRef[p.ID] = p
	}

	out := make([]domain.PopularItem, 0, len(topRows))
	for _, row := range topRows {
		if p, ok := prodByRef[row.Ref]; ok {
			out = append(out, domain.PopularItem{Item: p, SoldCount: row.SoldCount})
		}
	}
	return out, nil
}

// ==================== Variants ====================

func (s *CatalogService) PrepareAddedVariant(ctx context.Context, productRef string, input domain.ProductVariant, files []*httputil.UploadedFile) (*domain.ProductVariant, error) {
	if _, err := s.GetERPProductByID(ctx, productRef); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.VariantName) == "" {
		return nil, apperror.BadRequest("Variant name is required")
	}

	variantRef := auth.NewRef("var_", 8, true)
	imgs := append([]domain.ImageInfo(nil), input.Images...)
	for _, f := range files {
		fileID := auth.NewRef("", 8, true)
		key := fmt.Sprintf("products/%s/variants/%s/%s_img%s", productRef, variantRef, fileID, safeFileExt(f.Filename))
		u, err := s.uploadFile(ctx, f, key)
		if err != nil {
			return nil, err
		}
		imgs = append(imgs, domain.ImageInfo{URL: u, File: key})
	}
	for i := range imgs {
		imgs[i].Order = i
	}

	sizes := input.Sizes
	if sizes == nil {
		sizes = []string{}
	}

	return &domain.ProductVariant{
		ID:          variantRef,
		VariantID:   variantRef,
		VariantName: strings.TrimSpace(input.VariantName),
		Images:      imgs,
		Sizes:       sizes,
		Status:      input.Status,
		IsDeleted:   false,
	}, nil
}

func (s *CatalogService) PrepareUpdatedVariant(ctx context.Context, productRef, variantRef string, input domain.ProductVariant, files []*httputil.UploadedFile) (*domain.ProductVariant, error) {
	p, err := s.GetERPProductByID(ctx, productRef)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.VariantName) == "" {
		return nil, apperror.BadRequest("Variant name is required")
	}

	var existing *domain.ProductVariant
	for i := range p.Variants {
		if p.Variants[i].VariantID == variantRef {
			existing = &p.Variants[i]
			break
		}
	}
	if existing == nil {
		return nil, apperror.NotFound(fmt.Sprintf("Variant with ID %s not found", variantRef))
	}

	imgs := append([]domain.ImageInfo(nil), input.Images...)
	for _, f := range files {
		fileID := auth.NewRef("", 8, true)
		key := fmt.Sprintf("products/%s/variants/%s/%s_img%s", productRef, variantRef, fileID, safeFileExt(f.Filename))
		u, err := s.uploadFile(ctx, f, key)
		if err != nil {
			return nil, err
		}
		imgs = append(imgs, domain.ImageInfo{URL: u, File: key})
	}
	for i := range imgs {
		imgs[i].Order = i
	}

	sizes := input.Sizes
	if sizes == nil {
		sizes = existing.Sizes
	}

	return &domain.ProductVariant{
		ID:          variantRef,
		VariantID:   variantRef,
		VariantName: strings.TrimSpace(input.VariantName),
		Images:      imgs,
		Sizes:       sizes,
		Status:      input.Status,
		IsDeleted:   false,
	}, nil
}

func (s *CatalogService) DeleteVariant(ctx context.Context, productRef, variantRef string) error {
	if _, err := s.GetERPProductByID(ctx, productRef); err != nil {
		return err
	}
	deleted, err := s.repo.SoftDeleteVariant(ctx, productRef, variantRef)
	if err != nil {
		return apperror.Internal("Failed to delete variant", err)
	}
	if !deleted {
		return apperror.NotFound("Variant not found or already deleted")
	}
	s.InvalidateCache()
	return nil
}

func (s *CatalogService) GetVariantsDropdown(ctx context.Context, productRef string) ([]domain.VariantDropdownOption, error) {
	p, err := s.GetERPProductByID(ctx, productRef)
	if err != nil {
		if appErr, ok := apperror.As(err); ok && appErr.Code == http.StatusNotFound {
			return []domain.VariantDropdownOption{}, nil
		}
		return nil, err
	}
	out := make([]domain.VariantDropdownOption, 0)
	for _, v := range p.Variants {
		if v.IsDeleted || !v.Status {
			continue
		}
		out = append(out, domain.VariantDropdownOption{
			ID:     v.VariantID,
			Label:  v.VariantName,
			Sizes:  v.Sizes,
			Images: v.Images,
		})
	}
	return out, nil
}

// ==================== Web Public Catalog ====================

func (s *CatalogService) ListWebProducts(ctx context.Context, f domain.ProductFilter) (domain.ProductListResult, error) {
	if err := s.requireRepo(); err != nil {
		return domain.ProductListResult{}, err
	}
	t := true
	f.Status = &t
	f.Listing = &t
	f.ActiveVarSec = true

	cacheKey := webFilterCacheKey(f)
	return s.webListCache.GetOrLoad(ctx, cacheKey, func(ctx context.Context) (domain.ProductListResult, error) {
		var all []domain.Product
		var err error
		if f.Brand == "" && f.Category == "" && f.InStock == nil && !f.OnlyNew {
			all, err = s.getActiveWebCatalog(ctx)
		} else {
			all, err = s.repo.QueryProducts(ctx, f)
			if err != nil {
				return domain.ProductListResult{}, apperror.Internal("Failed to load products", err)
			}
			if f.OnlyNew && len(all) == 0 && f.Page <= 1 {
				fallback := f
				fallback.OnlyNew = false
				all, err = s.getActiveWebCatalogFiltered(ctx, fallback)
			}
		}
		if err != nil {
			return domain.ProductListResult{}, apperror.Internal("Failed to load products", err)
		}

		if f.OnlyDeals {
			promoRefs, _ := s.getActivePromoProductRefs(ctx)
			deals := make([]domain.Product, 0, len(all))
			for _, p := range all {
				if p.Discount > 0 || promoRefs[p.ID] {
					deals = append(deals, p)
				}
			}
			all = deals
		}

		filtered := filterWebProducts(all, f)
		total := len(filtered)
		paged := paginateProducts(filtered, f.Page, f.Size)
		enriched := s.enrichWebProducts(ctx, paged)
		slimmed := slimWebProducts(enriched)

		return domain.ProductListResult{
			DataList: slimmed,
			Total:    total,
			RowCount: total,
		}, nil
	})
}

func (s *CatalogService) GetWebHotProducts(ctx context.Context) (domain.ProductListResult, error) {
	if err := s.requireRepo(); err != nil {
		return domain.ProductListResult{}, err
	}
	return s.webListCache.GetOrLoad(ctx, "hot_products", func(ctx context.Context) (domain.ProductListResult, error) {
		end := time.Now().UTC()
		start := end.AddDate(0, 0, -30)
		topRows, err := s.repo.FindTopSoldProductRefs(ctx, start, end, 10)
		if err != nil {
			return domain.ProductListResult{}, apperror.Internal("Failed to load hot products", err)
		}
		if len(topRows) == 0 {
			return domain.ProductListResult{DataList: []domain.Product{}, Total: 0}, nil
		}

		refs := make([]string, 0, len(topRows))
		for _, r := range topRows {
			refs = append(refs, r.Ref)
		}
		products, err := s.repo.FindProductsByRefs(ctx, refs, true)
		if err != nil {
			return domain.ProductListResult{}, apperror.Internal("Failed to load hot products", err)
		}
		prodByRef := make(map[string]domain.Product, len(products))
		for _, p := range products {
			if p.Listing && p.Status && len(p.Variants) > 0 {
				prodByRef[p.ID] = p
			}
		}
		ordered := make([]domain.Product, 0, len(topRows))
		for _, row := range topRows {
			if p, ok := prodByRef[row.Ref]; ok {
				ordered = append(ordered, p)
			}
		}
		enriched := s.enrichWebProducts(ctx, ordered)
		slimmed := slimWebProducts(enriched)
		return domain.ProductListResult{DataList: slimmed, Total: len(slimmed)}, nil
	})
}

func (s *CatalogService) GetWebProductByID(ctx context.Context, ref string) (*domain.Product, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	return s.webProductCache.GetOrLoad(ctx, ref, func(ctx context.Context) (*domain.Product, error) {
		p, err := s.repo.FindProductByRef(ctx, ref, true, true)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apperror.NotFound("Product not found")
		}
		if err != nil {
			return nil, apperror.Internal("Failed to load product", err)
		}
		enriched := s.enrichWebProducts(ctx, []domain.Product{*p})
		return &enriched[0], nil
	})
}

func (s *CatalogService) GetWebSimilarProducts(ctx context.Context, ref string, limit int) ([]domain.Product, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 8
	}
	cacheKey := fmt.Sprintf("%s|%d", ref, limit)
	return s.webSimilarCache.GetOrLoad(ctx, cacheKey, func(ctx context.Context) ([]domain.Product, error) {
		target, err := s.GetWebProductByID(ctx, ref)
		if err != nil {
			if appErr, ok := apperror.As(err); ok && appErr.Code == http.StatusNotFound {
				return []domain.Product{}, nil
			}
			return nil, apperror.Internal("Failed to load similar products", err)
		}

		all, err := s.getActiveWebCatalog(ctx)
		if err != nil {
			return nil, apperror.Internal("Failed to load similar products", err)
		}

		targetCat := strings.ToLower(target.Category)
		targetBrand := strings.ToLower(target.Brand)
		matches := make([]domain.Product, 0, limit)
		for _, p := range all {
			if p.ID == ref || len(p.Variants) == 0 {
				continue
			}
			if (targetCat != "" && strings.ToLower(p.Category) == targetCat) ||
				(targetBrand != "" && strings.ToLower(p.Brand) == targetBrand) {
				matches = append(matches, p)
				if len(matches) >= limit {
					break
				}
			}
		}
		return slimWebProducts(s.enrichWebProducts(ctx, matches)), nil
	})
}

func (s *CatalogService) GetWebStock(ctx context.Context, productRef, variantRef, size string) (int, error) {
	if err := s.requireRepo(); err != nil {
		return 0, err
	}
	stockRef := s.getOnlineStockRef(ctx)
	if variantRef == "null" {
		variantRef = ""
	}
	qty, err := s.repo.GetStockQuantity(ctx, productRef, variantRef, size, stockRef)
	if err != nil {
		return 0, apperror.Internal("Failed to fetch stock", err)
	}
	if qty < 0 {
		qty = 0
	}
	return qty, nil
}

func (s *CatalogService) GetWebBatchStock(ctx context.Context, productRef, variantRef string, sizes []string) (map[string]int, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	stockRef := s.getOnlineStockRef(ctx)
	if variantRef == "null" {
		variantRef = ""
	}
	out := make(map[string]int, len(sizes))
	for _, sz := range sizes {
		qty, err := s.repo.GetStockQuantity(ctx, productRef, variantRef, sz, stockRef)
		if err != nil {
			return nil, apperror.Internal("Failed to fetch stock", err)
		}
		if qty < 0 {
			qty = 0
		}
		out[sz] = qty
	}
	return out, nil
}

// ==================== Helpers ====================

func (s *CatalogService) getActiveWebCatalog(ctx context.Context) ([]domain.Product, error) {
	return s.webCatalogCache.GetOrLoad(ctx, "all_web", func(ctx context.Context) ([]domain.Product, error) {
		t := true
		return s.repo.QueryProducts(ctx, domain.ProductFilter{Status: &t, Listing: &t, ActiveVarSec: true})
	})
}

func (s *CatalogService) getActiveWebCatalogFiltered(ctx context.Context, f domain.ProductFilter) ([]domain.Product, error) {
	if f.Brand == "" && f.Category == "" && f.InStock == nil && !f.OnlyNew {
		return s.getActiveWebCatalog(ctx)
	}
	return s.repo.QueryProducts(ctx, f)
}

func (s *CatalogService) getOnlineStockRef(ctx context.Context) string {
	ref, err := s.refCache.GetOrLoad(ctx, "online_stock_ref", func(ctx context.Context) (string, error) {
		return s.repo.GetOnlineStockRef(ctx), nil
	})
	if err != nil || ref == "" {
		return "MAIN"
	}
	return ref
}

func (s *CatalogService) getApprovedPOProductRefs(ctx context.Context) (map[string]bool, error) {
	return s.refSetCache.GetOrLoad(ctx, "approved_po", func(ctx context.Context) (map[string]bool, error) {
		return s.repo.FindApprovedPOProductRefs(ctx)
	})
}

func (s *CatalogService) getActivePromoProductRefs(ctx context.Context) (map[string]bool, error) {
	return s.refSetCache.GetOrLoad(ctx, "active_promo", func(ctx context.Context) (map[string]bool, error) {
		return s.repo.FindActivePromoProductRefs(ctx)
	})
}

func webFilterCacheKey(f domain.ProductFilter) string {
	inStockStr := ""
	if f.InStock != nil {
		if *f.InStock {
			inStockStr = "1"
		} else {
			inStockStr = "0"
		}
	}
	return fmt.Sprintf("p=%d|s=%d|q=%s|b=%s|c=%s|in=%s|t=%s|sz=%s|g=%s|new=%t|deals=%t",
		f.Page, f.Size, f.Search, strings.ToLower(f.Brand), strings.ToLower(f.Category),
		inStockStr, strings.Join(f.Tags, ","), strings.Join(f.Sizes, ","),
		f.Gender, f.OnlyNew, f.OnlyDeals)
}

// slimWebProducts strips heavyweight detail-only fields (description, secondary variant gallery images,
// and internal tag metadata) from list/card responses to minimize payload bytes over slow connections.
func slimWebProducts(products []domain.Product) []domain.Product {
	out := make([]domain.Product, len(products))
	for i, p := range products {
		p.Description = ""
		p.NameLower = ""
		p.Tags = []string{}
		p.Gender = nil
		p.Occasion = nil
		p.Style = nil
		p.Season = nil
		p.Fit = ""
		p.Material = ""
		p.AvailableSizes = []string{}
		if len(p.Variants) > 0 {
			slimVars := make([]domain.ProductVariant, len(p.Variants))
			for j, v := range p.Variants {
				v.Sizes = []string{}
				if len(v.Images) > 1 {
					v.Images = []domain.ImageInfo{v.Images[0]}
				}
				slimVars[j] = v
			}
			p.Variants = slimVars
		}
		out[i] = p
	}
	return out
}

func (s *CatalogService) enrichWebProducts(ctx context.Context, products []domain.Product) []domain.Product {
	approvedPO, _ := s.getApprovedPOProductRefs(ctx)
	productRefs := make([]string, 0, len(products))
	for _, p := range products {
		if p.ID != "" {
			productRefs = append(productRefs, p.ID)
		}
	}
	onlineStockRef := s.getOnlineStockRef(ctx)
	liveStock, err := s.repo.FindPositiveOnlineStockByProductRefs(ctx, productRefs, onlineStockRef)
	hasLiveStock := err == nil
	ninetyDaysAgo := time.Now().UTC().AddDate(0, 0, -90)

	out := make([]domain.Product, len(products))
	for i, p := range products {
		p.BuyingPrice = nil // never expose cost price on public web API
		p.Gender = deriveGenderFromTags(p.Tags)
		if t, err := time.Parse(time.RFC3339, p.CreatedAt); err == nil {
			p.IsNewArrival = !t.Before(ninetyDaysAgo)
		}
		if hasLiveStock {
			if qty, ok := liveStock[p.ID]; ok {
				p.TotalStock = qty
				p.InStock = qty > 0
			}
		}
		p.IsRestockingSoon = !p.InStock && approvedPO[p.ID]
		out[i] = p
	}
	return out
}

func syncProductTags(p domain.Product, existing []string) []string {
	seen := make(map[string]bool)
	tags := make([]string, 0)
	add := func(raw string) {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t != "" && !seen[t] {
			seen[t] = true
			tags = append(tags, t)
		}
	}
	for _, t := range existing {
		add(t)
	}
	add(p.Brand)
	add(p.Category)
	for _, v := range p.Gender {
		add(v)
	}
	for _, v := range p.Occasion {
		add(v)
	}
	for _, v := range p.Style {
		add(v)
	}
	for _, v := range p.Season {
		add(v)
	}
	add(p.Fit)
	add(p.Material)
	return tags
}

func deriveGenderFromTags(tags []string) []string {
	out := make([]string, 0)
	for _, t := range tags {
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "men", "women", "kids", "unisex":
			out = append(out, strings.ToLower(strings.TrimSpace(t)))
		}
	}
	return out
}

func collectAvailableSizes(variants []domain.ProductVariant) []string {
	seen := make(map[string]bool)
	sizes := make([]string, 0)
	for _, v := range variants {
		if v.IsDeleted {
			continue
		}
		for _, sz := range v.Sizes {
			if sz != "" && !seen[sz] {
				seen[sz] = true
				sizes = append(sizes, sz)
			}
		}
	}
	return sizes
}

func filterProductsInMemory(products []domain.Product, f domain.ProductFilter) []domain.Product {
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(f.Search)))
	if len(terms) == 0 {
		return products
	}
	out := make([]domain.Product, 0, len(products))
	for _, p := range products {
		nameLower := strings.ToLower(p.Name)
		brandLower := strings.ToLower(p.Brand)
		catLower := strings.ToLower(p.Category)
		matchedAll := true
		for _, term := range terms {
			inTags := false
			for _, t := range p.Tags {
				if strings.Contains(strings.ToLower(t), term) {
					inTags = true
					break
				}
			}
			if !strings.Contains(nameLower, term) && !strings.Contains(brandLower, term) && !strings.Contains(catLower, term) && !inTags {
				matchedAll = false
				break
			}
		}
		if matchedAll {
			out = append(out, p)
		}
	}
	return out
}

func filterWebProducts(products []domain.Product, f domain.ProductFilter) []domain.Product {
	out := make([]domain.Product, 0, len(products))
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(f.Search)))

	for _, p := range products {
		if len(p.Variants) == 0 {
			continue
		}
		if f.Gender != "" {
			gLower := strings.ToLower(strings.TrimSpace(f.Gender))
			hasGender := false
			for _, t := range p.Tags {
				if strings.ToLower(t) == gLower {
					hasGender = true
					break
				}
			}
			if !hasGender {
				continue
			}
		}
		if len(f.Tags) > 0 {
			hasTag := false
			for _, want := range f.Tags {
				wLower := strings.ToLower(strings.TrimSpace(want))
				for _, pt := range p.Tags {
					if strings.ToLower(pt) == wLower {
						hasTag = true
						break
					}
				}
				if hasTag {
					break
				}
			}
			if !hasTag {
				continue
			}
		}
		if len(f.Sizes) > 0 {
			sizeSet := make(map[string]bool)
			for _, v := range p.Variants {
				for _, sz := range v.Sizes {
					sizeSet[strings.ToLower(sz)] = true
				}
			}
			hasSize := false
			for _, want := range f.Sizes {
				if sizeSet[strings.ToLower(strings.TrimSpace(want))] {
					hasSize = true
					break
				}
			}
			if !hasSize {
				continue
			}
		}
		if len(terms) > 0 {
			nameLower := strings.ToLower(p.Name)
			brandLower := strings.ToLower(p.Brand)
			catLower := strings.ToLower(p.Category)
			ok := true
			for _, term := range terms {
				inTags := false
				for _, pt := range p.Tags {
					if strings.Contains(strings.ToLower(pt), term) {
						inTags = true
						break
					}
				}
				if !strings.Contains(nameLower, term) && !strings.Contains(brandLower, term) && !strings.Contains(catLower, term) && !inTags {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

func paginateProducts(products []domain.Product, page, size int) []domain.Product {
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	start := (page - 1) * size
	if start >= len(products) {
		return []domain.Product{}
	}
	end := start + size
	if end > len(products) {
		end = len(products)
	}
	return products[start:end]
}

func computeProductStats(products []domain.Product) domain.ProductStats {
	stats := domain.ProductStats{
		TotalProducts: len(products),
	}
	var marginSum float64
	var marginCount int
	for _, p := range products {
		stats.TotalStock += p.TotalStock
		if p.Status {
			stats.ActiveProducts++
		}
		buying := 0.0
		if p.BuyingPrice != nil {
			buying = *p.BuyingPrice
		}
		finalPrice := p.SellingPrice * (1 - p.Discount/100)
		if finalPrice > 0 && buying > 0 {
			marginSum += ((finalPrice - buying) / finalPrice) * 100
			marginCount++
		}
	}
	if marginCount > 0 {
		stats.AvgMargin = int(math.Round(marginSum / float64(marginCount)))
	}
	return stats
}

func parseFlexibleDate(raw string, endOfDay bool) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, errors.New("empty date")
	}
	layouts := []string{
		time.RFC3339,
		"2006-01-02",
		"2006/01/02",
	}
	var parsed time.Time
	var err error
	for _, layout := range layouts {
		parsed, err = time.Parse(layout, s)
		if err == nil {
			if endOfDay && len(s) <= 10 {
				parsed = parsed.Add(23*time.Hour + 59*time.Minute + 59*time.Second)
			}
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, err
}
