package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"server/internal/apperror"
	"server/internal/auth"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/repository"
	"server/internal/storage"
)

// MaxPromotionDescriptionLength caps promotion descriptions so cards and banners stay scannable.
const MaxPromotionDescriptionLength = 200

// MarketingService handles Combos, Coupons, and Promotions across ERP & Web storefronts.
type MarketingService struct {
	repo        *repository.MarketingRepository
	catalogRepo *repository.CatalogRepository
	r2          *storage.R2Client
}

// NewMarketingService creates a MarketingService.
func NewMarketingService(repo *repository.MarketingRepository, catalogRepo *repository.CatalogRepository, r2 *storage.R2Client) *MarketingService {
	return &MarketingService{repo: repo, catalogRepo: catalogRepo, r2: r2}
}

func (s *MarketingService) requireRepo() error {
	if s.repo == nil {
		return apperror.ServiceUnavailable("Database not configured")
	}
	return nil
}

func (s *MarketingService) uploadImage(ctx context.Context, file *httputil.UploadedFile, key string) (string, error) {
	if s.r2 == nil {
		return "", apperror.ServiceUnavailable("Storage client is not configured")
	}
	ct := strings.TrimSpace(file.ContentType)
	if ct == "" {
		ct = http.DetectContentType(file.Data)
	}
	return s.r2.Upload(ctx, key, bytes.NewReader(file.Data), ct)
}

// ==================== Combos ====================

func (s *MarketingService) ListCombos(ctx context.Context, page, size int, activeOnly bool) (map[string]any, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, total, err := s.repo.ListCombos(ctx, page, size, activeOnly)
	if err != nil {
		return nil, apperror.Internal("Failed to load combos", err)
	}
	if size <= 0 {
		size = 20
	}
	totalPages := (total + size - 1) / size
	return map[string]any{
		"dataList":   list,
		"rowCount":   total,
		"total":      total,
		"totalPages": totalPages,
	}, nil
}

func (s *MarketingService) ListActiveCombos(ctx context.Context) ([]domain.ComboProduct, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, _, err := s.repo.ListCombos(ctx, 1, 100, true)
	if err != nil {
		return nil, apperror.Internal("Failed to load active combos", err)
	}
	return list, nil
}

func (s *MarketingService) GetCombo(ctx context.Context, id string) (*domain.ComboProduct, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	c, err := s.repo.FindComboByRef(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Combo not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load combo", err)
	}
	if s.catalogRepo != nil && len(c.Items) > 0 {
		refs := make([]string, 0, len(c.Items))
		seen := make(map[string]struct{}, len(c.Items))
		for _, it := range c.Items {
			if it.ProductID == "" {
				continue
			}
			if _, ok := seen[it.ProductID]; !ok {
				seen[it.ProductID] = struct{}{}
				refs = append(refs, it.ProductID)
			}
		}
		if len(refs) > 0 {
			if products, pErr := s.catalogRepo.FindProductsByRefs(ctx, refs, true); pErr == nil {
				byRef := make(map[string]domain.Product, len(products))
				for _, p := range products {
					byRef[p.ID] = p
				}
				for i := range c.Items {
					if fullProd, ok := byRef[c.Items[i].ProductID]; ok {
						prodCopy := fullProd
						c.Items[i].Product = &prodCopy
					}
				}
			}
		}
	}
	return c, nil
}

func (s *MarketingService) CreateCombo(ctx context.Context, input domain.ComboProduct, file *httputil.UploadedFile) (*domain.ComboProduct, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Name) == "" || len(input.Items) == 0 {
		return nil, apperror.BadRequest("Name and at least one item required")
	}
	if file != nil && len(file.Data) > 0 {
		key := fmt.Sprintf("combos/uploads/%d_%s_thumb%s", time.Now().UTC().UnixMilli(), auth.NewRef("", 6, true), safeFileExt(file.Filename))
		url, err := s.uploadImage(ctx, file, key)
		if err != nil {
			return nil, apperror.Internal("Failed to upload combo thumbnail", err)
		}
		input.Thumbnail = &domain.ImageInfo{URL: url, File: key, Order: 0}
	}
	created, err := s.repo.CreateCombo(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to create combo", err)
	}
	return created, nil
}

