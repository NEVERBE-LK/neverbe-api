package handler

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/response"
	"server/internal/service"
)

// WebSettingsHandler exposes public storefront sliders, navigation, settings, shipping calculation, and reviews.
type WebSettingsHandler struct {
	svc *service.SettingsService
}

// NewWebSettingsHandler creates a WebSettingsHandler.
func NewWebSettingsHandler(svc *service.SettingsService) *WebSettingsHandler {
	return &WebSettingsHandler{svc: svc}
}

func (h *WebSettingsHandler) ListSliders(c *gin.Context) {
	list, err := h.svc.ListBanners(c.Request.Context())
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

func (h *WebSettingsHandler) ListReviews(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "10"))
	list, err := h.svc.ListWebReviews(c.Request.Context(), limit, c.Query("itemId"), c.Query("source"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *WebSettingsHandler) CreateReview(c *gin.Context) {
	var input struct {
		ItemID   string `json:"itemId"`
		GuestID  string `json:"guestId"`
		OrderID  string `json:"orderId"`
		UserName string `json:"userName"`
		Rating   int    `json:"rating"`
		Review   string `json:"review"`
	}
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	files, err := httputil.ReadUploads(c, "images", 5<<20)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	userRef := input.GuestID
	if userRef == "" {
		userRef = c.GetHeader("X-Guest-Id")
	}
	created, err := h.svc.CreateWebReview(c.Request.Context(), domain.Review{
		ItemID:   input.ItemID,
		UserID:   userRef,
		UserName: input.UserName,
		Rating:   input.Rating,
		Review:   input.Review,
	}, files)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *WebSettingsHandler) UpdateReview(c *gin.Context) {
	var body struct {
		Rating *int    `json:"rating"`
		Review *string `json:"review"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if err := h.svc.UpdateReview(c.Request.Context(), c.Param("id"), body.Rating, body.Review); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

func (h *WebSettingsHandler) DeleteReview(c *gin.Context) {
	if err := h.svc.DeleteReview(c.Request.Context(), c.Param("id")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}
