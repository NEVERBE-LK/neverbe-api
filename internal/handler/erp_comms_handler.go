package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"server/internal/apperror"
	"server/internal/httputil"
	"server/internal/response"
	"server/internal/service"
)

// ERPCommsHandler exposes ERP communication logs, manual SMS/Email notifications, and alert subscription endpoints.
type ERPCommsHandler struct {
	svc *service.WebCheckoutService
}

// NewERPCommsHandler creates an ERPCommsHandler.
func NewERPCommsHandler(svc *service.WebCheckoutService) *ERPCommsHandler {
	return &ERPCommsHandler{svc: svc}
}

func (h *ERPCommsHandler) ListCommunications(c *gin.Context) {
	page, _ := strconv.Atoi(c.Query("page"))
	if page <= 0 {
		page = 1
	}
	size, _ := strconv.Atoi(c.Query("pageSize"))
	if size <= 0 {
		size, _ = strconv.Atoi(c.Query("limit"))
	}
	if size <= 0 {
		size = 20
	}
	search := strings.TrimSpace(c.Query("search"))
	logs, total, err := h.svc.ListAllCommunications(c.Request.Context(), page, size, search)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"success": true,
		"data":    logs,
		"total":   total,
	})
}

func (h *ERPCommsHandler) SendCustomCommunication(c *gin.Context) {
	var body struct {
		Type    string `json:"type"`
		To      string `json:"to"`
		Content string `json:"content"`
		Subject string `json:"subject"`
		OrderID string `json:"orderId"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if strings.TrimSpace(body.Type) == "" || strings.TrimSpace(body.To) == "" || strings.TrimSpace(body.Content) == "" {
		response.HandleError(c, apperror.BadRequest("Missing required fields: type, to, content"))
		return
	}
	if err := h.svc.SendManualNotification(c.Request.Context(), body.OrderID, body.Type, body.Content, body.Subject, body.To); err != nil {
		response.HandleError(c, err)
		return
	}
	response.Success(c, http.StatusOK, nil, "Notification sent successfully")
}

func (h *ERPCommsHandler) SendManualNotification(c *gin.Context) {
	var body struct {
		OrderID string `json:"orderId"`
		Type    string `json:"type"`
		Content string `json:"content"`
		Subject string `json:"subject"`
		To      string `json:"to"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if strings.TrimSpace(body.Content) == "" || strings.TrimSpace(body.Type) == "" {
		response.HandleError(c, apperror.BadRequest("Missing content or notification type"))
		return
	}
	if err := h.svc.SendManualNotification(c.Request.Context(), body.OrderID, body.Type, body.Content, body.Subject, body.To); err != nil {
		response.HandleError(c, err)
		return
	}
	response.Success(c, http.StatusOK, nil, strings.ToUpper(body.Type)+" notification sent successfully")
}

func (h *ERPCommsHandler) SubscribeAlerts(c *gin.Context) {
	var body struct {
		Token string `json:"token"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if strings.TrimSpace(body.Token) == "" {
		response.HandleError(c, apperror.BadRequest("Missing FCM token"))
		return
	}
	response.Success(c, http.StatusOK, nil, "Subscribed to admin alerts successfully")
}

func (h *ERPCommsHandler) ListOrderNotifications(c *gin.Context) {
	orderID := strings.TrimSpace(c.Param("orderId"))
	if orderID == "" {
		response.HandleError(c, apperror.BadRequest("Order ID is required"))
		return
	}
	logs, err := h.svc.ListOrderNotificationLogs(c.Request.Context(), orderID)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"success": true,
		"data":    logs,
		"message": "Notification logs retrieved successfully",
	})
}

func (h *ERPCommsHandler) SendOrderNotification(c *gin.Context) {
	orderID := strings.TrimSpace(c.Param("orderId"))
	var body struct {
		Type    string `json:"type"`
		Content string `json:"content"`
		Subject string `json:"subject"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if orderID == "" || strings.TrimSpace(body.Type) == "" || strings.TrimSpace(body.Content) == "" {
		response.HandleError(c, apperror.BadRequest("Missing required fields (orderId, type, content)"))
		return
	}
	if err := h.svc.SendManualNotification(c.Request.Context(), orderID, body.Type, body.Content, body.Subject, ""); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"success": true,
		"message": "Notification sent successfully",
	})
}
