package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"server/internal/apperror"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/repository"
	"server/internal/storage"
	"strings"
	"time"
)

// CatalogService handles ERP master catalog & public Web catalog business logic.
type CatalogService struct {
	repo *repository.CatalogRepository
	r2   *storage.R2Client

	brandsCache        *ttlCache[string, []domain.Brand]
	brandDropdownCache *ttlCache[string, []domain.BrandDropdownOption]
	dropdownCache      *ttlCache[string, []domain.DropdownOption]
	refCache           *ttlCache[string, string]
	refSetCache        *ttlCache[string, map[string]bool]
	webCatalogCache    *ttlCache[string, []domain.Product]
	webListCache       *ttlCache[string, domain.ProductListResult]
	webProductCache    *ttlCache[string, *domain.Product]
	webSimilarCache    *ttlCache[string, []domain.Product]
	prodDropdownCache  *ttlCache[string, []domain.ProductDropdownOption]
}

// NewCatalogService creates a CatalogService.
func NewCatalogService(repo *repository.CatalogRepository, r2 *storage.R2Client) *CatalogService {
	return &CatalogService{
		repo:               repo,
		r2:                 r2,
		brandsCache:        newTTLCache[string, []domain.Brand](0),
		brandDropdownCache: newTTLCache[string, []domain.BrandDropdownOption](0),
		dropdownCache:      newTTLCache[string, []domain.DropdownOption](0),
		refCache:           newTTLCache[string, string](0),
		refSetCache:        newTTLCache[string, map[string]bool](0),
		webCatalogCache:    newTTLCache[string, []domain.Product](0),
		webListCache:       newTTLCache[string, domain.ProductListResult](0),
		webProductCache:    newTTLCache[string, *domain.Product](0),
		webSimilarCache:    newTTLCache[string, []domain.Product](0),
		prodDropdownCache:  newTTLCache[string, []domain.ProductDropdownOption](0),
	}
}

// SetCacheTTL configures in-memory read cache TTLs for catalog reads (0 disables caching).
func (s *CatalogService) SetCacheTTL(ttl time.Duration) {
	if s.brandsCache == nil {
		return
	}
	refTTL := ttl
	if ttl > 0 && ttl < 60*time.Second {
		refTTL = 60 * time.Second
	}
	s.brandsCache.SetTTL(refTTL)
	s.brandDropdownCache.SetTTL(refTTL)
	s.dropdownCache.SetTTL(refTTL)
	s.refCache.SetTTL(refTTL)
	s.refSetCache.SetTTL(ttl)
	s.webCatalogCache.SetTTL(ttl)
	s.webListCache.SetTTL(ttl)
	s.webProductCache.SetTTL(ttl)
	s.webSimilarCache.SetTTL(ttl)
	s.prodDropdownCache.SetTTL(ttl)
}

// InvalidateCache clears all cached catalog entries after master/product/stock mutations.
func (s *CatalogService) InvalidateCache() {
	if s.brandsCache == nil {
		return
	}
	s.brandsCache.InvalidateAll()
	s.brandDropdownCache.InvalidateAll()
	s.dropdownCache.InvalidateAll()
	s.refCache.InvalidateAll()
	s.refSetCache.InvalidateAll()
	s.webCatalogCache.InvalidateAll()
	s.webListCache.InvalidateAll()
	s.webProductCache.InvalidateAll()
	s.webSimilarCache.InvalidateAll()
	s.prodDropdownCache.InvalidateAll()
}

func (s *CatalogService) requireRepo() error {
	if s.repo == nil {
		return apperror.ServiceUnavailable("Database not configured")
	}
	return nil
}

func (s *CatalogService) uploadFile(ctx context.Context, file *httputil.UploadedFile, key string) (string, error) {
	if s.r2 == nil {
		return "", apperror.ServiceUnavailable("Storage client is not configured")
	}
	ct := strings.TrimSpace(file.ContentType)
	if ct == "" {
		ct = http.DetectContentType(file.Data)
	}
	return s.r2.Upload(ctx, key, bytes.NewReader(file.Data), ct)
}