func (s *MarketingService) UpdateCombo(ctx context.Context, id string, input domain.ComboProduct, file *httputil.UploadedFile) (*domain.ComboProduct, error) {
	existing, err := s.GetCombo(ctx, id)
	if err != nil {
		return nil, err
	}
	merged := *existing
	if strings.TrimSpace(input.Name) != "" {
		merged.Name = input.Name
	}
	if input.Description != "" {
		merged.Description = input.Description
	}
	if input.OriginalPrice != 0 {
		merged.OriginalPrice = input.OriginalPrice
	}
	if input.ComboPrice != 0 {
		merged.ComboPrice = input.ComboPrice
	}
	if input.Savings != 0 {
		merged.Savings = input.Savings
	}
	if input.Type != "" {
		merged.Type = input.Type
	}
	if input.BuyQuantity != nil {
		merged.BuyQuantity = input.BuyQuantity
	}
	if input.GetQuantity != nil {
		merged.GetQuantity = input.GetQuantity
	}
	if input.GetDiscount != nil {
		merged.GetDiscount = input.GetDiscount
	}
	if input.Status != "" {
		merged.Status = input.Status
	}
	if input.StartDate != "" {
		merged.StartDate = input.StartDate
	}
	if input.EndDate != "" {
		merged.EndDate = input.EndDate
	}
	if input.Items != nil {
		merged.Items = input.Items
	}
	if file != nil && len(file.Data) > 0 {
		if existing.Thumbnail != nil && existing.Thumbnail.File != "" && s.r2 != nil {
			_ = s.r2.Delete(ctx, existing.Thumbnail.File)
		}
		key := fmt.Sprintf("combos/%s/thumbnail/thumb_%d%s", id, time.Now().UTC().UnixMilli(), safeFileExt(file.Filename))
		url, err := s.uploadImage(ctx, file, key)
		if err != nil {
			return nil, apperror.Internal("Failed to upload combo thumbnail", err)
		}
		merged.Thumbnail = &domain.ImageInfo{URL: url, File: key, Order: 0}
	}
	saved, err := s.repo.UpdateCombo(ctx, id, merged)
	if err != nil {
		return nil, apperror.Internal("Failed to update combo", err)
	}
	return saved, nil
}

func (s *MarketingService) DeleteCombo(ctx context.Context, id string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	err := s.repo.SoftDeleteCombo(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound(fmt.Sprintf("Combo with ID %s not found", id))
	}
	if err != nil {
		return apperror.Internal("Failed to delete combo", err)
	}
	return nil
}

// ==================== Coupons ====================

func (s *MarketingService) ListCoupons(ctx context.Context, page, size int, status, search string) (domain.ListResult[domain.Coupon], error) {
	if err := s.requireRepo(); err != nil {
		return domain.ListResult[domain.Coupon]{}, err
	}
	list, total, err := s.repo.ListCoupons(ctx, page, size, status, search, false)
	if err != nil {
		return domain.ListResult[domain.Coupon]{}, apperror.Internal("Failed to load coupons", err)
	}
	return domain.ListResult[domain.Coupon]{DataList: list, RowCount: total, Total: total}, nil
}

func (s *MarketingService) ListActiveCoupons(ctx context.Context) ([]domain.Coupon, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, _, err := s.repo.ListCoupons(ctx, 1, 100, "", "", true)
	if err != nil {
		return nil, apperror.Internal("Failed to load active coupons", err)
	}
	return list, nil
}

func (s *MarketingService) GetCoupon(ctx context.Context, id string) (*domain.Coupon, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	cp, err := s.repo.FindCouponByRef(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound(fmt.Sprintf("Coupon with ID %s not found", id))
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load coupon", err)
	}
	return cp, nil
}

func (s *MarketingService) CreateCoupon(ctx context.Context, input domain.Coupon) (*domain.Coupon, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Code) == "" || strings.TrimSpace(input.DiscountType) == "" {
		return nil, apperror.BadRequest("Code and Discount Type required")
	}
	if input.Name == "" {
		input.Name = input.Code
	}
	created, err := s.repo.CreateCoupon(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to create coupon", err)
	}
	return created, nil
}

