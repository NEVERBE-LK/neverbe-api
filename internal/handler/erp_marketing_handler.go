package handler

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"server/internal/apperror"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/response"
	"server/internal/service"
)

// ERPMarketingHandler exposes ERP Combos, Coupons, Promotions, and Website Promotion Banner management.
type ERPMarketingHandler struct {
	svc *service.MarketingService
}

// NewERPMarketingHandler creates an ERPMarketingHandler.
func NewERPMarketingHandler(svc *service.MarketingService) *ERPMarketingHandler {
	return &ERPMarketingHandler{svc: svc}
}

// ==================== Combos ====================

func (h *ERPMarketingHandler) ListCombos(c *gin.Context) {
	pg := httputil.ParsePagination(c, 20, 200)
	res, err := h.svc.ListCombos(c.Request.Context(), pg.Page, pg.Size, false)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"dataList": res["dataList"],
		"rowCount": res["rowCount"],
	})
}

func (h *ERPMarketingHandler) GetCombo(c *gin.Context) {
	combo, err := h.svc.GetCombo(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, combo)
}

func (h *ERPMarketingHandler) CreateCombo(c *gin.Context) {
	var input domain.ComboProduct
	input.Status = "ACTIVE"
	input.IsActive = true
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	file, err := httputil.ReadUpload(c, "file", 0)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	created, err := h.svc.CreateCombo(c.Request.Context(), input, file)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPMarketingHandler) UpdateCombo(c *gin.Context) {
	var input domain.ComboProduct
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	file, err := httputil.ReadUpload(c, "file", 0)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	updated, err := h.svc.UpdateCombo(c.Request.Context(), c.Param("id"), input, file)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, updated)
}

func (h *ERPMarketingHandler) DeleteCombo(c *gin.Context) {
	id := c.Param("id")
	if err := h.svc.DeleteCombo(c.Request.Context(), id); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"id": id})
}

// ==================== Coupons ====================

func (h *ERPMarketingHandler) ListCoupons(c *gin.Context) {
	pg := httputil.ParsePagination(c, 20, 200)
	res, err := h.svc.ListCoupons(c.Request.Context(), pg.Page, pg.Size, pg.Status, pg.Search)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPMarketingHandler) CreateCoupon(c *gin.Context) {
	var input domain.Coupon
	input.Status = "ACTIVE"
	input.IsActive = true
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	created, err := h.svc.CreateCoupon(c.Request.Context(), input)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPMarketingHandler) GetCoupon(c *gin.Context) {
	cp, err := h.svc.GetCoupon(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "data": cp})
}

func (h *ERPMarketingHandler) UpdateCoupon(c *gin.Context) {
	var patch map[string]any
	var parsed domain.Coupon
	if err := bindPatchAndStruct(c, &patch, &parsed); err != nil {
		response.HandleError(c, err)
		return
	}
	updated, err := h.svc.UpdateCoupon(c.Request.Context(), c.Param("id"), patch, parsed)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, updated)
}

func (h *ERPMarketingHandler) DeleteCoupon(c *gin.Context) {
	id := c.Param("id")
	if err := h.svc.DeleteCoupon(c.Request.Context(), id); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"id": id})
}

type validateCouponPayload struct {
	Code      string                 `json:"code"`
	UserID    string                 `json:"userId"`
	CartTotal float64                `json:"cartTotal"`
	CartItems []domain.CartCheckItem `json:"cartItems"`
	Email     string                 `json:"email"`
	Phone     string                 `json:"phone"`
}

func (h *ERPMarketingHandler) ValidateCoupon(c *gin.Context) {
	var req validateCouponPayload
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	if strings.TrimSpace(req.Code) == "" {
		response.HandleError(c, apperror.BadRequest("Coupon code is required"))
		return
	}
	res, err := h.svc.ValidateCoupon(c.Request.Context(), req.Code, req.UserID, req.CartTotal, req.CartItems, req.Email, req.Phone)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	if !res.Valid {
		response.JSON(c, http.StatusBadRequest, gin.H{"success": false, "message": res.Message})
		return
	}
	response.JSON(c, http.StatusOK, res)
}

// ==================== Promotions & E-com Banners ====================

func (h *ERPMarketingHandler) ListPromotions(c *gin.Context) {
	pg := httputil.ParsePagination(c, 20, 200)
	res, err := h.svc.ListPromotions(c.Request.Context(), pg.Page, pg.Size, pg.Status, pg.Search, strings.TrimSpace(c.Query("type")))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPMarketingHandler) GetPromotion(c *gin.Context) {
	p, err := h.svc.GetPromotion(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, p)
}

func (h *ERPMarketingHandler) CreatePromotion(c *gin.Context) {
	var input domain.Promotion
	input.Status = "ACTIVE"
	input.IsActive = true
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	file, err := httputil.ReadUpload(c, "banner", 0)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	created, err := h.svc.CreatePromotion(c.Request.Context(), input, file)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPMarketingHandler) UpdatePromotion(c *gin.Context) {
	var patch map[string]any
	var parsed domain.Promotion
	if err := bindPatchAndStruct(c, &patch, &parsed); err != nil {
		response.HandleError(c, err)
		return
	}
	file, err := httputil.ReadUpload(c, "banner", 0)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	updated, err := h.svc.UpdatePromotion(c.Request.Context(), c.Param("id"), patch, parsed, file)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, updated)
}

func (h *ERPMarketingHandler) DeletePromotion(c *gin.Context) {
	id := c.Param("id")
	if err := h.svc.DeletePromotion(c.Request.Context(), id); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"id": id})
}

func (h *ERPMarketingHandler) ListEcomPromotions(c *gin.Context) {
	res, err := h.svc.ListPromotions(c.Request.Context(), 1, 200, "", "", "")
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res.DataList)
}

func (h *ERPMarketingHandler) CreateEcomPromotion(c *gin.Context) {
	file, err := httputil.ReadUpload(c, "file", 0)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	title := strings.TrimSpace(c.PostForm("title"))
	link := strings.TrimSpace(c.PostForm("link"))
	if file == nil || title == "" || link == "" {
		response.HandleError(c, apperror.BadRequest("Missing required fields"))
		return
	}
	now := time.Now().UTC()
	input := domain.Promotion{
		Name:              title,
		Description:       title,
		BannerTitle:       title,
		BannerDescription: link,
		Link:              link,
		Type:              "PERCENTAGE",
		Status:            "ACTIVE",
		IsActive:          true,
		StartDate:         now.Format(time.RFC3339),
		EndDate:           now.AddDate(1, 0, 0).Format(time.RFC3339),
		Conditions:        []map[string]any{},
		Actions:           []map[string]any{},
	}
	created, err := h.svc.CreatePromotion(c.Request.Context(), input, file)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}