func safeFileExt(filename string) string {
	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(filename)))
	switch ext {
	case ".webp", ".avif", ".png", ".jpg", ".jpeg", ".gif":
		return ext
	default:
		return ".webp"
	}
}

func sanitizeFilename(filename string) string {
	base := filepath.Base(filename)
	base = strings.ReplaceAll(base, " ", "_")
	return base
}

// ==================== Brands ====================

func (s *CatalogService) ListBrands(ctx context.Context, page, size int, search, status string) (domain.ListResult[domain.Brand], error) {
	if err := s.requireRepo(); err != nil {
		return domain.ListResult[domain.Brand]{}, err
	}
	list, total, err := s.repo.ListBrands(ctx, page, size, search, status)
	if err != nil {
		return domain.ListResult[domain.Brand]{}, apperror.Internal("Failed to load brands", err)
	}
	return domain.ListResult[domain.Brand]{DataList: list, RowCount: total, Total: total}, nil
}

func (s *CatalogService) GetActiveBrands(ctx context.Context) ([]domain.Brand, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	return s.brandsCache.GetOrLoad(ctx, "active_brands", func(ctx context.Context) ([]domain.Brand, error) {
		list, err := s.repo.ListActiveBrands(ctx)
		if err != nil {
			return nil, apperror.Internal("Failed to load brands", err)
		}
		return list, nil
	})
}

func (s *CatalogService) GetBrandDropdown(ctx context.Context) ([]domain.BrandDropdownOption, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	return s.brandDropdownCache.GetOrLoad(ctx, "brand_dropdown", func(ctx context.Context) ([]domain.BrandDropdownOption, error) {
		list, err := s.repo.FindBrandDropdown(ctx)
		if err != nil {
			return nil, apperror.Internal("Failed to load brand dropdown", err)
		}
		return list, nil
	})
}

func (s *CatalogService) GetBrandByID(ctx context.Context, ref string) (*domain.Brand, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	b, err := s.repo.FindBrandByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Brand not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load brand", err)
	}
	return b, nil
}

func (s *CatalogService) CreateBrand(ctx context.Context, input domain.Brand) (*domain.Brand, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Name) == "" {
		return nil, apperror.BadRequest("Brand name is required")
	}
	created, err := s.repo.CreateBrand(ctx, domain.Brand{
		Name:        strings.TrimSpace(input.Name),
		Description: strings.TrimSpace(input.Description),
		Status:      input.Status,
	})
	if err != nil {
		return nil, apperror.Internal("Failed to create brand", err)
	}
	s.InvalidateCache()
	return created, nil
}

func (s *CatalogService) UpdateBrand(ctx context.Context, ref string, patch map[string]any) (*domain.Brand, error) {
	existing, err := s.GetBrandByID(ctx, ref)
	if err != nil {
		return nil, err
	}
	updated := *existing
	if v, ok := patch["name"].(string); ok && strings.TrimSpace(v) != "" {
		updated.Name = strings.TrimSpace(v)
	}
	if v, ok := patch["description"].(string); ok {
		updated.Description = strings.TrimSpace(v)
	}
	if v, ok := patch["status"].(bool); ok {
		updated.Status = v
	}
	saved, err := s.repo.UpdateBrand(ctx, ref, updated)
	if err != nil {
		return nil, apperror.Internal("Failed to update brand", err)
	}
	s.InvalidateCache()
	return saved, nil
}

func (s *CatalogService) DeleteBrand(ctx context.Context, ref string) error {
	if _, err := s.GetBrandByID(ctx, ref); err != nil {
		return err
	}
	if err := s.repo.SoftDeleteBrand(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete brand", err)
	}
	s.InvalidateCache()
	return nil
}

// ==================== Categories ====================

func (s *CatalogService) ListCategories(ctx context.Context, page, size int, search, status string) (domain.ListResult[domain.Category], error) {
	if err := s.requireRepo(); err != nil {
		return domain.ListResult[domain.Category]{}, err
	}
	list, total, err := s.repo.ListCategories(ctx, page, size, search, status)
	if err != nil {
		return domain.ListResult[domain.Category]{}, apperror.Internal("Failed to load categories", err)
	}
	return domain.ListResult[domain.Category]{DataList: list, RowCount: total, Total: total}, nil
}

