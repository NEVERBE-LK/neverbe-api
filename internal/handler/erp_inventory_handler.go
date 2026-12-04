package handler

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"server/internal/apperror"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/middleware"
	"server/internal/response"
	"server/internal/service"
)

// ERPInventoryHandler exposes ERP stock inventory, supplier, PO, GRN, and stock adjustment endpoints.
type ERPInventoryHandler struct {
	svc *service.InventoryService
}

// NewERPInventoryHandler creates an ERPInventoryHandler.
func NewERPInventoryHandler(svc *service.InventoryService) *ERPInventoryHandler {
	return &ERPInventoryHandler{svc: svc}
}

func actorFromContext(c *gin.Context) (string, string) {
	claims := middleware.GetClaims(c)
	if claims == nil {
		return "", ""
	}
	name := strings.TrimSpace(claims.Username)
	if name == "" {
		name = strings.TrimSpace(claims.Email)
	}
	return claims.UserRef, name
}

// ==================== Stock Inventory ====================

func (h *ERPInventoryHandler) ListInventory(c *gin.Context) {
	pg := httputil.ParsePagination(c, 10, 500)
	res, err := h.svc.ListInventory(
		c.Request.Context(),
		pg.Page,
		pg.Size,
		strings.TrimSpace(c.Query("productId")),
		strings.TrimSpace(c.Query("variantId")),
		strings.TrimSpace(c.Query("variantSize")),
		strings.TrimSpace(c.Query("stockId")),
	)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPInventoryHandler) CheckQuantity(c *gin.Context) {
	res, err := h.svc.CheckQuantity(
		c.Request.Context(),
		strings.TrimSpace(c.Query("productId")),
		strings.TrimSpace(c.Query("variantId")),
		strings.TrimSpace(c.Query("size")),
		strings.TrimSpace(c.Query("stockId")),
	)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

type addInventoryPayload struct {
	Bulk           bool   `json:"bulk"`
	ProductID      string `json:"productId"`
	VariantID      string `json:"variantId"`
	Size           string `json:"size"`
	StockID        string `json:"stockId"`
	Quantity       *int   `json:"quantity"`
	SizeQuantities []struct {
		Size     string `json:"size"`
		Quantity int    `json:"quantity"`
	} `json:"sizeQuantities"`
}

func (h *ERPInventoryHandler) AddInventory(c *gin.Context) {
	var req addInventoryPayload
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}

	if req.Bulk {
		if strings.TrimSpace(req.ProductID) == "" || strings.TrimSpace(req.VariantID) == "" || strings.TrimSpace(req.StockID) == "" {
			response.HandleError(c, apperror.BadRequest("Product, Variant, and Stock Location are required for bulk entry"))
			return
		}
		if len(req.SizeQuantities) == 0 {
			response.HandleError(c, apperror.BadRequest("sizeQuantities array is required for bulk entry"))
			return
		}
		res := h.svc.AddBulkInventory(c.Request.Context(), req.ProductID, req.VariantID, req.StockID, req.SizeQuantities)
		response.JSON(c, http.StatusCreated, res)
		return
	}

	if strings.TrimSpace(req.ProductID) == "" || strings.TrimSpace(req.VariantID) == "" || strings.TrimSpace(req.Size) == "" || strings.TrimSpace(req.StockID) == "" {
		response.HandleError(c, apperror.BadRequest("Product, Variant, Size, and Stock Location are required"))
		return
	}
	if req.Quantity == nil || *req.Quantity < 0 {
		response.HandleError(c, apperror.BadRequest("Quantity is required and must be a non-negative integer"))
		return
	}

	item, err := h.svc.AddInventory(c.Request.Context(), req.ProductID, req.VariantID, req.Size, req.StockID, *req.Quantity)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, item)
}

func (h *ERPInventoryHandler) UpdateInventoryQuantity(c *gin.Context) {
	invID := strings.TrimSpace(c.Param("inventoryId"))
	if invID == "" {
		response.HandleError(c, apperror.BadRequest("Inventory ID is required"))
		return
	}
	var req struct {
		Quantity *int `json:"quantity"`
	}
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	if req.Quantity == nil || *req.Quantity < 0 {
		response.HandleError(c, apperror.BadRequest("Quantity is required and must be a non-negative integer"))
		return
	}
	item, err := h.svc.UpdateInventoryQuantity(c.Request.Context(), invID, *req.Quantity)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, item)
}

// ==================== Suppliers ====================

func (h *ERPInventoryHandler) ListSuppliers(c *gin.Context) {
	if c.Query("dropdown") == "true" {
		list, err := h.svc.GetSuppliersDropdown(c.Request.Context())
		if err != nil {
			response.HandleError(c, err)
			return
		}
		response.JSON(c, http.StatusOK, list)
		return
	}
	list, err := h.svc.ListSuppliers(c.Request.Context(), strings.TrimSpace(c.Query("status")), strings.TrimSpace(c.Query("search")))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPInventoryHandler) GetSupplier(c *gin.Context) {
	sup, err := h.svc.GetSupplier(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, sup)
}