func (s *MarketingService) UpdateCoupon(ctx context.Context, id string, patch map[string]any, parsed domain.Coupon) (*domain.Coupon, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	existing, err := s.repo.FindCouponByRef(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound(fmt.Sprintf("Coupon with ID %s not found", id))
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load coupon", err)
	}
	merged := *existing
	if _, ok := patch["code"]; ok {
		merged.Code = parsed.Code
	}
	if _, ok := patch["name"]; ok {
		merged.Name = parsed.Name
	}
	if _, ok := patch["description"]; ok {
		merged.Description = strings.TrimSpace(parsed.Description)
		if err := validatePromotionDescription(merged.Description); err != nil {
			return nil, err
		}
	}
	if _, ok := patch["discountType"]; ok {
		merged.DiscountType = parsed.DiscountType
	}
	if _, ok := patch["discountValue"]; ok {
		merged.DiscountValue = parsed.DiscountValue
	}
	if _, ok := patch["maxDiscount"]; ok {
		merged.MaxDiscount = parsed.MaxDiscount
	}
	if _, ok := patch["minOrderAmount"]; ok {
		merged.MinOrderAmount = parsed.MinOrderAmount
	}
	if _, ok := patch["minQuantity"]; ok {
		merged.MinQuantity = parsed.MinQuantity
	}
	if _, ok := patch["applicableProducts"]; ok {
		merged.ApplicableProducts = parsed.ApplicableProducts
	}
	if _, ok := patch["applicableProductVariants"]; ok {
		merged.ApplicableProductVariants = parsed.ApplicableProductVariants
	}
	if _, ok := patch["applicableCategories"]; ok {
		merged.ApplicableCategories = parsed.ApplicableCategories
	}
	if _, ok := patch["excludedProducts"]; ok {
		merged.ExcludedProducts = parsed.ExcludedProducts
	}
	if _, ok := patch["restrictedToUsers"]; ok {
		merged.RestrictedToUsers = parsed.RestrictedToUsers
	}
	if _, ok := patch["usageLimit"]; ok {
		merged.UsageLimit = parsed.UsageLimit
	}
	if _, ok := patch["perUserLimit"]; ok {
		merged.PerUserLimit = parsed.PerUserLimit
	}
	if _, ok := patch["firstOrderOnly"]; ok {
		merged.FirstOrderOnly = parsed.FirstOrderOnly
	}
	if _, ok := patch["startDate"]; ok {
		merged.StartDate = parsed.StartDate
	}
	if _, ok := patch["endDate"]; ok {
		merged.EndDate = parsed.EndDate
	}
	if _, ok := patch["status"]; ok {
		merged.Status = parsed.Status
		if _, hasActive := patch["isActive"]; !hasActive {
			merged.IsActive = strings.EqualFold(parsed.Status, "ACTIVE")
		}
	}
	if _, ok := patch["isActive"]; ok {
		merged.IsActive = parsed.IsActive
		if _, hasStatus := patch["status"]; !hasStatus {
			if merged.IsActive {
				merged.Status = "ACTIVE"
			} else {
				merged.Status = "INACTIVE"
			}
		}
	}
	updated, err := s.repo.UpdateCoupon(ctx, id, merged)
	if err != nil {
		return nil, apperror.Internal("Failed to update coupon", err)
	}
	return updated, nil
}

func (s *MarketingService) DeleteCoupon(ctx context.Context, id string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	err := s.repo.SoftDeleteCoupon(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound(fmt.Sprintf("Coupon with ID %s not found", id))
	}
	if err != nil {
		return apperror.Internal("Failed to delete coupon", err)
	}
	return nil
}