func (s *CatalogService) GetCategoryDropdown(ctx context.Context) ([]domain.DropdownOption, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	return s.dropdownCache.GetOrLoad(ctx, "categories", func(ctx context.Context) ([]domain.DropdownOption, error) {
		list, err := s.repo.FindCategoryDropdown(ctx)
		if err != nil {
			return nil, apperror.Internal("Failed to load category dropdown", err)
		}
		return list, nil
	})
}

func (s *CatalogService) GetCategoryByID(ctx context.Context, ref string) (*domain.Category, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	c, err := s.repo.FindCategoryByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Category not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load category", err)
	}
	return c, nil
}

func (s *CatalogService) CreateCategory(ctx context.Context, input domain.Category, hasStatus bool) (*domain.Category, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Name) == "" {
		return nil, apperror.BadRequest("Name is required")
	}
	status := input.Status
	if !hasStatus {
		status = true
	}
	created, err := s.repo.CreateCategory(ctx, domain.Category{
		Name:        strings.TrimSpace(input.Name),
		Description: strings.TrimSpace(input.Description),
		Status:      status,
	})
	if err != nil {
		return nil, apperror.Internal("Failed to create category", err)
	}
	s.InvalidateCache()
	return created, nil
}

func (s *CatalogService) UpdateCategory(ctx context.Context, ref string, patch map[string]any) (*domain.Category, error) {
	existing, err := s.GetCategoryByID(ctx, ref)
	if err != nil {
		return nil, err
	}
	updated := *existing
	if v, ok := patch["name"].(string); ok && strings.TrimSpace(v) != "" {
		updated.Name = strings.TrimSpace(v)
	}
	if v, ok := patch["description"].(string); ok {
		updated.Description = strings.TrimSpace(v)
	}
	if v, ok := patch["status"].(bool); ok {
		updated.Status = v
	} else if v, ok := patch["active"].(bool); ok {
		updated.Status = v
	}
	saved, err := s.repo.UpdateCategory(ctx, ref, updated)
	if err != nil {
		return nil, apperror.Internal("Failed to update category", err)
	}
	s.InvalidateCache()
	return saved, nil
}

func (s *CatalogService) DeleteCategory(ctx context.Context, ref string) error {
	if _, err := s.GetCategoryByID(ctx, ref); err != nil {
		return err
	}
	if err := s.repo.SoftDeleteCategory(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete category", err)
	}
	s.InvalidateCache()
	return nil
}

// ==================== Sizes ====================

func (s *CatalogService) ListSizes(ctx context.Context, page, size int, search, status string) (domain.ListResult[domain.Size], error) {
	if err := s.requireRepo(); err != nil {
		return domain.ListResult[domain.Size]{}, err
	}
	list, total, err := s.repo.ListSizes(ctx, page, size, search, status)
	if err != nil {
		return domain.ListResult[domain.Size]{}, apperror.Internal("Failed to load sizes", err)
	}
	return domain.ListResult[domain.Size]{DataList: list, RowCount: total, Total: total}, nil
}

func (s *CatalogService) GetSizeDropdown(ctx context.Context) ([]domain.DropdownOption, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	return s.dropdownCache.GetOrLoad(ctx, "sizes", func(ctx context.Context) ([]domain.DropdownOption, error) {
		list, err := s.repo.FindSizeDropdown(ctx)
		if err != nil {
			return nil, apperror.Internal("Failed to load sizes dropdown", err)
		}
		return list, nil
	})
}

func (s *CatalogService) GetSizeByID(ctx context.Context, ref string) (*domain.Size, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	sz, err := s.repo.FindSizeByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Size not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load size", err)
	}
	return sz, nil
}

func (s *CatalogService) CreateSize(ctx context.Context, input domain.Size) (*domain.Size, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Name) == "" {
		return nil, apperror.BadRequest("Size name is required")
	}
	created, err := s.repo.CreateSize(ctx, domain.Size{
		Name:   strings.TrimSpace(input.Name),
		Status: input.Status,
	})
	if err != nil {
		return nil, apperror.Internal("Failed to create size", err)
	}
	s.InvalidateCache()
	return created, nil
}

