package handler

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"server/internal/apperror"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/middleware"
	"server/internal/repository"
	"server/internal/response"
	"server/internal/service"
)

// bindPatchAndStruct unmarshals JSON or FormData `data` once into both a key-presence patch map and a typed struct.
func bindPatchAndStruct(c *gin.Context, patch *map[string]any, dst any) error {
	if err := httputil.BindPayload(c, patch); err != nil {
		return err
	}
	raw, err := json.Marshal(*patch)
	if err != nil {
		return apperror.BadRequest("Invalid request payload")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return apperror.BadRequest("Invalid field values in request payload")
	}
	return nil
}

// ERPOrderHandler exposes ERP order listing, editing, tracking, exchange history, and customer risk evaluation.
type ERPOrderHandler struct {
	svc *service.OrderService
}

// NewERPOrderHandler creates an ERPOrderHandler.
func NewERPOrderHandler(svc *service.OrderService) *ERPOrderHandler {
	return &ERPOrderHandler{svc: svc}
}

func (h *ERPOrderHandler) ListOrders(c *gin.Context) {
	pg := httputil.ParsePagination(c, 20, 500)
	res, err := h.svc.ListOrders(c.Request.Context(), repository.OrderFilter{
		Page:          pg.Page,
		Size:          pg.Size,
		StartDate:     strings.TrimSpace(c.Query("startDate")),
		EndDate:       strings.TrimSpace(c.Query("endDate")),
		Status:        strings.TrimSpace(c.Query("status")),
		PaymentStatus: strings.TrimSpace(c.Query("payment")),
		OrderID:       strings.TrimSpace(c.Query("search")),
		From:          strings.TrimSpace(c.Query("from")),
		StockID:       strings.TrimSpace(c.Query("stockId")),
		PaymentMethod: strings.TrimSpace(c.Query("paymentMethod")),
	})
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"dataList": res.DataList,
		"total":    res.Total,
	})
}

func (h *ERPOrderHandler) CreateOrder(c *gin.Context) {
	var o domain.Order
	if err := httputil.BindPayload(c, &o); err != nil {
		response.HandleError(c, err)
		return
	}
	claims := middleware.GetClaims(c)
	var actorID uint64
	var actorRef string
	if claims != nil {
		actorID = claims.UserID
		actorRef = claims.UserRef
	}
	if _, err := h.svc.CreateOrder(c.Request.Context(), o, actorID, actorRef); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, "Order Created Successfully")
}

func (h *ERPOrderHandler) GetOrder(c *gin.Context) {
	o, err := h.svc.GetOrder(c.Request.Context(), c.Param("orderId"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, o)
}

func (h *ERPOrderHandler) UpdateOrder(c *gin.Context) {
	var payload service.UpdateOrderPayload
	if err := httputil.BindPayload(c, &payload); err != nil {
		response.HandleError(c, err)
		return
	}
	if strings.TrimSpace(payload.PaymentStatus) == "" || strings.TrimSpace(payload.Status) == "" {
		response.HandleError(c, apperror.BadRequest("Missing required fields"))
		return
	}
	if err := h.svc.UpdateOrder(c.Request.Context(), c.Param("orderId"), payload); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Order updated successfully"})
}

func (h *ERPOrderHandler) UpdateOrderCustomer(c *gin.Context) {
	var body struct {
		Customer *domain.Customer `json:"customer"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if body.Customer == nil {
		response.HandleError(c, apperror.BadRequest("Customer data is required"))
		return
	}
	if err := h.svc.UpdateOrder(c.Request.Context(), c.Param("orderId"), service.UpdateOrderPayload{Customer: body.Customer}); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Order customer info updated successfully"})
}

func (h *ERPOrderHandler) UpdateOrderItems(c *gin.Context) {
	var body struct {
		Items       []domain.OrderItem `json:"items"`
		Total       *float64           `json:"total"`
		Discount    *float64           `json:"discount"`
		ShippingFee *float64           `json:"shippingFee"`
		Fee         *float64           `json:"fee"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if body.Items == nil {
		response.HandleError(c, apperror.BadRequest("Items array is required"))
		return
	}
	if err := h.svc.UpdateOrder(c.Request.Context(), c.Param("orderId"), service.UpdateOrderPayload{
		Items:       body.Items,
		Total:       body.Total,
		Discount:    body.Discount,
		ShippingFee: body.ShippingFee,
		Fee:         body.Fee,
	}); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Order items updated successfully"})
}

func (h *ERPOrderHandler) GetOrderTracking(c *gin.Context) {
	orderID := strings.TrimSpace(c.Param("orderId"))
	if orderID == "" {
		response.HandleError(c, apperror.BadRequest("Order ID is required"))
		return
	}
	order, err := h.svc.GetOrder(c.Request.Context(), orderID)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	if strings.TrimSpace(order.TrackingNumber) == "" {
		response.JSON(c, http.StatusOK, gin.H{
			"message": "No tracking number available for this order",
			"data":    []any{},
		})
		return
	}
	events, err := h.svc.GetDomexTracking(c.Request.Context(), order.TrackingNumber)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	courier := order.Courier
	if courier == "" {
		courier = "Domex"
	}
	response.JSON(c, http.StatusOK, gin.H{
		"data": gin.H{
			"trackingNumber": order.TrackingNumber,
			"courier":        courier,
			"history":        events,
		},
	})
}

func (h *ERPOrderHandler) UpdateOrderTracking(c *gin.Context) {
	var body service.UpdateOrderPayload
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if err := h.svc.UpdateOrder(c.Request.Context(), c.Param("orderId"), body); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Order tracking info updated successfully"})
}

func (h *ERPOrderHandler) ListOrderExchanges(c *gin.Context) {
	list, err := h.svc.GetExchangesByOrder(c.Request.Context(), c.Param("orderId"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPOrderHandler) CustomerRiskHistoryGet(c *gin.Context) {
	res, err := h.svc.EvaluateCustomerRisk(
		c.Request.Context(),
		c.Query("phone"),
		c.Query("email"),
		c.Query("name"),
		c.Query("address"),
	)
	if err != nil {
		response.JSON(c, http.StatusOK, defaultLowRiskResponse())
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPOrderHandler) CustomerRiskHistoryPost(c *gin.Context) {
	var body struct {
		Phone   string `json:"phone"`
		Email   string `json:"email"`
		Name    string `json:"name"`
		Address string `json:"address"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.JSON(c, http.StatusOK, defaultLowRiskResponse())
		return
	}
	res, err := h.svc.EvaluateCustomerRisk(c.Request.Context(), body.Phone, body.Email, body.Name, body.Address)
	if err != nil {
		response.JSON(c, http.StatusOK, defaultLowRiskResponse())
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func defaultLowRiskResponse() gin.H {
	return gin.H{
		"score":            0,
		"riskLevel":        "LOW",
		"riskStatus":       "LOW",
		"isBlacklisted":    false,
		"blacklistReason":  "",
		"totalOrders":      0,
		"successfulOrders": 0,
		"refusedCodCount":  0,
		"exchangeCount":    0,
		"returnedOrders":   0,
		"pendingCodCount":  0,
		"addressMatch":     false,
		"matchedFields": gin.H{
			"phoneMatch":   false,
			"emailMatch":   false,
			"nameMatch":    false,
			"addressMatch": false,
		},
	}
}
