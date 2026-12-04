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

// ERPMasterHandler exposes ERP master data CRUD (brands, categories, sizes, stocks, products, variants).
type ERPMasterHandler struct {
	svc *service.CatalogService
}

// NewERPMasterHandler creates an ERPMasterHandler backed by CatalogService.
func NewERPMasterHandler(svc *service.CatalogService) *ERPMasterHandler {
	return &ERPMasterHandler{svc: svc}
}

// ==================== Brands ====================

func (h *ERPMasterHandler) ListBrands(c *gin.Context) {
	pg := httputil.ParsePagination(c, 10, 200)
	res, err := h.svc.ListBrands(c.Request.Context(), pg.Page, pg.Size, pg.Search, pg.Status)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPMasterHandler) BrandDropdown(c *gin.Context) {
	list, err := h.svc.GetBrandDropdown(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPMasterHandler) GetBrand(c *gin.Context) {
	b, err := h.svc.GetBrandByID(c.Request.Context(), c.Param("brandId"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "data": b})
}

func (h *ERPMasterHandler) CreateBrand(c *gin.Context) {
	var input domain.Brand
	input.Status = true
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	logo, err := httputil.ReadUpload(c, "logo", 10<<20)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	created, err := h.svc.CreateBrand(c.Request.Context(), input, logo)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPMasterHandler) UpdateBrand(c *gin.Context) {
	patch := make(map[string]any)
	if err := httputil.BindPayload(c, &patch); err != nil {
		response.HandleError(c, err)
		return
	}
	logo, err := httputil.ReadUpload(c, "logo", 10<<20)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	updated, err := h.svc.UpdateBrand(c.Request.Context(), c.Param("brandId"), patch, logo)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, updated)
}