func (s *CatalogService) UpdateSize(ctx context.Context, ref string, patch map[string]any) (*domain.Size, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	existing, err := s.repo.FindSizeByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Size not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load size", err)
	}
	updated := *existing
	if v, ok := patch["name"].(string); ok && strings.TrimSpace(v) != "" {
		updated.Name = strings.TrimSpace(v)
	}
	if v, ok := patch["status"].(bool); ok {
		updated.Status = v
	}
	saved, err := s.repo.UpdateSize(ctx, ref, updated)
	if err != nil {
		return nil, apperror.Internal("Failed to update size", err)
	}
	s.InvalidateCache()
	return saved, nil
}

func (s *CatalogService) DeleteSize(ctx context.Context, ref string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	if _, err := s.repo.FindSizeByRef(ctx, ref); errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Size not found")
	} else if err != nil {
		return apperror.Internal("Failed to load size", err)
	}
	if err := s.repo.SoftDeleteSize(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete size", err)
	}
	s.InvalidateCache()
	return nil
}

// ==================== Stocks ====================

func (s *CatalogService) ListStocks(ctx context.Context, page, size int, search, status string) (domain.ListResult[domain.Stock], error) {
	if err := s.requireRepo(); err != nil {
		return domain.ListResult[domain.Stock]{}, err
	}
	list, total, err := s.repo.ListStocks(ctx, page, size, search, status)
	if err != nil {
		return domain.ListResult[domain.Stock]{}, apperror.Internal("Failed to load stocks", err)
	}
	return domain.ListResult[domain.Stock]{DataList: list, RowCount: total, Total: total}, nil
}

func (s *CatalogService) GetStockDropdown(ctx context.Context) ([]domain.DropdownOption, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	return s.dropdownCache.GetOrLoad(ctx, "stocks", func(ctx context.Context) ([]domain.DropdownOption, error) {
		list, err := s.repo.FindStockDropdown(ctx)
		if err != nil {
			return nil, apperror.Internal("Failed to load stocks dropdown", err)
		}
		return list, nil
	})
}

func (s *CatalogService) CreateStock(ctx context.Context, input domain.Stock) (*domain.Stock, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Name) == "" {
		return nil, apperror.BadRequest("Stock location name is required")
	}
	created, err := s.repo.CreateStock(ctx, domain.Stock{
		Name:    strings.TrimSpace(input.Name),
		Address: strings.TrimSpace(input.Address),
		Tags:    input.Tags,
		Status:  input.Status,
	})
	if err != nil {
		return nil, apperror.Internal("Failed to create stock location", err)
	}
	s.InvalidateCache()
	return created, nil
}

func (s *CatalogService) UpdateStock(ctx context.Context, ref string, patch map[string]any) (*domain.Stock, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	existing, err := s.repo.FindStockByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Stock location not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load stock location", err)
	}
	updated := *existing
	if v, ok := patch["name"].(string); ok {
		if strings.TrimSpace(v) == "" {
			return nil, apperror.BadRequest("Name cannot be empty")
		}
		updated.Name = strings.TrimSpace(v)
	}
	if v, ok := patch["address"].(string); ok {
		updated.Address = strings.TrimSpace(v)
	}
	if v, ok := patch["status"].(bool); ok {
		updated.Status = v
	}
	saved, err := s.repo.UpdateStock(ctx, ref, updated)
	if err != nil {
		return nil, apperror.Internal("Failed to update stock location", err)
	}
	s.InvalidateCache()
	return saved, nil
}

func (s *CatalogService) DeleteStock(ctx context.Context, ref string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	if _, err := s.repo.FindStockByRef(ctx, ref); errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Stock location not found")
	} else if err != nil {
		return apperror.Internal("Failed to load stock location", err)
	}
	if err := s.repo.SoftDeleteStock(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete stock location", err)
	}
	s.InvalidateCache()
	return nil
}
