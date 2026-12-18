package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"server/internal/apperror"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/repository"
	"server/internal/storage"
)

// SettingsService manages ERP settings, tax config, storefront media, navigation, and shipping rules.
type SettingsService struct {
	repo        *repository.SettingsRepository
	catalogRepo *repository.CatalogRepository
	r2          *storage.R2Client

	erpSettingsCache *ttlCache[string, map[string]any]
	navCache         *ttlCache[string, domain.NavigationConfig]
	mediaCache       *ttlCache[string, []domain.StorefrontMedia]
	shippingCache    *ttlCache[string, []domain.ShippingRule]
}

// NewSettingsService creates a SettingsService.
func NewSettingsService(repo *repository.SettingsRepository, catalogRepo *repository.CatalogRepository, r2 *storage.R2Client) *SettingsService {
	return &SettingsService{
		repo:             repo,
		catalogRepo:      catalogRepo,
		r2:               r2,
		erpSettingsCache: newTTLCache[string, map[string]any](0),
		navCache:         newTTLCache[string, domain.NavigationConfig](0),
		mediaCache:       newTTLCache[string, []domain.StorefrontMedia](0),
		shippingCache:    newTTLCache[string, []domain.ShippingRule](0),
	}
}

// SetCacheTTL configures in-memory read cache TTLs for settings/navigation/media (0 disables caching).
func (s *SettingsService) SetCacheTTL(ttl time.Duration) {
	if s.erpSettingsCache == nil {
		return
	}
	s.erpSettingsCache.SetTTL(ttl)
	s.navCache.SetTTL(ttl)
	s.mediaCache.SetTTL(ttl)
	s.shippingCache.SetTTL(ttl)
}

// InvalidateCache clears cached settings, navigation, media, and shipping rules after mutations.
func (s *SettingsService) InvalidateCache() {
	if s.erpSettingsCache == nil {
		return
	}
	s.erpSettingsCache.InvalidateAll()
	s.navCache.InvalidateAll()
	s.mediaCache.InvalidateAll()
	s.shippingCache.InvalidateAll()
}

func (s *SettingsService) requireRepo() error {
	if s.repo == nil {
		return apperror.ServiceUnavailable("Database not configured")
	}
	return nil
}

// ==================== ERP Settings ====================

func (s *SettingsService) GetERPSettings(ctx context.Context) (map[string]any, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	return s.erpSettingsCache.GetOrLoad(ctx, "erp_settings", func(ctx context.Context) (map[string]any, error) {
		data, err := s.repo.GetAppSetting(ctx, "erp_settings")
		if errors.Is(err, sql.ErrNoRows) {
			return map[string]any{
				"defaultStockId": "",
				"onlineStockId":  "",
				"ecommerce":      map[string]any{"enable": false},
				"pos":            map[string]any{"enable": false},
			}, nil
		}
		if err != nil {
			return nil, apperror.Internal("Failed to load ERP settings", err)
		}
		return data, nil
	})
}

func (s *SettingsService) UpdateERPSettings(ctx context.Context, patch map[string]any) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	s.erpSettingsCache.InvalidateAll()
	existing, _ := s.GetERPSettings(ctx)
	for k, v := range patch {
		existing[k] = v
	}
	if err := s.repo.UpsertAppSetting(ctx, "erp_settings", "app_settings", existing); err != nil {
		return apperror.Internal("Failed to update ERP settings", err)
	}
	s.InvalidateCache()
	return nil
}

// ==================== Tax Settings ====================

func defaultTaxSettings() domain.TaxSettings {
	return domain.TaxSettings{
		TaxEnabled:         false,
		TaxName:            "VAT",
		TaxRate:            0,
		TaxIncludedInPrice: true,
		ApplyToShipping:    false,
	}
}

