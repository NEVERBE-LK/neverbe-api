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
	"server/internal/auth"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/repository"
	"server/internal/storage"
)

// SettingsService manages ERP settings, tax config, sliders/banners, navigation, shipping rules, templates, and reviews.
type SettingsService struct {
	repo        *repository.SettingsRepository
	catalogRepo *repository.CatalogRepository
	r2          *storage.R2Client
}

// NewSettingsService creates a SettingsService.
func NewSettingsService(repo *repository.SettingsRepository, catalogRepo *repository.CatalogRepository, r2 *storage.R2Client) *SettingsService {
	return &SettingsService{repo: repo, catalogRepo: catalogRepo, r2: r2}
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
}

func (s *SettingsService) UpdateERPSettings(ctx context.Context, patch map[string]any) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	existing, _ := s.GetERPSettings(ctx)
	for k, v := range patch {
		existing[k] = v
	}
	if err := s.repo.UpsertAppSetting(ctx, "erp_settings", "app_settings", existing); err != nil {
		return apperror.Internal("Failed to update ERP settings", err)
	}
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
}

func (s *SettingsService) SaveNavigationConfig(ctx context.Context, cfg domain.NavigationConfig) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	if err := s.repo.UpsertAppSetting(ctx, "site_navigation", "site_config", cfg); err != nil {
		return apperror.Internal("Failed to save navigation config", err)
	}
	return nil
}

// ==================== Banners / Sliders ====================

var nonAlnumRegexp = regexp.MustCompile(`[^a-zA-Z0-9.]`)

func (s *SettingsService) ListBanners(ctx context.Context) ([]domain.Slider, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListSliders(ctx)
	if err != nil {
		return nil, apperror.Internal("Failed to load banners", err)
	}
	return list, nil
}

func (s *SettingsService) AddBanner(ctx context.Context, pathPrefix string, file *httputil.UploadedFile) (*domain.Slider, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if file == nil {
		return nil, apperror.BadRequest("Banner image is required")
	}
	if s.r2 == nil {
		return nil, apperror.ServiceUnavailable("Storage client is not configured")
	}

	cleanPrefix := strings.Trim(pathPrefix, "/")
	if cleanPrefix == "" {
		cleanPrefix = "sliders"
	}
	cleanName := strings.Split(nonAlnumRegexp.ReplaceAllString(file.Filename, "_"), ".")[0]
	key := fmt.Sprintf("%s/%d_%s%s", cleanPrefix, time.Now().UnixMilli(), cleanName, safeFileExt(file.Filename))
	ct := file.ContentType
	if ct == "" {
		ct = http.DetectContentType(file.Data)
	}
	url, err := s.r2.Upload(ctx, key, bytes.NewReader(file.Data), ct)
	if err != nil {
		return nil, apperror.Internal("Failed to upload banner", err)
	}

	created, err := s.repo.CreateSlider(ctx, domain.Slider{
		ID:       auth.NewRef("sld-", 8, false),
		FileName: file.Filename,
		URL:      url,
	})
	if err != nil {
		return nil, apperror.Internal("Failed to save banner", err)
	}
	return created, nil
}

func (s *SettingsService) DeleteBanner(ctx context.Context, ref string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	slider, err := s.repo.FindSliderByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Banner not found")
	}
	if err != nil {
		return apperror.Internal("Failed to load banner", err)
	}
	if err := s.repo.DeleteSlider(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete banner", err)
	}
	if slider.URL != "" && s.r2 != nil {
		parts := strings.SplitN(slider.URL, "//", 2)
		if len(parts) == 2 {
			if slash := strings.Index(parts[1], "/"); slash >= 0 {
				_ = s.r2.Delete(ctx, parts[1][slash+1:])
			}
		}
	}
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
	sr.ID = auth.NewRef("sr-", 8, false)
	if err := s.repo.CreateShippingRule(ctx, sr); err != nil {
		return "", apperror.Internal("Failed to create shipping rule", err)
	}
	return sr.ID, nil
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

	const flatRate1 = 380.0
	const flatRate2 = 500.0

	totalWeightKg := 0.0
	totalItems := 0
	for _, it := range items {
		totalItems += it.Quantity
		weightGrams := 1000.0
		if s.catalogRepo != nil && it.ItemID != "" {
			if p, err := s.catalogRepo.FindProductByRef(ctx, it.ItemID, false, false); err == nil && p.Weight > 0 {
				weightGrams = p.Weight
			}
		}
		totalWeightKg += (weightGrams / 1000.0) * float64(it.Quantity)
	}

	rules, err := s.repo.ListShippingRules(ctx, true)
	if err != nil {
		return 0, apperror.Internal("Failed to load active shipping rules", err)
	}
	if len(rules) == 0 {
		if totalItems == 0 {
			return 0, nil
		}
		if totalItems == 1 {
			return flatRate1, nil
		}
		return flatRate2, nil
	}

	for _, r := range rules {
		if totalWeightKg >= r.MinWeight && totalWeightKg < r.MaxWeight {
			return computeRuleRate(r, totalWeightKg), nil
		}
	}

	sort.Slice(rules, func(i, j int) bool { return rules[i].MaxWeight > rules[j].MaxWeight })
	if totalWeightKg >= rules[0].MaxWeight {
		return computeRuleRate(rules[0], totalWeightKg), nil
	}
	if totalItems <= 1 {
		return flatRate1, nil
	}
	return flatRate2, nil
}