func (s *MarketingService) ValidateCoupon(ctx context.Context, code, userID string, cartTotal float64, items []domain.CartCheckItem, email, phone string) (domain.CouponValidationResult, error) {
	if err := s.requireRepo(); err != nil {
		return domain.CouponValidationResult{}, err
	}
	coupon, err := s.repo.FindCouponByCode(ctx, code)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.CouponValidationResult{Valid: false, Message: "Invalid coupon code"}, nil
	}
	if err != nil {
		return domain.CouponValidationResult{}, apperror.Internal("Failed to validate coupon", err)
	}

	for _, it := range items {
		if it.IsComboItem || strings.TrimSpace(it.ComboID) != "" {
			return domain.CouponValidationResult{
				Valid:      false,
				Restricted: true,
				Message:    "Coupons cannot be combined with combo deals",
			}, nil
		}
	}

	if !coupon.IsActive || strings.EqualFold(coupon.Status, "INACTIVE") {
		return domain.CouponValidationResult{Valid: false, Message: "Coupon is not active"}, nil
	}

	now := time.Now().UTC()
	if st, ok := parseISOOrDate(coupon.StartDate); ok && now.Before(st) {
		return domain.CouponValidationResult{Valid: false, Message: "Coupon has not started yet"}, nil
	}
	if en, ok := parseISOOrDate(coupon.EndDate); ok && now.After(endOfDayUTC(en)) {
		return domain.CouponValidationResult{Valid: false, Message: "Coupon has expired"}, nil
	}

	if coupon.UsageLimit != nil && *coupon.UsageLimit > 0 && coupon.UsageCount >= *coupon.UsageLimit {
		return domain.CouponValidationResult{Valid: false, Message: "Coupon usage limit reached"}, nil
	}

	if len(coupon.RestrictedToUsers) > 0 {
		allowed := false
		for _, u := range coupon.RestrictedToUsers {
			if userID != "" && u == userID {
				allowed = true
				break
			}
		}
		if !allowed {
			return domain.CouponValidationResult{Valid: false, Restricted: true, Message: "This coupon is not valid for your account"}, nil
		}
	}

	if coupon.PerUserLimit != nil && *coupon.PerUserLimit > 0 {
		for _, ident := range []string{userID, phone, email} {
			ident = strings.TrimSpace(ident)
			if ident == "" || ident == "guest" {
				continue
			}
			cnt, err := s.repo.CountCouponUsageByIdentifier(ctx, coupon.ID, ident)
			if err == nil && cnt >= *coupon.PerUserLimit {
				return domain.CouponValidationResult{Valid: false, Message: "You have already used this coupon"}, nil
			}
		}
	}

	if coupon.FirstOrderOnly && (userID != "" || email != "" || phone != "") {
		hasPrior, err := s.repo.HasPriorOrder(ctx, userID, email, phone)
		if err == nil && hasPrior {
			return domain.CouponValidationResult{Valid: false, Message: "This coupon is only valid for first-time orders"}, nil
		}
	}

	// Enrich category/brand metadata from catalog when missing on client-supplied cart items
	items = s.enrichCartCheckItems(ctx, items)

	if len(items) > 0 {
		cartTotal = sumCartCheckItemsNet(items)
	} else {
		cartTotal = round2(math.Max(0, cartTotal))
	}

	if coupon.MinOrderAmount != nil && cartTotal < *coupon.MinOrderAmount {
		return domain.CouponValidationResult{
			Valid:   false,
			Message: fmt.Sprintf("Minimum order amount of Rs. %.0f required", *coupon.MinOrderAmount),
		}, nil
	}

	totalQty := 0
	for _, it := range items {
		totalQty += it.Quantity
	}
	if coupon.MinQuantity != nil && totalQty < *coupon.MinQuantity {
		return domain.CouponValidationResult{
			Valid:   false,
			Message: fmt.Sprintf("Minimum %d items required to use this coupon", *coupon.MinQuantity),
		}, nil
	}

	if len(coupon.ApplicableProductVariants) > 0 && !checkVariantTargets(items, coupon.ApplicableProductVariants) {
		return domain.CouponValidationResult{Valid: false, Restricted: true, Message: "This coupon is not valid for the product variants in your cart"}, nil
	}
	if len(coupon.ApplicableProducts) > 0 && len(coupon.ApplicableProductVariants) == 0 {
		if len(filterByProdIDs(items, coupon.ApplicableProducts)) == 0 {
			return domain.CouponValidationResult{Valid: false, Restricted: true, Message: "This coupon is not valid for items in your cart"}, nil
		}
	}
	if len(coupon.ApplicableCategories) > 0 {
		if len(filterByCategories(items, coupon.ApplicableCategories)) == 0 {
			return domain.CouponValidationResult{Valid: false, Restricted: true, Message: "This coupon is not valid for the categories in your cart"}, nil
		}
	}

	eligibleItems := make([]domain.CartCheckItem, len(items))
	copy(eligibleItems, items)
	if len(coupon.ApplicableProductVariants) > 0 {
		eligibleItems = filterVariantTargets(eligibleItems, coupon.ApplicableProductVariants)
	} else if len(coupon.ApplicableProducts) > 0 {
		eligibleItems = filterByProdIDs(eligibleItems, coupon.ApplicableProducts)
	}
	if len(coupon.ApplicableCategories) > 0 {
		eligibleItems = filterByCategories(eligibleItems, coupon.ApplicableCategories)
	}
	if len(coupon.ExcludedProducts) > 0 && len(items) > 0 {
		eligibleItems = excludeByProdIDs(eligibleItems, coupon.ExcludedProducts)
		if len(eligibleItems) == 0 {
			return domain.CouponValidationResult{Valid: false, Restricted: true, Message: "This coupon cannot be applied to the items in your cart"}, nil
		}
	}

	eligibleTotal := cartTotal
	if len(items) > 0 {
		eligibleTotal = sumCartCheckItemsNet(eligibleItems)
	}

	discount := 0.0
	switch strings.ToUpper(coupon.DiscountType) {
	case "FIXED":
		discount = round2(math.Min(coupon.DiscountValue, eligibleTotal))
	case "PERCENTAGE":
		discount = (eligibleTotal * coupon.DiscountValue) / 100.0
		if coupon.MaxDiscount != nil && *coupon.MaxDiscount > 0 && discount > *coupon.MaxDiscount {
			discount = *coupon.MaxDiscount
		}
		discount = round2(math.Min(discount, eligibleTotal))
	case "FREE_SHIPPING":
		discount = 0
	}
	if discount < 0 {
		discount = 0
	}

	feedback := []domain.CouponConditionFeedback{}
	if coupon.MinOrderAmount != nil {
		req := *coupon.MinOrderAmount
		cur := cartTotal
		feedback = append(feedback, domain.CouponConditionFeedback{
			Type:     "MIN_ORDER_AMOUNT",
			Met:      cur >= req,
			Current:  &cur,
			Required: &req,
			Message:  fmt.Sprintf("Minimum order of Rs. %.0f met", req),
		})
	}
	if coupon.MinQuantity != nil {
		req := float64(*coupon.MinQuantity)
		cur := float64(totalQty)
		feedback = append(feedback, domain.CouponConditionFeedback{
			Type:     "MIN_QUANTITY",
			Met:      totalQty >= *coupon.MinQuantity,
			Current:  &cur,
			Required: &req,
			Message:  fmt.Sprintf("Minimum %d items in cart", *coupon.MinQuantity),
		})
	}
	if strings.EqualFold(coupon.DiscountType, "FREE_SHIPPING") {
		feedback = append(feedback, domain.CouponConditionFeedback{
			Type:    "FREE_SHIPPING",
			Met:     true,
			Message: "Free shipping on your order!",
		})
	}

	return domain.CouponValidationResult{
		Valid:             true,
		Discount:          discount,
		Coupon:            coupon,
		ConditionFeedback: feedback,
	}, nil
}

// ==================== Promotions ====================