func (s *SettingsService) GetTaxSettings(ctx context.Context) (domain.TaxSettings, error) {
	if err := s.requireRepo(); err != nil {
		return domain.TaxSettings{}, err
	}
	raw, err := s.repo.GetAppSetting(ctx, "tax")
	if errors.Is(err, sql.ErrNoRows) {
		return defaultTaxSettings(), nil
	}
	if err != nil {
		return domain.TaxSettings{}, apperror.Internal("Failed to load tax settings", err)
	}
	b, _ := json.Marshal(raw)
	out := defaultTaxSettings()
	_ = json.Unmarshal(b, &out)
	out.ID = "tax"
	return out, nil
}

func (s *SettingsService) UpdateTaxSettings(ctx context.Context, patch map[string]any) (domain.TaxSettings, error) {
	current, err := s.GetTaxSettings(ctx)
	if err != nil {
		return domain.TaxSettings{}, err
	}
	bCur, _ := json.Marshal(current)
	merged := make(map[string]any)
	_ = json.Unmarshal(bCur, &merged)
	delete(merged, "id")
	for k, v := range patch {
		if k != "id" {
			merged[k] = v
		}
	}
	merged["updatedAt"] = time.Now().UTC().Format(time.RFC3339)

	if err := s.repo.UpsertAppSetting(ctx, "tax", "settings", merged); err != nil {
		return domain.TaxSettings{}, apperror.Internal("Failed to update tax settings", err)
	}
	return s.GetTaxSettings(ctx)
}

// ==================== Navigation ====================

func (s *SettingsService) GetNavigationConfig(ctx context.Context) (domain.NavigationConfig, error) {
	if err := s.requireRepo(); err != nil {
		return domain.NavigationConfig{}, err
	}
	return s.navCache.GetOrLoad(ctx, "site_navigation", func(ctx context.Context) (domain.NavigationConfig, error) {
		raw, err := s.repo.GetAppSetting(ctx, "site_navigation")
		if errors.Is(err, sql.ErrNoRows) {
			return domain.NavigationConfig{MainNav: []map[string]any{}, FooterNav: []map[string]any{}}, nil
		}
		if err != nil {
			return domain.NavigationConfig{}, apperror.Internal("Failed to load navigation config", err)
		}
		b, _ := json.Marshal(raw)
		var cfg domain.NavigationConfig
		_ = json.Unmarshal(b, &cfg)
		if cfg.MainNav == nil {
			cfg.MainNav = []map[string]any{}
		}
		if cfg.FooterNav == nil {
			cfg.FooterNav = []map[string]any{}
		}
		return cfg, nil
	})
}

func (s *SettingsService) SaveNavigationConfig(ctx context.Context, cfg domain.NavigationConfig) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	if err := s.repo.UpsertAppSetting(ctx, "site_navigation", "site_config", cfg); err != nil {
		return apperror.Internal("Failed to save navigation config", err)
	}
	s.navCache.InvalidateAll()
	return nil
}

// ==================== Media Uploads & Storefront Media ====================

// MaxStorefrontMediaBytes limits each uploaded storefront media file to 200 KB.
const MaxStorefrontMediaBytes = 200 * 1024

var nonAlnumRegexp = regexp.MustCompile(`[^a-zA-Z0-9.]`)

func (s *SettingsService) uploadImageToR2(ctx context.Context, folder string, file *httputil.UploadedFile) (string, error) {
	if s.r2 == nil {
		return "", apperror.ServiceUnavailable("Storage client is not configured")
	}
	cleanPrefix := strings.Trim(folder, "/")
	if cleanPrefix == "" {
		cleanPrefix = "website"
	}
	ct := file.ContentType
	if ct == "" {
		ct = http.DetectContentType(file.Data)
	}
	if !strings.HasPrefix(strings.ToLower(ct), "image/") {
		return "", apperror.BadRequest("Uploaded file must be a valid image")
	}
	cleanName := strings.Split(nonAlnumRegexp.ReplaceAllString(file.Filename, "_"), ".")[0]
	if cleanName == "" {
		cleanName = "media"
	}
	key := fmt.Sprintf("%s/%d_%s%s", cleanPrefix, time.Now().UnixMilli(), cleanName, safeFileExt(file.Filename))
	url, err := s.r2.Upload(ctx, key, bytes.NewReader(file.Data), ct)
	if err != nil {
		return "", apperror.Internal("Failed to upload image", err)
	}
	return url, nil
}

