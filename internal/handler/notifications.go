package handler

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"server/internal/response"
	"server/internal/service"
)

// NotificationHandler exposes ERP notifications and POS pending order alerts.
type NotificationHandler struct {
	svc *service.NotificationService
}

// NewNotificationHandler creates a NotificationHandler backed by NotificationService.
func NewNotificationHandler(svc *service.NotificationService) *NotificationHandler {
	return &NotificationHandler{svc: svc}
}

func (h *NotificationHandler) ListERPNotifications(c *gin.Context) {
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	items, err := h.svc.ListERPNotifications(c.Request.Context(), limit)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, items)
}

func (h *NotificationHandler) MarkERPNotificationsRead(c *gin.Context) {
	var req struct {
		ID  string `json:"id"`
		All bool   `json:"all"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Error(c, http.StatusBadRequest, "Invalid request payload", nil)
		return
	}

	msg, err := h.svc.MarkERPRead(c.Request.Context(), req.ID, req.All)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.Success(c, http.StatusOK, nil, msg)
}

func (h *NotificationHandler) DeleteERPNotifications(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		id = strings.TrimSpace(c.Query("id"))
	}
	all := strings.EqualFold(c.Query("all"), "true")
	readOnly := strings.EqualFold(c.Query("readOnly"), "true")

	if id == "" && !all && !readOnly && c.Request.Body != nil && c.Request.ContentLength != 0 {
		var req struct {
			ID       string `json:"id"`
			All      bool   `json:"all"`
			ReadOnly bool   `json:"readOnly"`
		}
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			response.Error(c, http.StatusBadRequest, "Invalid request payload", nil)
			return
		}
		id = strings.TrimSpace(req.ID)
		all = req.All
		readOnly = req.ReadOnly
	}

	msg, err := h.svc.DeleteERPNotifications(c.Request.Context(), id, all, readOnly)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.Success(c, http.StatusOK, nil, msg)
}

func (h *NotificationHandler) ProcessingOrdersCount(c *gin.Context) {
	count, err := h.svc.CountProcessingOrders(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"count": count})
}