func (s *MarketingService) ListPromotions(ctx context.Context, page, size int, status, search, promoType string) (domain.ListResult[domain.Promotion], error) {
	if err := s.requireRepo(); err != nil {
		return domain.ListResult[domain.Promotion]{}, err
	}
	list, total, err := s.repo.ListPromotions(ctx, page, size, status, search, promoType, false)
	if err != nil {
		return domain.ListResult[domain.Promotion]{}, apperror.Internal("Failed to load promotions", err)
	}
	return domain.ListResult[domain.Promotion]{DataList: list, RowCount: total, Total: total}, nil
}

func (s *MarketingService) ListActivePromotions(ctx context.Context) ([]domain.Promotion, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, _, err := s.repo.ListPromotions(ctx, 1, 100, "", "", "", true)
	if err != nil {
		return nil, apperror.Internal("Failed to load active promotions", err)
	}
	return list, nil
}

func (s *MarketingService) GetPromotion(ctx context.Context, id string) (*domain.Promotion, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	p, err := s.repo.FindPromotionByRef(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Promotion not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load promotion", err)
	}
	return p, nil
}

func validatePromotionDescription(desc string) error {
	if utf8.RuneCountInString(strings.TrimSpace(desc)) > MaxPromotionDescriptionLength {
		return apperror.BadRequest(fmt.Sprintf("Promotion description must be %d characters or fewer", MaxPromotionDescriptionLength))
	}
	return nil
}

func (s *MarketingService) CreatePromotion(ctx context.Context, input domain.Promotion, file *httputil.UploadedFile) (*domain.Promotion, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Name) == "" || strings.TrimSpace(input.Type) == "" {
		return nil, apperror.BadRequest("Name and Type are required")
	}
	input.Description = strings.TrimSpace(input.Description)
	if err := validatePromotionDescription(input.Description); err != nil {
		return nil, err
	}
	if file != nil && len(file.Data) > 0 {
		key := fmt.Sprintf("promotions/uploads/%d_%s_banner%s", time.Now().UTC().UnixMilli(), auth.NewRef("", 6, true), safeFileExt(file.Filename))
		url, err := s.uploadImage(ctx, file, key)
		if err != nil {
			return nil, apperror.Internal("Failed to upload promotion banner", err)
		}
		input.BannerURL = url
	}
	created, err := s.repo.CreatePromotion(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to create promotion", err)
	}
	return created, nil
}

func (s *MarketingService) UpdatePromotion(ctx context.Context, id string, patch map[string]any, parsed domain.Promotion, file *httputil.UploadedFile) (*domain.Promotion, error) {
	existing, err := s.GetPromotion(ctx, id)
	if err != nil {
		return nil, err
	}
	merged := *existing
	if _, ok := patch["name"]; ok {
		merged.Name = parsed.Name
	}
	if _, ok := patch["description"]; ok {
		merged.Description = strings.TrimSpace(parsed.Description)
		if err := validatePromotionDescription(merged.Description); err != nil {
			return nil, err
		}
	}
	if _, ok := patch["type"]; ok {
		merged.Type = parsed.Type
	}
	if _, ok := patch["status"]; ok {
		merged.Status = parsed.Status
	}
	if _, ok := patch["startDate"]; ok {
		merged.StartDate = parsed.StartDate
	}
	if _, ok := patch["endDate"]; ok {
		merged.EndDate = parsed.EndDate
	}
	if _, ok := patch["bannerUrl"]; ok {
		merged.BannerURL = parsed.BannerURL
	}
	if _, ok := patch["bannerTitle"]; ok {
		merged.BannerTitle = parsed.BannerTitle
	}
	if _, ok := patch["bannerDescription"]; ok {
		merged.BannerDescription = parsed.BannerDescription
	}
	if _, ok := patch["link"]; ok {
		merged.Link = parsed.Link
	}
	if _, ok := patch["conditions"]; ok {
		merged.Conditions = parsed.Conditions
	}
	if _, ok := patch["actions"]; ok {
		merged.Actions = parsed.Actions
	}
	if _, ok := patch["usageLimit"]; ok {
		merged.UsageLimit = parsed.UsageLimit
	}
	if _, ok := patch["perUserLimit"]; ok {
		merged.PerUserLimit = parsed.PerUserLimit
	}
	if _, ok := patch["applicableProducts"]; ok {
		merged.ApplicableProducts = parsed.ApplicableProducts
	}
	if _, ok := patch["applicableProductVariants"]; ok {
		merged.ApplicableProductVariants = parsed.ApplicableProductVariants
	}
	if _, ok := patch["applicableCategories"]; ok {
		merged.ApplicableCategories = parsed.ApplicableCategories
	}
	if _, ok := patch["applicableBrands"]; ok {
		merged.ApplicableBrands = parsed.ApplicableBrands
	}
	if _, ok := patch["excludedProducts"]; ok {
		merged.ExcludedProducts = parsed.ExcludedProducts
	}
	if _, ok := patch["stackable"]; ok {
		merged.Stackable = parsed.Stackable
	}
	if _, ok := patch["priority"]; ok {
		merged.Priority = parsed.Priority
	}
	if _, ok := patch["isActive"]; ok {
		merged.IsActive = parsed.IsActive
	}
	if file != nil && len(file.Data) > 0 {
		key := fmt.Sprintf("promotions/%s/banner/banner_%d%s", id, time.Now().UTC().UnixMilli(), safeFileExt(file.Filename))
		url, err := s.uploadImage(ctx, file, key)
		if err != nil {
			return nil, apperror.Internal("Failed to upload promotion banner", err)
		}
		merged.BannerURL = url
	}
	updated, err := s.repo.UpdatePromotion(ctx, id, merged)
	if err != nil {
		return nil, apperror.Internal("Failed to update promotion", err)
	}
	return updated, nil
}