func (s *SettingsService) deleteR2ByURL(ctx context.Context, assetURL string) {
	if assetURL == "" || s.r2 == nil {
		return
	}
	parts := strings.SplitN(assetURL, "//", 2)
	if len(parts) == 2 {
		if slash := strings.Index(parts[1], "/"); slash >= 0 {
			_ = s.r2.Delete(ctx, parts[1][slash+1:])
		}
	}
}

var allowedMediaSlots = map[string]bool{
	"hero_slide":        true,
	"category_card":     true,
	"editorial_feature": true,
	"banner":            true,
}

func normalizeMediaSlot(slot string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(slot))
	if !allowedMediaSlots[s] {
		return "", apperror.BadRequest("Invalid media slot; expected hero_slide, category_card, editorial_feature, or banner")
	}
	return s, nil
}

func (s *SettingsService) ListStorefrontMedia(ctx context.Context, slot string, activeOnly bool) ([]domain.StorefrontMedia, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	cleanSlot := strings.ToLower(strings.TrimSpace(slot))
	if cleanSlot != "" && !allowedMediaSlots[cleanSlot] {
		return nil, apperror.BadRequest("Invalid media slot filter")
	}
	key := fmt.Sprintf("%s|%t", cleanSlot, activeOnly)
	return s.mediaCache.GetOrLoad(ctx, key, func(ctx context.Context) ([]domain.StorefrontMedia, error) {
		list, err := s.repo.ListStorefrontMedia(ctx, cleanSlot, activeOnly)
		if err != nil {
			return nil, apperror.Internal("Failed to load storefront media", err)
		}
		return list, nil
	})
}

func (s *SettingsService) CreateStorefrontMedia(ctx context.Context, input domain.StorefrontMedia, file *httputil.UploadedFile) (*domain.StorefrontMedia, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	slot, err := normalizeMediaSlot(input.Slot)
	if err != nil {
		return nil, err
	}
	input.Slot = slot
	if strings.TrimSpace(input.Title) == "" {
		return nil, apperror.BadRequest("Title is required")
	}
	if file != nil {
		if len(file.Data) > MaxStorefrontMediaBytes {
			return nil, apperror.BadRequest("Media image must not exceed 200 KB")
		}
		uploadedURL, err := s.uploadImageToR2(ctx, "website/"+slot, file)
		if err != nil {
			return nil, err
		}
		input.ImageURL = uploadedURL
		input.FileName = file.Filename
	} else if strings.TrimSpace(input.ImageURL) == "" {
		return nil, apperror.BadRequest("Image upload is required")
	}
	if strings.TrimSpace(input.AltText) == "" {
		input.AltText = input.Title
	}
	created, err := s.repo.CreateStorefrontMedia(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to save storefront media", err)
	}
	s.mediaCache.InvalidateAll()
	return created, nil
}

func (s *SettingsService) UpdateStorefrontMedia(ctx context.Context, ref string, input domain.StorefrontMedia, hasIsActive bool, file *httputil.UploadedFile) (*domain.StorefrontMedia, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	existing, err := s.repo.FindStorefrontMediaByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Storefront media item not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load storefront media item", err)
	}

	merged := *existing
	if strings.TrimSpace(input.Slot) != "" {
		slot, err := normalizeMediaSlot(input.Slot)
		if err != nil {
			return nil, err
		}
		merged.Slot = slot
	}
	if strings.TrimSpace(input.Title) != "" {
		merged.Title = strings.TrimSpace(input.Title)
	}
	merged.Eyebrow = input.Eyebrow
	merged.Subtitle = input.Subtitle
	merged.CTALabel = input.CTALabel
	merged.CTAHref = input.CTAHref
	merged.SecondaryCTALabel = input.SecondaryCTALabel
	merged.SecondaryCTAHref = input.SecondaryCTAHref
	if strings.TrimSpace(input.AltText) != "" {
		merged.AltText = strings.TrimSpace(input.AltText)
	}
	merged.SortOrder = input.SortOrder
	if hasIsActive {
		merged.IsActive = input.IsActive
	}

	var oldImageToDelete string
	if file != nil {
		if len(file.Data) > MaxStorefrontMediaBytes {
			return nil, apperror.BadRequest("Media image must not exceed 200 KB")
		}
		uploadedURL, err := s.uploadImageToR2(ctx, "website/"+merged.Slot, file)
		if err != nil {
			return nil, err
		}
		if merged.ImageURL != "" && merged.ImageURL != uploadedURL {
			oldImageToDelete = merged.ImageURL
		}
		merged.ImageURL = uploadedURL
		merged.FileName = file.Filename
	}

	updated, err := s.repo.UpdateStorefrontMedia(ctx, ref, merged)
	if err != nil {
		return nil, apperror.Internal("Failed to update storefront media item", err)
	}
	if oldImageToDelete != "" {
		s.deleteR2ByURL(ctx, oldImageToDelete)
	}
	s.mediaCache.InvalidateAll()
	return updated, nil
}