func (h *ERPMasterHandler) DeleteBrand(c *gin.Context) {
	if err := h.svc.DeleteBrand(c.Request.Context(), c.Param("brandId")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

// ==================== Categories ====================

func (h *ERPMasterHandler) ListCategories(c *gin.Context) {
	pg := httputil.ParsePagination(c, 10, 200)
	res, err := h.svc.ListCategories(c.Request.Context(), pg.Page, pg.Size, pg.Search, pg.Status)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPMasterHandler) CategoryDropdown(c *gin.Context) {
	list, err := h.svc.GetCategoryDropdown(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPMasterHandler) GetCategory(c *gin.Context) {
	cat, err := h.svc.GetCategoryByID(c.Request.Context(), c.Param("categoryId"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, cat)
}

func (h *ERPMasterHandler) CreateCategory(c *gin.Context) {
	patch := make(map[string]any)
	if err := httputil.BindPayload(c, &patch); err != nil {
		response.HandleError(c, err)
		return
	}
	file, err := httputil.ReadUpload(c, "file", 10<<20)
	if err != nil {
		response.HandleError(c, err)
		return
	}

	var input domain.Category
	if v, ok := patch["name"].(string); ok {
		input.Name = v
	}
	if v, ok := patch["description"].(string); ok {
		input.Description = v
	}
	if v, ok := patch["imageUrl"].(string); ok {
		input.ImageURL = v
	}
	if v, ok := patch["isFeatured"].(bool); ok {
		input.IsFeatured = v
	}
	hasStatus := false
	if v, ok := patch["status"].(bool); ok {
		input.Status = v
		hasStatus = true
	} else if v, ok := patch["active"].(bool); ok {
		input.Status = v
		hasStatus = true
	}

	created, err := h.svc.CreateCategory(c.Request.Context(), input, hasStatus, file)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPMasterHandler) UpdateCategory(c *gin.Context) {
	patch := make(map[string]any)
	if err := httputil.BindPayload(c, &patch); err != nil {
		response.HandleError(c, err)
		return
	}
	file, err := httputil.ReadUpload(c, "file", 10<<20)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	updated, err := h.svc.UpdateCategory(c.Request.Context(), c.Param("categoryId"), patch, file)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, updated)
}

func (h *ERPMasterHandler) DeleteCategory(c *gin.Context) {
	if err := h.svc.DeleteCategory(c.Request.Context(), c.Param("categoryId")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

// ==================== Sizes ====================

func (h *ERPMasterHandler) ListSizes(c *gin.Context) {
	pg := httputil.ParsePagination(c, 10, 200)
	res, err := h.svc.ListSizes(c.Request.Context(), pg.Page, pg.Size, pg.Search, pg.Status)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPMasterHandler) SizeDropdown(c *gin.Context) {
	list, err := h.svc.GetSizeDropdown(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPMasterHandler) GetSize(c *gin.Context) {
	sz, err := h.svc.GetSizeByID(c.Request.Context(), c.Param("sizeId"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "data": sz})
}

func (h *ERPMasterHandler) CreateSize(c *gin.Context) {
	input := domain.Size{Status: true}
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	created, err := h.svc.CreateSize(c.Request.Context(), input)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPMasterHandler) UpdateSize(c *gin.Context) {
	patch := make(map[string]any)
	if err := httputil.BindPayload(c, &patch); err != nil {
		response.HandleError(c, err)
		return
	}
	updated, err := h.svc.UpdateSize(c.Request.Context(), c.Param("sizeId"), patch)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, updated)
}

func (h *ERPMasterHandler) DeleteSize(c *gin.Context) {
	if err := h.svc.DeleteSize(c.Request.Context(), c.Param("sizeId")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"id": c.Param("sizeId")})
}

// ==================== Stocks ====================

func (h *ERPMasterHandler) ListStocks(c *gin.Context) {
	pg := httputil.ParsePagination(c, 20, 200)
	res, err := h.svc.ListStocks(c.Request.Context(), pg.Page, pg.Size, pg.Search, pg.Status)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPMasterHandler) StockDropdown(c *gin.Context) {
	list, err := h.svc.GetStockDropdown(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPMasterHandler) CreateStock(c *gin.Context) {
	var raw map[string]any
	if err := httputil.BindPayload(c, &raw); err != nil {
		response.HandleError(c, err)
		return
	}
	statusVal, ok := raw["status"].(bool)
	if !ok {
		response.Error(c, http.StatusBadRequest, "Status (true/false) is required", nil)
		return
	}
	nameVal, _ := raw["name"].(string)
	addrVal, _ := raw["address"].(string)
	created, err := h.svc.CreateStock(c.Request.Context(), domain.Stock{
		Name:    nameVal,
		Address: addrVal,
		Status:  statusVal,
	})
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPMasterHandler) UpdateStock(c *gin.Context) {
	patch := make(map[string]any)
	if err := httputil.BindPayload(c, &patch); err != nil {
		response.HandleError(c, err)
		return
	}
	if len(patch) == 0 {
		response.Error(c, http.StatusBadRequest, "No valid fields provided for update", nil)
		return
	}
	if _, err := h.svc.UpdateStock(c.Request.Context(), c.Param("stockId"), patch); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Stock location updated successfully"})
}

func (h *ERPMasterHandler) DeleteStock(c *gin.Context) {
	if err := h.svc.DeleteStock(c.Request.Context(), c.Param("stockId")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Stock location deleted successfully"})
}

// ==================== Products & Variants ====================

func (h *ERPMasterHandler) ListProducts(c *gin.Context) {
	pg := httputil.ParsePagination(c, 10, 200)
	f := domain.ProductFilter{
		Page:     pg.Page,
		Size:     pg.Size,
		Search:   pg.Search,
		Brand:    strings.TrimSpace(c.Query("brand")),
		Category: strings.TrimSpace(c.Query("category")),
		Status:   parseOptionalBool(c.Query("status")),
		Listing:  parseOptionalBool(c.Query("listing")),
	}
	res, err := h.svc.ListERPProducts(c.Request.Context(), f)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPMasterHandler) GetProduct(c *gin.Context) {
	p, err := h.svc.GetERPProductByID(c.Request.Context(), c.Param("productId"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, p)
}

func (h *ERPMasterHandler) CreateProduct(c *gin.Context) {
	input := domain.Product{Listing: true, Status: true}
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	thumb, err := httputil.ReadUpload(c, "thumbnail", 15<<20)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	created, err := h.svc.CreateProduct(c.Request.Context(), input, thumb)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPMasterHandler) UpdateProduct(c *gin.Context) {
	var input domain.Product
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	thumb, err := httputil.ReadUpload(c, "thumbnail", 15<<20)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	updated, err := h.svc.UpdateProduct(c.Request.Context(), c.Param("productId"), input, thumb)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, updated)
}

func (h *ERPMasterHandler) DeleteProduct(c *gin.Context) {
	if err := h.svc.DeleteProduct(c.Request.Context(), c.Param("productId")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Product deleted successfully"})
}

func (h *ERPMasterHandler) ProductDropdown(c *gin.Context) {
	list, err := h.svc.GetProductDropdown(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPMasterHandler) PopularProducts(c *gin.Context) {
	size, _ := strconv.Atoi(c.Query("size"))
	list, err := h.svc.GetPopularProducts(c.Request.Context(), c.Query("startDate"), c.Query("endDate"), size)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPMasterHandler) AddVariant(c *gin.Context) {
	var input domain.ProductVariant
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	files, err := httputil.ReadUploads(c, "attachment", 15<<20)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	variant, err := h.svc.PrepareAddedVariant(c.Request.Context(), c.Param("productId"), input, files)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, variant)
}

func (h *ERPMasterHandler) UpdateVariant(c *gin.Context) {
	var input domain.ProductVariant
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	files, err := httputil.ReadUploads(c, "attachment", 15<<20)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	variant, err := h.svc.PrepareUpdatedVariant(c.Request.Context(), c.Param("productId"), c.Param("variantId"), input, files)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, variant)
}

func (h *ERPMasterHandler) DeleteVariant(c *gin.Context) {
	if err := h.svc.DeleteVariant(c.Request.Context(), c.Param("productId"), c.Param("variantId")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Variant deleted successfully"})
}

func (h *ERPMasterHandler) VariantsDropdown(c *gin.Context) {
	list, err := h.svc.GetVariantsDropdown(c.Request.Context(), c.Param("productId"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func parseOptionalBool(raw string) *bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "active", "1":
		b := true
		return &b
	case "false", "inactive", "0":
		b := false
		return &b
	default:
		return nil
	}
}