func (s *MarketingService) DeletePromotion(ctx context.Context, id string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	err := s.repo.SoftDeletePromotion(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound(fmt.Sprintf("Promotion with ID %s not found", id))
	}
	if err != nil {
		return apperror.Internal("Failed to delete promotion", err)
	}
	return nil
}

// CalculateCartDiscount computes active stackable/non-stackable promotion discounts for checkout.
func (s *MarketingService) CalculateCartDiscount(ctx context.Context, items []domain.CartCheckItem, cartTotal float64) (float64, []string, error) {
	discount, _, promoIDs, err := s.CalculateCartPromotions(ctx, items, cartTotal)
	return discount, promoIDs, err
}

// CalculateCartPromotions evaluates active promotions uniformly with targeting, item-discount deduplication,
// scaling min-quantity fixed discounts, BOGO, stacking, and FREE_SHIPPING flags.
func (s *MarketingService) CalculateCartPromotions(ctx context.Context, items []domain.CartCheckItem, cartTotal float64) (float64, bool, []string, error) {
	if err := s.requireRepo(); err != nil {
		return 0, false, nil, err
	}
	promos, _, err := s.repo.ListPromotions(ctx, 1, 100, "", "", "", true)
	if err != nil {
		return 0, false, nil, err
	}
	items = s.enrichCartCheckItems(ctx, items)
	totalDiscount, freeShipping, promoIDs := evaluatePromotions(promos, items, cartTotal)
	return totalDiscount, freeShipping, promoIDs, nil
}

// evaluatePromotions runs pure cart promotion evaluation ordered by descending priority.
// Stackable FREE_SHIPPING flags never block a non-stackable monetary promotion (and vice versa).
func evaluatePromotions(promos []domain.Promotion, items []domain.CartCheckItem, cartTotal float64) (float64, bool, []string) {
	ordered := make([]domain.Promotion, len(promos))
	copy(ordered, promos)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Priority > ordered[j].Priority })

	cartNetTotal := sumCartCheckItemsNet(items)
	if len(items) == 0 && cartTotal > 0 {
		cartNetTotal = round2(cartTotal)
	}

	totalDiscount := 0.0
	freeShipping := false
	hasMonetaryPromo := false
	monetaryLocked := false
	var promoIDs []string
	for _, p := range ordered {
		if p.UsageLimit != nil && *p.UsageLimit > 0 && p.UsageCount >= *p.UsageLimit {
			continue
		}

		eligibleItems := eligiblePromotionItems(p, items)
		if len(eligibleItems) == 0 {
			continue
		}
		if !promotionConditionsMet(p, eligibleItems, items, cartNetTotal) {
			continue
		}

		actType, val, maxDisc := extractPromoAction(p)
		if actType == "FREE_SHIPPING" {
			if !p.Stackable && (hasMonetaryPromo || freeShipping) {
				continue
			}
			freeShipping = true
			promoIDs = append(promoIDs, p.ID)
			if !p.Stackable {
				monetaryLocked = true
			}
			continue
		}

		if monetaryLocked || (!p.Stackable && hasMonetaryPromo) {
			continue
		}

		eligibleGross := sumCartCheckItemsGross(eligibleItems)
		eligibleItemDiscounts := sumCartCheckItemsDiscounts(eligibleItems)
		var eligibleQty int
		for _, it := range eligibleItems {
			eligibleQty += it.Quantity
		}

		grossDiscount := 0.0
		switch actType {
		case "PERCENTAGE_OFF", "PERCENTAGE":
			grossDiscount = (eligibleGross * val) / 100.0
			if maxDisc > 0 && grossDiscount > maxDisc {
				grossDiscount = maxDisc
			}
			grossDiscount = math.Min(grossDiscount, eligibleGross)
		case "FIXED_OFF", "FIXED":
			minQty := findPromoMinQty(p)
			if minQty > 0 {
				multiplier := eligibleQty / minQty
				grossDiscount = math.Min(val*float64(multiplier), eligibleGross)
			} else {
				grossDiscount = math.Min(val, eligibleGross)
			}
		case "BOGO":
			unitPrices := make([]float64, 0, eligibleQty)
			for _, it := range eligibleItems {
				for q := 0; q < it.Quantity; q++ {
					unitPrices = append(unitPrices, it.Price)
				}
			}
			if len(unitPrices) >= 2 {
				sort.Float64s(unitPrices)
				freeUnits := len(unitPrices) / 2
				for i := 0; i < freeUnits; i++ {
					grossDiscount += unitPrices[i]
				}
			}
		}

		// Prevent double dipping: promotion yields only incremental savings above base item discounts on eligible items.
		netExtra := round2(math.Max(0, round2(grossDiscount)-round2(eligibleItemDiscounts)))
		remainingNet := round2(math.Max(0, cartNetTotal-totalDiscount))
		d := round2(math.Min(netExtra, remainingNet))
		if d > 0 {
			totalDiscount = round2(totalDiscount + d)
			promoIDs = append(promoIDs, p.ID)
			hasMonetaryPromo = true
			if !p.Stackable {
				monetaryLocked = true
			}
		}
	}
	return totalDiscount, freeShipping, promoIDs
}