func (s *SettingsService) DeleteStorefrontMedia(ctx context.Context, ref string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	item, err := s.repo.FindStorefrontMediaByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Storefront media item not found")
	}
	if err != nil {
		return apperror.Internal("Failed to load storefront media item", err)
	}
	if err := s.repo.DeleteStorefrontMedia(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete storefront media item", err)
	}
	s.deleteR2ByURL(ctx, item.ImageURL)
	s.mediaCache.InvalidateAll()
	return nil
}

// ==================== Shipping Rules & Cost Calculation ====================

func (s *SettingsService) ListShippingRules(ctx context.Context) ([]domain.ShippingRule, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListShippingRules(ctx, false)
	if err != nil {
		return nil, apperror.Internal("Failed to load shipping rules", err)
	}
	return list, nil
}

func (s *SettingsService) CreateShippingRule(ctx context.Context, sr domain.ShippingRule) (string, error) {
	if err := s.requireRepo(); err != nil {
		return "", err
	}
	if strings.TrimSpace(sr.Name) == "" {
		return "", apperror.BadRequest("Shipping rule name is required")
	}
	if sr.MaxWeight < sr.MinWeight {
		return "", apperror.BadRequest("maxWeight must be >= minWeight")
	}
	createdRef, err := s.repo.CreateShippingRule(ctx, sr)
	if err != nil {
		return "", apperror.Internal("Failed to create shipping rule", err)
	}
	s.shippingCache.InvalidateAll()
	return createdRef, nil
}

func (s *SettingsService) UpdateShippingRule(ctx context.Context, ref string, patch map[string]any) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	existing, err := s.repo.FindShippingRuleByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Shipping rule not found")
	}
	if err != nil {
		return apperror.Internal("Failed to load shipping rule", err)
	}
	updated := *existing
	if v, ok := patch["name"].(string); ok && strings.TrimSpace(v) != "" {
		updated.Name = strings.TrimSpace(v)
	}
	if v, ok := patch["minWeight"].(float64); ok {
		updated.MinWeight = v
	}
	if v, ok := patch["maxWeight"].(float64); ok {
		updated.MaxWeight = v
	}
	if v, ok := patch["rate"].(float64); ok {
		updated.Rate = v
	}
	if v, ok := patch["isActive"].(bool); ok {
		updated.IsActive = v
	}
	if v, ok := patch["isIncremental"].(bool); ok {
		updated.IsIncremental = v
	}
	if v, ok := patch["baseWeight"].(float64); ok {
		updated.BaseWeight = &v
	}
	if v, ok := patch["perKgRate"].(float64); ok {
		updated.PerKgRate = &v
	}
	if err := s.repo.UpdateShippingRule(ctx, ref, updated); err != nil {
		return apperror.Internal("Failed to update shipping rule", err)
	}
	s.shippingCache.InvalidateAll()
	return nil
}

func (s *SettingsService) DeleteShippingRule(ctx context.Context, ref string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	if _, err := s.repo.FindShippingRuleByRef(ctx, ref); errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Shipping rule not found")
	} else if err != nil {
		return apperror.Internal("Failed to load shipping rule", err)
	}
	if err := s.repo.DeleteShippingRule(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete shipping rule", err)
	}
	s.shippingCache.InvalidateAll()
	return nil
}

