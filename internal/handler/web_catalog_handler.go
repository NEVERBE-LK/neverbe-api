package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/response"
	"server/internal/service"
)

// WebCatalogHandler exposes public storefront catalog, brands, categories, sizes, and stock endpoints.
type WebCatalogHandler struct {
	svc *service.CatalogService
}

// NewWebCatalogHandler creates a WebCatalogHandler backed by CatalogService.
func NewWebCatalogHandler(svc *service.CatalogService) *WebCatalogHandler {
	return &WebCatalogHandler{svc: svc}
}

func (h *WebCatalogHandler) ListProducts(c *gin.Context) {
	f := parseWebProductFilter(c, 20, false, false)
	res, err := h.svc.ListWebProducts(c.Request.Context(), f)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *WebCatalogHandler) ListNewArrivals(c *gin.Context) {
	f := parseWebProductFilter(c, 24, true, false)
	res, err := h.svc.ListWebProducts(c.Request.Context(), f)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *WebCatalogHandler) ListDeals(c *gin.Context) {
	f := parseWebProductFilter(c, 20, false, true)
	res, err := h.svc.ListWebProducts(c.Request.Context(), f)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *WebCatalogHandler) ListHotProducts(c *gin.Context) {
	res, err := h.svc.GetWebHotProducts(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *WebCatalogHandler) SearchProducts(c *gin.Context) {
	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		response.JSON(c, http.StatusOK, gin.H{"hits": []any{}, "nbHits": 0})
		return
	}
	page, _ := strconv.Atoi(c.Query("page"))
	if page <= 0 {
		page = 1
	}
	size, _ := strconv.Atoi(c.Query("hitsPerPage"))
	if size <= 0 {
		size = 40
	}

	res, err := h.svc.ListWebProducts(c.Request.Context(), domain.ProductFilter{
		Page:   page,
		Size:   size,
		Search: q,
	})
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"hits":   res.DataList,
		"nbHits": res.Total,
	})
}

func (h *WebCatalogHandler) GetProduct(c *gin.Context) {
	p, err := h.svc.GetWebProductByID(c.Request.Context(), c.Param("itemId"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, p)
}

func (h *WebCatalogHandler) GetSimilarProducts(c *gin.Context) {
	limit, _ := strconv.Atoi(c.Query("size"))
	list, err := h.svc.GetWebSimilarProducts(c.Request.Context(), c.Param("itemId"), limit)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"dataList": list})
}

func (h *WebCatalogHandler) ListBrands(c *gin.Context) {
	list, err := h.svc.GetActiveBrands(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *WebCatalogHandler) BrandDropdown(c *gin.Context) {
	list, err := h.svc.GetBrandDropdown(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *WebCatalogHandler) FeaturedCategories(c *gin.Context) {
	list, err := h.svc.GetFeaturedCategories(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *WebCatalogHandler) CategoryDropdown(c *gin.Context) {
	list, err := h.svc.GetCategoryDropdown(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *WebCatalogHandler) SizeDropdown(c *gin.Context) {
	list, err := h.svc.GetSizeDropdown(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *WebCatalogHandler) GetInventoryStock(c *gin.Context) {
	productID := strings.TrimSpace(c.Query("productId"))
	variantID := strings.TrimSpace(c.Query("variantId"))
	size := strings.TrimSpace(c.Query("size"))
	if productID == "" || variantID == "" || size == "" {
		response.Error(c, http.StatusBadRequest, "Missing parameters", nil)
		return
	}
	qty, err := h.svc.GetWebStock(c.Request.Context(), productID, variantID, size)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"productId": productID,
		"variantId": variantID,
		"size":      size,
		"quantity":  qty,
	})
}

func (h *WebCatalogHandler) GetBatchInventoryStock(c *gin.Context) {
	productID := strings.TrimSpace(c.Query("productId"))
	variantID := strings.TrimSpace(c.Query("variantId"))
	sizesRaw := strings.TrimSpace(c.Query("sizes"))
	if productID == "" || variantID == "" || sizesRaw == "" {
		response.Error(c, http.StatusBadRequest, "Missing parameters (productId, variantId, sizes)", nil)
		return
	}
	sizes := splitNonEmptyCSV(sizesRaw)
	stockMap, err := h.svc.GetWebBatchStock(c.Request.Context(), productID, variantID, sizes)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"productId": productID,
		"variantId": variantID,
		"stock":     stockMap,
	})
}

func parseWebProductFilter(c *gin.Context, defaultSize int, onlyNew, onlyDeals bool) domain.ProductFilter {
	pg := httputil.ParsePagination(c, defaultSize, 200)
	var sizes []string
	if raw := strings.TrimSpace(c.Query("sizes")); raw != "" {
		sizes = splitNonEmptyCSV(raw)
	}
	return domain.ProductFilter{
		Page:      pg.Page,
		Size:      pg.Size,
		Search:    pg.Search,
		Brand:     strings.TrimSpace(c.Query("brand")),
		Category:  strings.TrimSpace(c.Query("category")),
		InStock:   parseOptionalBool(c.Query("inStock")),
		Tags:      c.QueryArray("tag"),
		Sizes:     sizes,
		Gender:    strings.ToLower(strings.TrimSpace(c.Query("gender"))),
		OnlyNew:   onlyNew,
		OnlyDeals: onlyDeals,
	}
}

func splitNonEmptyCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}
