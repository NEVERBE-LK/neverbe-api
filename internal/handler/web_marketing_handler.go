package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"server/internal/apperror"
	"server/internal/response"
	"server/internal/service"
)

// WebMarketingHandler exposes storefront Combos, Coupons, and Promotions endpoints.
type WebMarketingHandler struct {
	svc *service.MarketingService
}

// NewWebMarketingHandler creates a WebMarketingHandler.
func NewWebMarketingHandler(svc *service.MarketingService) *WebMarketingHandler {
	return &WebMarketingHandler{svc: svc}
}

func (h *WebMarketingHandler) ListCombos(c *gin.Context) {
	rawPage := strings.TrimSpace(c.Query("page"))
	rawSize := strings.TrimSpace(c.Query("size"))
	if rawPage != "" && rawSize != "" {
		page, _ := strconv.Atoi(rawPage)
		size, _ := strconv.Atoi(rawSize)
		res, err := h.svc.ListCombos(c.Request.Context(), page, size, true)
		if err != nil {
			response.JSON(c, http.StatusInternalServerError, []any{})
			return
		}
		response.JSON(c, http.StatusOK, res)
		return
	}
	combos, err := h.svc.ListActiveCombos(c.Request.Context())
	if err != nil {
		response.JSON(c, http.StatusInternalServerError, []any{})
		return
	}
	response.JSON(c, http.StatusOK, combos)
}

func (h *WebMarketingHandler) GetCombo(c *gin.Context) {
	combo, err := h.svc.GetCombo(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, combo)
}

func (h *WebMarketingHandler) ListCoupons(c *gin.Context) {
	coupons, err := h.svc.ListActiveCoupons(c.Request.Context())
	if err != nil {
		response.JSON(c, http.StatusInternalServerError, []any{})
		return
	}
	response.JSON(c, http.StatusOK, coupons)
}

func (h *WebMarketingHandler) ValidateCoupon(c *gin.Context) {
	var req validateCouponPayload
	if err := bindCouponValidatePayload(c, &req); err != nil {
		response.JSON(c, http.StatusBadRequest, gin.H{"valid": false, "message": err.Error()})
		return
	}
	if strings.TrimSpace(req.Code) == "" {
		response.JSON(c, http.StatusBadRequest, gin.H{"valid": false, "message": "Coupon code required"})
		return
	}
	res, err := h.svc.ValidateCoupon(c.Request.Context(), req.Code, req.UserID, req.CartTotal, req.CartItems, req.Email, req.Phone)
	if err != nil {
		response.JSON(c, http.StatusInternalServerError, gin.H{"valid": false, "message": "Validation failed"})
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *WebMarketingHandler) ListPromotions(c *gin.Context) {
	promos, err := h.svc.ListActivePromotions(c.Request.Context())
	if err != nil {
		response.JSON(c, http.StatusInternalServerError, []any{})
		return
	}
	response.JSON(c, http.StatusOK, promos)
}

func bindCouponValidatePayload(c *gin.Context, dst *validateCouponPayload) error {
	var patch map[string]any
	if err := bindPatchAndStruct(c, &patch, dst); err != nil {
		return apperror.BadRequest("Missing or invalid data field")
	}
	return nil
}
