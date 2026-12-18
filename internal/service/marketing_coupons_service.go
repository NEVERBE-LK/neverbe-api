package service

import (
	"bytes"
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
	"server/internal/repository"
	"server/internal/storage"
	"strings"
	"time"
)

// MaxPromotionDescriptionLength caps promotion descriptions so cards and banners stay scannable.
const MaxPromotionDescriptionLength = 200

// MarketingService handles Combos, Coupons, and Promotions across ERP & Web storefronts.
type MarketingService struct {
	repo        *repository.MarketingRepository
	catalogRepo *repository.CatalogRepository
	r2          *storage.R2Client

	combosPageCache *ttlCache[string, map[string]any]
	combosCache     *ttlCache[string, []domain.ComboProduct]
	comboCache      *ttlCache[string, *domain.ComboProduct]
	couponsCache    *ttlCache[string, []domain.Coupon]
	promosCache     *ttlCache[string, []domain.Promotion]
}

// NewMarketingService creates a MarketingService.
func NewMarketingService(repo *repository.MarketingRepository, catalogRepo *repository.CatalogRepository, r2 *storage.R2Client) *MarketingService {
	return &MarketingService{
		repo:            repo,
		catalogRepo:     catalogRepo,
		r2:              r2,
		combosPageCache: newTTLCache[string, map[string]any](0),
		combosCache:     newTTLCache[string, []domain.ComboProduct](0),
		comboCache:      newTTLCache[string, *domain.ComboProduct](0),
		couponsCache:    newTTLCache[string, []domain.Coupon](0),
		promosCache:     newTTLCache[string, []domain.Promotion](0),
	}
}

// SetCacheTTL configures in-memory read cache TTLs for active promotions, combos, and coupons (0 disables caching).
func (s *MarketingService) SetCacheTTL(ttl time.Duration) {
	if s.combosPageCache == nil {
		return
	}
	s.combosPageCache.SetTTL(ttl)
	s.combosCache.SetTTL(ttl)
	s.comboCache.SetTTL(ttl)
	s.couponsCache.SetTTL(ttl)
	s.promosCache.SetTTL(ttl)
}

// InvalidateCache clears cached combos, coupons, and promotions after mutations.
func (s *MarketingService) InvalidateCache() {
	if s.combosPageCache == nil {
		return
	}
	s.combosPageCache.InvalidateAll()
	s.combosCache.InvalidateAll()
	s.comboCache.InvalidateAll()
	s.couponsCache.InvalidateAll()
	s.promosCache.InvalidateAll()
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
	load := func(ctx context.Context) (map[string]any, error) {
		list, total, err := s.repo.ListCombos(ctx, page, size, activeOnly)
		if err != nil {
			return nil, apperror.Internal("Failed to load combos", err)
		}
		sz := size
		if sz <= 0 {
			sz = 20
		}
		totalPages := (total + sz - 1) / sz
		return map[string]any{
			"dataList":   list,
			"rowCount":   total,
			"total":      total,
			"totalPages": totalPages,
		}, nil
	}
	if !activeOnly {
		return load(ctx)
	}
	return s.combosPageCache.GetOrLoad(ctx, fmt.Sprintf("p=%d|s=%d", page, size), load)
}

func (s *MarketingService) ListActiveCombos(ctx context.Context) ([]domain.ComboProduct, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	return s.combosCache.GetOrLoad(ctx, "active_combos", func(ctx context.Context) ([]domain.ComboProduct, error) {
		list, _, err := s.repo.ListCombos(ctx, 1, 100, true)
		if err != nil {
			return nil, apperror.Internal("Failed to load active combos", err)
		}
		return list, nil
	})
}

func (s *MarketingService) GetCombo(ctx context.Context, id string) (*domain.ComboProduct, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	return s.comboCache.GetOrLoad(ctx, id, func(ctx context.Context) (*domain.ComboProduct, error) {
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
	})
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
	s.InvalidateCache()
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
	s.InvalidateCache()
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
	s.InvalidateCache()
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
	return s.couponsCache.GetOrLoad(ctx, "active_coupons", func(ctx context.Context) ([]domain.Coupon, error) {
		list, _, err := s.repo.ListCoupons(ctx, 1, 100, "", "", true)
		if err != nil {
			return nil, apperror.Internal("Failed to load active coupons", err)
		}
		return list, nil
	})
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
	s.InvalidateCache()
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
	s.InvalidateCache()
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
	s.InvalidateCache()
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

	chkUser := strings.TrimSpace(userID)
	if strings.EqualFold(chkUser, "guest") {
		chkUser = ""
	}
	if coupon.PerUserLimit != nil && *coupon.PerUserLimit > 0 {
		cnt, err := s.repo.CountCouponUsageForCustomer(ctx, coupon.ID, chkUser, email, phone)
		if err == nil && cnt >= *coupon.PerUserLimit {
			return domain.CouponValidationResult{Valid: false, Message: "You have already used this coupon"}, nil
		}
	}

	if coupon.FirstOrderOnly && (chkUser != "" || strings.TrimSpace(email) != "" || strings.TrimSpace(phone) != "") {
		hasPrior, err := s.repo.HasPriorOrder(ctx, chkUser, email, phone)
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
