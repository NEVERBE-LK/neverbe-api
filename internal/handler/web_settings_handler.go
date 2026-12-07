package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"server/internal/httputil"
	"server/internal/response"
	"server/internal/service"
)

// WebSettingsHandler exposes public storefront media, navigation, settings, and shipping calculation.
type WebSettingsHandler struct {
	svc *service.SettingsService
}

// NewWebSettingsHandler creates a WebSettingsHandler.
func NewWebSettingsHandler(svc *service.SettingsService) *WebSettingsHandler {
	return &WebSettingsHandler{svc: svc}
}

func (h *WebSettingsHandler) ListStorefrontMedia(c *gin.Context) {
	list, err := h.svc.ListStorefrontMedia(c.Request.Context(), c.Query("slot"), true)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *WebSettingsHandler) GetNavigation(c *gin.Context) {
	res, err := h.svc.GetNavigationConfig(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *WebSettingsHandler) GetSettings(c *gin.Context) {
	res, err := h.svc.GetERPSettings(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *WebSettingsHandler) CalculateShipping(c *gin.Context) {
	var body struct {
		Items []struct {
			ItemID   string `json:"itemId"`
			Quantity int    `json:"quantity"`
		} `json:"items"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	cost, err := h.svc.CalculateShippingCost(c.Request.Context(), body.Items)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"cost": cost, "shippingCost": cost})
}