func eligiblePromotionItems(p domain.Promotion, items []domain.CartCheckItem) []domain.CartCheckItem {
	eligible := make([]domain.CartCheckItem, len(items))
	copy(eligible, items)
	if len(p.ExcludedProducts) > 0 {
		eligible = excludeByProdIDs(eligible, p.ExcludedProducts)
		if len(eligible) == 0 {
			return nil
		}
	}
	if len(p.ApplicableProductVariants) > 0 {
		eligible = filterVariantTargets(eligible, p.ApplicableProductVariants)
		if len(eligible) == 0 {
			return nil
		}
	}
	specTargets := extractPromoSpecificProductTargets(p)
	if len(specTargets) > 0 {
		eligible = filterVariantTargets(eligible, specTargets)
		if len(eligible) == 0 {
			return nil
		}
	} else if len(p.ApplicableProducts) > 0 {
		eligible = filterByProdIDs(eligible, p.ApplicableProducts)
		if len(eligible) == 0 {
			return nil
		}
	} else if len(p.ApplicableCategories) > 0 || len(p.ApplicableBrands) > 0 {
		if len(p.ApplicableCategories) > 0 {
			eligible = filterByCategories(eligible, p.ApplicableCategories)
		}
		if len(p.ApplicableBrands) > 0 {
			eligible = filterByBrands(eligible, p.ApplicableBrands)
		}
		if len(eligible) == 0 {
			return nil
		}
	}
	return eligible
}

func extractPromoSpecificProductTargets(p domain.Promotion) []domain.ProductVariantTarget {
	var specProds []domain.ProductVariantTarget
	for _, c := range p.Conditions {
		typ, _ := c["type"].(string)
		if typ != "SPECIFIC_PRODUCT" {
			continue
		}
		vm, _ := c["variantMode"].(string)
		var vids []string
		if raw, ok := c["variantIds"].([]any); ok {
			for _, r := range raw {
				if s, ok := r.(string); ok {
					vids = append(vids, s)
				}
			}
		}
		if pid, _ := c["value"].(string); strings.TrimSpace(pid) != "" {
			specProds = append(specProds, domain.ProductVariantTarget{ProductID: pid, VariantMode: vm, VariantIDs: vids})
		}
		if rawPids, ok := c["productIds"].([]any); ok {
			for _, r := range rawPids {
				if s, ok := r.(string); ok && strings.TrimSpace(s) != "" {
					specProds = append(specProds, domain.ProductVariantTarget{ProductID: s, VariantMode: vm, VariantIDs: vids})
				}
			}
		}
	}
	return specProds
}

func findPromoMinQty(p domain.Promotion) int {
	for _, c := range p.Conditions {
		if typ, _ := c["type"].(string); typ == "MIN_QUANTITY" {
			return asInt(c["value"])
		}
	}
	return 0
}

func promotionConditionsMet(p domain.Promotion, eligibleItems, allItems []domain.CartCheckItem, cartNetTotal float64) bool {
	eligibleQty := 0
	for _, it := range eligibleItems {
		eligibleQty += it.Quantity
	}
	specProds := extractPromoSpecificProductTargets(p)
	if len(specProds) > 0 && !checkVariantTargets(eligibleItems, specProds) {
		return false
	}
	for _, c := range p.Conditions {
		typ, _ := c["type"].(string)
		switch typ {
		case "MIN_QUANTITY":
			req := asInt(c["value"])
			if req > 0 && eligibleQty < req {
				return false
			}
		case "MIN_ORDER_AMOUNT", "MIN_AMOUNT":
			req := asFloat(c["value"])
			if req > 0 && cartNetTotal < req {
				return false
			}
		case "CATEGORY":
			cat, _ := c["value"].(string)
			if cat != "" && len(filterByCategories(allItems, []string{cat})) == 0 {
				return false
			}
		}
	}
	return true
}