func computeRuleRate(r domain.ShippingRule, totalWeightKg float64) float64 {
	if r.IsIncremental && r.BaseWeight != nil && r.PerKgRate != nil {
		extraWeight := math.Max(0, totalWeightKg-*r.BaseWeight)
		return r.Rate + math.Ceil(extraWeight)*(*r.PerKgRate)
	}
	return r.Rate
}

// ==================== Templates ====================

func (s *SettingsService) ListEmailTemplates(ctx context.Context) ([]domain.EmailTemplate, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListMailTemplates(ctx)
	if err != nil {
		return nil, apperror.Internal("Failed to load email templates", err)
	}
	return list, nil
}

func (s *SettingsService) UpdateEmailTemplate(ctx context.Context, ref, subject, html string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	existing, err := s.repo.GetMailTemplate(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Email Template not found")
	}
	if err != nil {
		return apperror.Internal("Failed to load email template", err)
	}
	if strings.TrimSpace(subject) == "" {
		subject = existing.Subject
	}
	if html == "" {
		html = existing.HTML
	}
	if err := s.repo.UpsertMailTemplate(ctx, ref, subject, html); err != nil {
		return apperror.Internal("Failed to update email template", err)
	}
	return nil
}

func (s *SettingsService) ListSMSTemplates(ctx context.Context) ([]domain.SMSTemplate, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListSMSTemplates(ctx)
	if err != nil {
		return nil, apperror.Internal("Failed to load SMS templates", err)
	}
	return list, nil
}

func (s *SettingsService) UpdateSMSTemplate(ctx context.Context, ref string, patch domain.SMSTemplate) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	existing, err := s.repo.GetSMSTemplate(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Template not found")
	}
	if err != nil {
		return apperror.Internal("Failed to load SMS template", err)
	}
	updated := *existing
	if patch.Name != "" {
		updated.Name = patch.Name
	}
	if patch.EN != "" {
		updated.EN = patch.EN
	}
	if patch.SI != "" {
		updated.SI = patch.SI
	}
	if patch.TA != "" {
		updated.TA = patch.TA
	}
	if patch.Variables != nil {
		updated.Variables = patch.Variables
	}
	if err := s.repo.UpsertSMSTemplate(ctx, updated); err != nil {
		return apperror.Internal("Failed to update SMS template", err)
	}
	return nil
}

// ==================== Reviews ====================

func (s *SettingsService) ListWebReviews(ctx context.Context, limit int, itemRef, source string) ([]domain.Review, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 10
	}
	list, err := s.repo.ListWebReviews(ctx, limit, itemRef, source)
	if err != nil {
		return nil, apperror.Internal("Failed to load reviews", err)
	}
	return list, nil
}

func (s *SettingsService) CreateWebReview(ctx context.Context, input domain.Review, files []*httputil.UploadedFile) (*domain.Review, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.UserName) == "" {
		input.UserName = "Customer"
	}
	if input.Rating < 1 || input.Rating > 5 {
		return nil, apperror.BadRequest("Rating must be between 1 and 5")
	}
	if strings.TrimSpace(input.Review) == "" {
		return nil, apperror.BadRequest("Review text is required")
	}

	ref := auth.NewRef("rev-", 10, true)
	ownerTag := input.UserID
	if ownerTag == "" {
		ownerTag = "guest"
	}

	var imgs []domain.ImageInfo
	for idx, f := range files {
		if s.r2 == nil {
			return nil, apperror.ServiceUnavailable("Storage client is not configured")
		}
		key := fmt.Sprintf("reviews/%s/%s_img%s", ownerTag, auth.NewRef("", 8, true), safeFileExt(f.Filename))
		ct := f.ContentType
		if ct == "" {
			ct = http.DetectContentType(f.Data)
		}
		u, err := s.r2.Upload(ctx, key, bytes.NewReader(f.Data), ct)
		if err != nil {
			return nil, apperror.Internal("Failed to upload review image", err)
		}
		imgs = append(imgs, domain.ImageInfo{Order: idx, URL: u, File: key})
	}

	rv, err := s.repo.CreateReview(ctx, domain.Review{
		ID:       ref,
		ItemID:   strings.TrimSpace(input.ItemID),
		UserID:   strings.TrimSpace(input.UserID),
		UserName: strings.TrimSpace(input.UserName),
		Rating:   input.Rating,
		Review:   strings.TrimSpace(input.Review),
		Images:   imgs,
		Source:   "WEB",
		Status:   "PENDING",
	})
	if err != nil {
		return nil, apperror.Internal("Failed to save review", err)
	}
	return rv, nil
}

func (s *SettingsService) UpdateReview(ctx context.Context, ref string, rating *int, text *string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	if _, err := s.repo.FindReviewByRef(ctx, ref); errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Review not found")
	} else if err != nil {
		return apperror.Internal("Failed to load review", err)
	}
	if err := s.repo.UpdateReview(ctx, ref, rating, text, ""); err != nil {
		return apperror.Internal("Failed to update review", err)
	}
	return nil
}

func (s *SettingsService) DeleteReview(ctx context.Context, ref string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	if _, err := s.repo.FindReviewByRef(ctx, ref); errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Review not found")
	} else if err != nil {
		return apperror.Internal("Failed to load review", err)
	}
	if err := s.repo.SoftDeleteReview(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete review", err)
	}
	return nil
}
