package handler

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"server/internal/apperror"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/middleware"
	"server/internal/repository"
	"server/internal/response"
	"server/internal/service"
)

// POSHandler exposes Point-of-Sale routes for stocks, products, inventory, cart, orders, exchanges, e-bills, and petty cash.
type POSHandler struct {
	svc *service.POSService
}

// NewPOSHandler creates a POSHandler.
func NewPOSHandler(svc *service.POSService) *POSHandler {
	return &POSHandler{svc: svc}
}

// ==================== Stocks & Catalog ====================

func (h *POSHandler) GetStocks(c *gin.Context) {
	stocks, err := h.svc.GetAvailableStocks(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, stocks)
}

func (h *POSHandler) GetProducts(c *gin.Context) {
	stockID := strings.TrimSpace(c.Query("stockId"))
	if stockID == "" {
		response.HandleError(c, apperror.BadRequest("stockId is required"))
		return
	}
	query := strings.TrimSpace(c.Query("query"))
	if query != "" {
		list, err := h.svc.SearchProductsByStock(c.Request.Context(), stockID, query)
		if err != nil {
			response.HandleError(c, err)
			return
		}
		response.JSON(c, http.StatusOK, list)
		return
	}

	page, _ := strconv.Atoi(c.Query("page"))
	if page <= 0 {
		page = 1
	}
	size, _ := strconv.Atoi(c.Query("size"))
	if size <= 0 {
		size = 20
	}
	list, err := h.svc.ListProductsByStock(c.Request.Context(), stockID, page, size)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *POSHandler) SearchProductsByImage(c *gin.Context) {
	imageBytes, stockID, limit, err := extractImageSearchPayload(c)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	if stockID == "" {
		stockID = strings.TrimSpace(c.Query("stockId"))
	}
	if stockID == "" {
		response.HandleError(c, apperror.BadRequest("stockId is required"))
		return
	}
	list, err := h.svc.SearchProductsByImage(c.Request.Context(), stockID, imageBytes, limit)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *POSHandler) GetInventory(c *gin.Context) {
	stockID := strings.TrimSpace(c.Query("stockId"))
	productID := strings.TrimSpace(c.Query("productId"))
	if stockID == "" || productID == "" {
		response.HandleError(c, apperror.BadRequest("stockId and productId are required"))
		return
	}
	variantID := strings.TrimSpace(c.Query("variantId"))
	size := strings.TrimSpace(c.Query("size"))
	if variantID != "" && size != "" {
		item, err := h.svc.GetStockInventory(c.Request.Context(), stockID, productID, variantID, size)
		if err != nil {
			response.HandleError(c, err)
			return
		}
		response.JSON(c, http.StatusOK, item)
		return
	}
	items, err := h.svc.GetProductInventoryByStock(c.Request.Context(), stockID, productID)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, items)
}

func (h *POSHandler) GetPaymentMethods(c *gin.Context) {
	methods, err := h.svc.GetPaymentMethods(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, methods)
}

func (h *POSHandler) GetActivePromotions(c *gin.Context) {
	promos, err := h.svc.GetActivePromotions(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, promos)
}

// ==================== POS Cart ====================

func (h *POSHandler) GetCart(c *gin.Context) {
	claims := middleware.GetClaims(c)
	stockID := strings.TrimSpace(c.Query("stockId"))
	if stockID == "" {
		response.HandleError(c, apperror.BadRequest("Stock ID is required"))
		return
	}
	items, err := h.svc.GetCart(c.Request.Context(), stockID, claims.UserID)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, items)
}