func (s *SettingsService) CalculateShippingCost(ctx context.Context, items []struct {
	ItemID   string `json:"itemId"`
	Quantity int    `json:"quantity"`
}) (float64, error) {
	if len(items) == 0 {
		return 0, nil
	}
	if err := s.requireRepo(); err != nil {
		return 0, err
	}

	refs := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, it := range items {
		if it.ItemID == "" {
			continue
		}
		if _, ok := seen[it.ItemID]; !ok {
			seen[it.ItemID] = struct{}{}
			refs = append(refs, it.ItemID)
		}
	}
	weightByRef := make(map[string]float64, len(refs))
	if s.catalogRepo != nil && len(refs) > 0 {
		if products, err := s.catalogRepo.FindProductsByRefs(ctx, refs, false); err == nil {
			for _, p := range products {
				if p.Weight > 0 {
					weightByRef[p.ID] = p.Weight
				}
			}
		}
	}

	totalWeightKg := 0.0
	totalItems := 0
	for _, it := range items {
		totalItems += it.Quantity
		weightGrams := 1000.0
		if w, ok := weightByRef[it.ItemID]; ok && w > 0 {
			weightGrams = w
		}
		totalWeightKg += (weightGrams / 1000.0) * float64(it.Quantity)
	}

	return s.CalculateShippingFromWeight(ctx, totalWeightKg, totalItems)
}

// CalculateShippingFromWeight computes authoritative delivery fee using active weight rules and fallback flat rates.
func (s *SettingsService) CalculateShippingFromWeight(ctx context.Context, totalWeightKg float64, totalItems int) (float64, error) {
	if err := s.requireRepo(); err != nil {
		return 0, err
	}
	if totalItems <= 0 {
		return 0, nil
	}
	rules, err := s.shippingCache.GetOrLoad(ctx, "active_shipping_rules", func(ctx context.Context) ([]domain.ShippingRule, error) {
		return s.repo.ListShippingRules(ctx, true)
	})
	if err != nil {
		return 0, apperror.Internal("Failed to load active shipping rules", err)
	}
	return computeShippingFromRules(rules, totalWeightKg, totalItems), nil
}

// CalculateShippingWithRepo resolves active weight-based shipping fees using the shared repository rules.
func CalculateShippingWithRepo(ctx context.Context, repo *repository.SettingsRepository, totalWeightKg float64, totalItems int) (float64, error) {
	if totalItems <= 0 {
		return 0, nil
	}
	rules, err := repo.ListShippingRules(ctx, true)
	if err != nil {
		return 0, apperror.Internal("Failed to load active shipping rules", err)
	}
	return computeShippingFromRules(rules, totalWeightKg, totalItems), nil
}

func computeShippingFromRules(rules []domain.ShippingRule, totalWeightKg float64, totalItems int) float64 {
	const flatRate1 = 380.0
	const flatRate2 = 500.0
	if len(rules) == 0 {
		if totalItems == 1 {
			return flatRate1
		}
		return flatRate2
	}
	for _, r := range rules {
		if totalWeightKg >= r.MinWeight && totalWeightKg < r.MaxWeight {
			return computeRuleRate(r, totalWeightKg)
		}
	}
	ordered := append([]domain.ShippingRule(nil), rules...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].MaxWeight > ordered[j].MaxWeight })
	if totalWeightKg >= ordered[0].MaxWeight {
		return computeRuleRate(ordered[0], totalWeightKg)
	}
	if totalItems == 1 {
		return flatRate1
	}
	return flatRate2
}

func computeRuleRate(r domain.ShippingRule, totalWeightKg float64) float64 {
	if r.IsIncremental && r.BaseWeight != nil && r.PerKgRate != nil {
		extraWeight := math.Max(0, totalWeightKg-*r.BaseWeight)
		return r.Rate + math.Ceil(extraWeight)*(*r.PerKgRate)
	}
	return r.Rate
}