func (h *ERPInventoryHandler) CreateSupplier(c *gin.Context) {
	var input domain.Supplier
	input.Status = true
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	created, err := h.svc.CreateSupplier(c.Request.Context(), input)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPInventoryHandler) UpdateSupplier(c *gin.Context) {
	var patch map[string]any
	if err := httputil.BindPayload(c, &patch); err != nil {
		response.HandleError(c, err)
		return
	}
	updated, err := h.svc.UpdateSupplier(c.Request.Context(), c.Param("id"), patch)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, updated)
}

func (h *ERPInventoryHandler) DeleteSupplier(c *gin.Context) {
	if err := h.svc.DeleteSupplier(c.Request.Context(), c.Param("id")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Supplier deleted"})
}

// ==================== Purchase Orders ====================

func (h *ERPInventoryHandler) ListPurchaseOrders(c *gin.Context) {
	pending := c.Query("pending") == "true"
	list, err := h.svc.ListPurchaseOrders(
		c.Request.Context(),
		strings.TrimSpace(c.Query("status")),
		strings.TrimSpace(c.Query("supplierId")),
		pending,
	)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPInventoryHandler) GetPurchaseOrder(c *gin.Context) {
	po, err := h.svc.GetPurchaseOrder(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, po)
}

func (h *ERPInventoryHandler) CreatePurchaseOrder(c *gin.Context) {
	var input domain.PurchaseOrder
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	actorRef, actorName := actorFromContext(c)
	created, err := h.svc.CreatePurchaseOrder(c.Request.Context(), input, actorRef, actorName)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPInventoryHandler) UpdatePurchaseOrder(c *gin.Context) {
	var input domain.PurchaseOrder
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	actorRef, actorName := actorFromContext(c)
	saved, err := h.svc.UpdatePurchaseOrder(c.Request.Context(), c.Param("id"), input, actorRef, actorName)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, saved)
}

func (h *ERPInventoryHandler) PatchPurchaseOrder(c *gin.Context) {
	var input domain.PurchaseOrder
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	if strings.TrimSpace(input.Status) == "" {
		response.HandleError(c, apperror.BadRequest("Invalid update"))
		return
	}
	actorRef, actorName := actorFromContext(c)
	saved, err := h.svc.UpdatePurchaseOrder(c.Request.Context(), c.Param("id"), input, actorRef, actorName)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, saved)
}

func (h *ERPInventoryHandler) DeletePurchaseOrder(c *gin.Context) {
	if err := h.svc.DeletePurchaseOrder(c.Request.Context(), c.Param("id")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Purchase order deleted"})
}

// ==================== GRNs ====================

func (h *ERPInventoryHandler) ListGRNs(c *gin.Context) {
	list, err := h.svc.ListGRNs(
		c.Request.Context(),
		strings.TrimSpace(c.Query("purchaseOrderId")),
		strings.TrimSpace(c.Query("status")),
	)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPInventoryHandler) GetGRN(c *gin.Context) {
	g, err := h.svc.GetGRN(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, g)
}

func (h *ERPInventoryHandler) CreateGRN(c *gin.Context) {
	var input domain.GRN
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	actorRef, actorName := actorFromContext(c)
	created, err := h.svc.CreateGRN(c.Request.Context(), input, actorRef, actorName)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPInventoryHandler) UpdateGRNStatus(c *gin.Context) {
	var req struct {
		Status string `json:"status"`
	}
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	if strings.TrimSpace(req.Status) == "" {
		response.HandleError(c, apperror.BadRequest("Invalid update"))
		return
	}
	actorRef, actorName := actorFromContext(c)
	updated, err := h.svc.UpdateGRNStatus(c.Request.Context(), c.Param("id"), req.Status, actorRef, actorName)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, updated)
}

// ==================== Inventory Adjustments ====================

func (h *ERPInventoryHandler) ListAdjustments(c *gin.Context) {
	pg := httputil.ParsePagination(c, 20, 200)
	res, err := h.svc.ListAdjustments(
		c.Request.Context(),
		pg.Page,
		pg.Size,
		pg.Search,
		strings.TrimSpace(c.Query("type")),
		strings.TrimSpace(c.Query("status")),
	)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPInventoryHandler) GetAdjustment(c *gin.Context) {
	adj, err := h.svc.GetAdjustment(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, adj)
}

func (h *ERPInventoryHandler) CreateAdjustment(c *gin.Context) {
	var input domain.InventoryAdjustment
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	actorRef, actorName := actorFromContext(c)
	created, err := h.svc.CreateAdjustment(c.Request.Context(), input, actorRef, actorName)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPInventoryHandler) UpdateAdjustmentStatus(c *gin.Context) {
	var req struct {
		Status string `json:"status"`
	}
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	status := strings.ToUpper(strings.TrimSpace(req.Status))
	switch status {
	case "DRAFT", "SUBMITTED", "APPROVED", "REJECTED", "COMPLETED":
	case "":
		response.HandleError(c, apperror.BadRequest("Status is required"))
		return
	default:
		response.HandleError(c, apperror.BadRequest("Invalid status"))
		return
	}
	actorRef, actorName := actorFromContext(c)
	if err := h.svc.UpdateAdjustmentStatus(c.Request.Context(), c.Param("id"), status, actorRef, actorName); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

func (h *ERPInventoryHandler) DeleteAdjustment(c *gin.Context) {
	if err := h.svc.DeleteAdjustment(c.Request.Context(), c.Param("id")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Adjustment deleted"})
}