func (h *POSHandler) AddToCart(c *gin.Context) {
	claims := middleware.GetClaims(c)
	var item domain.POSCartItem
	if err := httputil.BindPayload(c, &item); err != nil {
		response.HandleError(c, err)
		return
	}
	if err := h.svc.AddToCart(c.Request.Context(), item, claims.UserID); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

func (h *POSHandler) UpdateCart(c *gin.Context) {
	claims := middleware.GetClaims(c)
	var item domain.POSCartItem
	if err := httputil.BindPayload(c, &item); err != nil {
		response.HandleError(c, err)
		return
	}
	if err := h.svc.UpdateCartItemQuantity(c.Request.Context(), item, item.Quantity, claims.UserID); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

type deleteCartPayload struct {
	ClearAll    bool   `json:"clearAll"`
	StockID     string `json:"stockId"`
	ItemID      string `json:"itemId"`
	VariantID   string `json:"variantId"`
	Size        string `json:"size"`
	Quantity    int    `json:"quantity"`
	IsMinusStock bool  `json:"isMinusStock"`
}

func (h *POSHandler) DeleteFromCart(c *gin.Context) {
	claims := middleware.GetClaims(c)
	var body deleteCartPayload
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if body.ClearAll {
		if strings.TrimSpace(body.StockID) == "" {
			response.HandleError(c, apperror.BadRequest("Stock ID is required to clear cart"))
			return
		}
		if err := h.svc.ClearCart(c.Request.Context(), body.StockID, claims.UserID); err != nil {
			response.HandleError(c, err)
			return
		}
		response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Cart cleared"})
		return
	}
	item := domain.POSCartItem{
		ItemID:       body.ItemID,
		VariantID:    body.VariantID,
		Size:         body.Size,
		Quantity:     body.Quantity,
		StockID:      body.StockID,
		IsMinusStock: body.IsMinusStock,
	}
	if err := h.svc.RemoveFromCart(c.Request.Context(), item, claims.UserID); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

// ==================== POS Orders ====================

func (h *POSHandler) CreateOrder(c *gin.Context) {
	claims := middleware.GetClaims(c)
	var order domain.Order
	if err := httputil.BindPayload(c, &order); err != nil {
		response.HandleError(c, err)
		return
	}
	created, err := h.svc.CreatePOSOrder(c.Request.Context(), order, claims.UserID, claims.UserRef)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"order": created})
}

func (h *POSHandler) TodayOrdersCount(c *gin.Context) {
	stockID := strings.TrimSpace(c.Query("stockId"))
	if stockID == "" {
		response.HandleError(c, apperror.BadRequest("stockId is required"))
		return
	}
	count, err := h.svc.CountTodayPOSOrders(c.Request.Context(), stockID)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"count": count})
}

func (h *POSHandler) ListOrders(c *gin.Context) {
	limit := 10
	rawLimit := strings.TrimSpace(c.Query("limit"))
	if rawLimit == "" {
		rawLimit = strings.TrimSpace(c.Query("size"))
	}
	if rawLimit != "" {
		if parsed, err := strconv.Atoi(rawLimit); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > 200 {
		limit = 200
	}

	search := strings.TrimSpace(c.Query("search"))
	if search == "" {
		search = strings.TrimSpace(c.Query("orderId"))
	}
	from := strings.TrimSpace(c.Query("from"))
	if from == "" {
		from = "Store"
	}
	startDate := strings.TrimSpace(c.Query("startDate"))
	endDate := strings.TrimSpace(c.Query("endDate"))
	if startDate == "" && endDate == "" && search == "" {
		colombo := time.FixedZone("Asia/Colombo", 5*3600+30*60)
		today := time.Now().In(colombo).Format("2006-01-02")
		startDate = today
		endDate = today
	}

	orders, err := h.svc.ListPOSOrders(c.Request.Context(), repository.OrderFilter{
		Page:      1,
		Size:      limit,
		StartDate: startDate,
		EndDate:   endDate,
		Status:    strings.TrimSpace(c.Query("status")),
		OrderID:   search,
		From:      from,
		StockID:   strings.TrimSpace(c.Query("stockId")),
	})
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, orders)
}