func extractPromoAction(p domain.Promotion) (string, float64, float64) {
	actType := strings.ToUpper(strings.TrimSpace(p.Type))
	if len(p.Actions) == 0 {
		return actType, 0, 0
	}
	a := p.Actions[0]
	if rawType, _ := a["type"].(string); strings.TrimSpace(rawType) != "" {
		actType = strings.ToUpper(strings.TrimSpace(rawType))
	}
	return actType, asFloat(a["value"]), asFloat(a["maxDiscount"])
}

func (s *MarketingService) enrichCartCheckItems(ctx context.Context, items []domain.CartCheckItem) []domain.CartCheckItem {
	if s.catalogRepo == nil || len(items) == 0 {
		return items
	}
	var missing []string
	seen := make(map[string]struct{}, len(items))
	for _, it := range items {
		if it.Category != "" && it.Brand != "" {
			continue
		}
		pid := cartItemProductID(it)
		if pid == "" {
			continue
		}
		if _, ok := seen[pid]; !ok {
			seen[pid] = struct{}{}
			missing = append(missing, pid)
		}
	}
	if len(missing) == 0 {
		return items
	}
	prods, err := s.catalogRepo.FindProductsByRefs(ctx, missing, false)
	if err != nil {
		return items
	}
	meta := make(map[string]domain.Product, len(prods))
	for _, p := range prods {
		meta[p.ID] = p
	}
	out := make([]domain.CartCheckItem, len(items))
	copy(out, items)
	for i := range out {
		if prod, ok := meta[cartItemProductID(out[i])]; ok {
			if out[i].Category == "" {
				out[i].Category = prod.Category
			}
			if out[i].Brand == "" {
				out[i].Brand = prod.Brand
			}
		}
	}
	return out
}

func asInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	default:
		return 0
	}
}

func asFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	default:
		return 0
	}
}

func checkVariantTargets(items []domain.CartCheckItem, targets []domain.ProductVariantTarget) bool {
	if len(targets) == 0 {
		return true
	}
	for _, t := range targets {
		for _, it := range items {
			pid := it.ProductID
			if pid == "" {
				pid = it.ItemID
			}
			if pid != t.ProductID {
				continue
			}
			if t.VariantMode == "" || t.VariantMode == "ALL_VARIANTS" {
				return true
			}
			if t.VariantMode == "SPECIFIC_VARIANTS" && containsStr(t.VariantIDs, it.VariantID) {
				return true
			}
		}
	}
	return false
}

func filterVariantTargets(items []domain.CartCheckItem, targets []domain.ProductVariantTarget) []domain.CartCheckItem {
	var out []domain.CartCheckItem
	for _, it := range items {
		pid := it.ProductID
		if pid == "" {
			pid = it.ItemID
		}
		for _, t := range targets {
			if t.ProductID != pid {
				continue
			}
			if t.VariantMode == "" || t.VariantMode == "ALL_VARIANTS" || containsStr(t.VariantIDs, it.VariantID) {
				out = append(out, it)
				break
			}
		}
	}
	return out
}

func cartItemProductID(it domain.CartCheckItem) string {
	if it.ProductID != "" {
		return it.ProductID
	}
	return it.ItemID
}

func filterByProdIDs(items []domain.CartCheckItem, ids []string) []domain.CartCheckItem {
	var out []domain.CartCheckItem
	for _, it := range items {
		if containsStr(ids, cartItemProductID(it)) {
			out = append(out, it)
		}
	}
	return out
}

func excludeByProdIDs(items []domain.CartCheckItem, excluded []string) []domain.CartCheckItem {
	var out []domain.CartCheckItem
	for _, it := range items {
		if !containsStr(excluded, cartItemProductID(it)) {
			out = append(out, it)
		}
	}
	return out
}

func filterByCategories(items []domain.CartCheckItem, cats []string) []domain.CartCheckItem {
	var out []domain.CartCheckItem
	for _, it := range items {
		if it.Category != "" && containsStr(cats, it.Category) {
			out = append(out, it)
		}
	}
	return out
}

func filterByBrands(items []domain.CartCheckItem, brands []string) []domain.CartCheckItem {
	var out []domain.CartCheckItem
	for _, it := range items {
		if it.Brand != "" && containsStr(brands, it.Brand) {
			out = append(out, it)
		}
	}
	return out
}

func sumCartCheckItemsGross(items []domain.CartCheckItem) float64 {
	total := 0.0
	for _, it := range items {
		total += it.Price * float64(it.Quantity)
	}
	return round2(total)
}

func sumCartCheckItemsDiscounts(items []domain.CartCheckItem) float64 {
	total := 0.0
	for _, it := range items {
		total += math.Max(0, it.Discount)
	}
	return round2(total)
}

func sumCartCheckItemsNet(items []domain.CartCheckItem) float64 {
	total := 0.0
	for _, it := range items {
		gross := it.Price * float64(it.Quantity)
		total += math.Max(0, gross-it.Discount)
	}
	return round2(total)
}

func parseISOOrDate(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func containsStr(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), strings.TrimSpace(target)) {
			return true
		}
	}
	return false
}

func endOfDayUTC(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 999000000, time.UTC)
}
