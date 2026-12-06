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

// orderActorFromContext extracts a typed OrderActor from JWT auth claims on the request.
func orderActorFromContext(c *gin.Context) domain.OrderActor {
	claims := middleware.GetClaims(c)
	if claims == nil {
		return domain.OrderActor{}
	}
	name := strings.TrimSpace(claims.Username)
	if name == "" {
		name = strings.TrimSpace(claims.Email)
	}
	return domain.OrderActor{
		UserID: claims.UserID,
		Ref:    claims.UserRef,
		Name:   name,
		Role:   claims.Role,
	}
}

func (h *ERPOrderHandler) CreateOrder(c *gin.Context) {
	var o domain.Order
	if err := httputil.BindPayload(c, &o); err != nil {
		response.HandleError(c, err)
		return
	}
	if _, err := h.svc.CreateOrder(c.Request.Context(), o, orderActorFromContext(c)); err != nil {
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
	if err := h.svc.UpdateOrder(c.Request.Context(), c.Param("orderId"), payload, orderActorFromContext(c)); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Order updated successfully"})
}

func (h *ERPOrderHandler) UpdateOrderCustomer(c *gin.Context) {
	var body struct {
		Customer             *domain.Customer `json:"customer"`
		DeliveryInstructions *string          `json:"deliveryInstructions"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if body.Customer == nil && body.DeliveryInstructions == nil {
		response.HandleError(c, apperror.BadRequest("Customer data is required"))
		return
	}
	updated, err := h.svc.UpdateOrderCustomer(c.Request.Context(), c.Param("orderId"), body.Customer, body.DeliveryInstructions, orderActorFromContext(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Order customer info updated successfully", "order": updated})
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
	updated, err := h.svc.UpdateOrderItems(c.Request.Context(), c.Param("orderId"), body.Items, body.ShippingFee, body.Discount, orderActorFromContext(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Order items updated successfully", "order": updated})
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
	if err := h.svc.UpdateOrder(c.Request.Context(), c.Param("orderId"), body, orderActorFromContext(c)); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Order tracking info updated successfully"})
}

// ==================== Explicit Order Lifecycle Endpoints ====================

func (h *ERPOrderHandler) ConfirmOrder(c *gin.Context) {
	var req service.ConfirmOrderInput
	_ = httputil.BindPayload(c, &req)
	updated, err := h.svc.ConfirmOrder(c.Request.Context(), c.Param("orderId"), req, orderActorFromContext(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Order confirmed for processing", "order": updated})
}

func (h *ERPOrderHandler) ShipOrder(c *gin.Context) {
	var req service.ShipOrderInput
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	updated, err := h.svc.ShipOrder(c.Request.Context(), c.Param("orderId"), req, orderActorFromContext(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Order dispatched & marked Shipped", "order": updated})
}

func (h *ERPOrderHandler) DeliverOrder(c *gin.Context) {
	var req service.DeliverOrderInput
	_ = httputil.BindPayload(c, &req)
	updated, err := h.svc.DeliverOrder(c.Request.Context(), c.Param("orderId"), req, orderActorFromContext(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Order marked Delivered", "order": updated})
}

func (h *ERPOrderHandler) CompleteOrder(c *gin.Context) {
	var req service.CompleteOrderInput
	_ = httputil.BindPayload(c, &req)
	updated, err := h.svc.CompleteOrder(c.Request.Context(), c.Param("orderId"), req, orderActorFromContext(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Order marked Completed", "order": updated})
}

func (h *ERPOrderHandler) RecordPayment(c *gin.Context) {
	var req service.RecordPaymentRequest
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	updated, err := h.svc.RecordPayment(c.Request.Context(), c.Param("orderId"), req, orderActorFromContext(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Payment recorded successfully", "order": updated})
}

func (h *ERPOrderHandler) CancelOrder(c *gin.Context) {
	var req service.CancelOrderRequest
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	updated, cn, err := h.svc.CancelOrder(c.Request.Context(), c.Param("orderId"), req, orderActorFromContext(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"success":    true,
		"message":    "Order cancelled successfully",
		"order":      updated,
		"creditNote": cn,
	})
}

func (h *ERPOrderHandler) ProcessReturn(c *gin.Context) {
	var req service.ProcessReturnRequest
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	updated, ret, cn, err := h.svc.ProcessReturn(c.Request.Context(), c.Param("orderId"), req, orderActorFromContext(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"success":    true,
		"message":    "Return processed successfully",
		"order":      updated,
		"return":     ret,
		"creditNote": cn,
	})
}

func (h *ERPOrderHandler) ProcessExchange(c *gin.Context) {
	var req service.ProcessOrderExchangeRequest
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	updated, ex, cn, err := h.svc.ProcessOrderExchange(c.Request.Context(), c.Param("orderId"), req, orderActorFromContext(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"success":    true,
		"message":    "Exchange processed successfully",
		"order":      updated,
		"exchange":   ex,
		"creditNote": cn,
	})
}

func (h *ERPOrderHandler) ListOrderReturns(c *gin.Context) {
	list, err := h.svc.ListOrderReturns(c.Request.Context(), c.Param("orderId"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPOrderHandler) ListOrderCreditNotes(c *gin.Context) {
	list, err := h.svc.ListOrderCreditNotes(c.Request.Context(), c.Param("orderId"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPOrderHandler) GetReturnableSummary(c *gin.Context) {
	res, err := h.svc.GetReturnableSummary(c.Request.Context(), c.Param("orderId"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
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