func (h *POSHandler) GetOrder(c *gin.Context) {
	order, err := h.svc.GetOrderByID(c.Request.Context(), c.Param("orderId"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, order)
}

// ==================== POS Exchanges ====================

func (h *POSHandler) GetExchange(c *gin.Context) {
	stockID := strings.TrimSpace(c.Query("stockId"))
	orderID := strings.TrimSpace(c.Query("orderId"))
	if c.Query("list") == "true" {
		list, err := h.svc.ListExchanges(c.Request.Context(), stockID, 50)
		if err != nil {
			response.HandleError(c, err)
			return
		}
		response.JSON(c, http.StatusOK, list)
		return
	}
	if orderID == "" {
		response.HandleError(c, apperror.BadRequest("orderId is required"))
		return
	}
	res, err := h.svc.CheckExchangeEligibility(c.Request.Context(), orderID, stockID)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *POSHandler) GetExchangeByID(c *gin.Context) {
	exID := c.Param("exchangeId")
	if c.Query("byOrderId") == "true" {
		list, err := h.svc.ListExchangesByOrder(c.Request.Context(), exID)
		if err != nil {
			response.HandleError(c, err)
			return
		}
		response.JSON(c, http.StatusOK, list)
		return
	}
	ex, err := h.svc.GetExchange(c.Request.Context(), exID)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	if ex == nil {
		response.HandleError(c, apperror.NotFound(fmt.Sprintf("Exchange %s not found", exID)))
		return
	}
	response.JSON(c, http.StatusOK, ex)
}

func (h *POSHandler) ProcessExchange(c *gin.Context) {
	var req service.ExchangeRequest
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	if strings.TrimSpace(req.OriginalOrderID) == "" {
		response.HandleError(c, apperror.BadRequest("originalOrderId is required"))
		return
	}
	if strings.TrimSpace(req.StockID) == "" {
		response.HandleError(c, apperror.BadRequest("stockId is required"))
		return
	}
	if len(req.ReturnedItems) == 0 {
		response.HandleError(c, apperror.BadRequest("At least one returned item is required"))
		return
	}
	ex, cn, err := h.svc.ProcessExchange(c.Request.Context(), req, orderActorFromContext(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"success":    true,
		"exchange":   ex,
		"creditNote": cn,
		"message":    "Exchange processed successfully",
	})
}

func (h *POSHandler) ProcessReturn(c *gin.Context) {
	var req service.ProcessReturnRequest
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	updated, ret, cn, err := h.svc.ProcessPOSReturn(c.Request.Context(), c.Param("orderId"), req, orderActorFromContext(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"success":    true,
		"message":    "POS return processed successfully",
		"order":      updated,
		"return":     ret,
		"creditNote": cn,
	})
}

func (h *POSHandler) VoidOrder(c *gin.Context) {
	var req service.CancelOrderRequest
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	updated, cn, err := h.svc.VoidPOSOrder(c.Request.Context(), c.Param("orderId"), req, orderActorFromContext(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"success":    true,
		"message":    "POS order voided successfully",
		"order":      updated,
		"creditNote": cn,
	})
}

// ==================== POS e-Bill & Petty Cash ====================

func (h *POSHandler) SendEBillSMS(c *gin.Context) {
	var req struct {
		OrderID string `json:"orderId"`
		Phone   string `json:"phone"`
	}
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	if strings.TrimSpace(req.OrderID) == "" || strings.TrimSpace(req.Phone) == "" {
		response.HandleError(c, apperror.BadRequest("Order ID and Phone number are required."))
		return
	}
	if err := h.svc.SendEBillSMS(c.Request.Context(), req.OrderID, req.Phone); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "eBill SMS sent successfully."})
}

func (h *POSHandler) ListPettyCash(c *gin.Context) {
	stockID := strings.TrimSpace(c.Query("stockId"))
	if stockID == "" {
		response.HandleError(c, apperror.BadRequest("stockId is required"))
		return
	}
	res, err := h.svc.ListPOSPettyCash(c.Request.Context(), stockID)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *POSHandler) CreatePettyCash(c *gin.Context) {
	var entry map[string]any
	if err := httputil.BindPayload(c, &entry); err != nil {
		response.HandleError(c, err)
		return
	}
	attachment, err := httputil.ReadUpload(c, "attachment", 0)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	actorRef, _ := actorFromContext(c)
	created, err := h.svc.CreatePOSPettyCash(c.Request.Context(), entry, attachment, actorRef)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *POSHandler) GetPettyCashCategories(c *gin.Context) {
	cats, err := h.svc.GetPettyCashCategories(c.Request.Context(), strings.TrimSpace(c.Query("type")))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, cats)
}
