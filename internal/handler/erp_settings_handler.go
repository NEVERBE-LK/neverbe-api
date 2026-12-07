package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/response"
	"server/internal/service"
)

// ERPSettingsHandler exposes ERP Settings, Tax, Storefront Media/Navigation, and Shipping Rules endpoints.
type ERPSettingsHandler struct {
	svc *service.SettingsService
}

// NewERPSettingsHandler creates an ERPSettingsHandler.
func NewERPSettingsHandler(svc *service.SettingsService) *ERPSettingsHandler {
	return &ERPSettingsHandler{svc: svc}
}

func (h *ERPSettingsHandler) GetERPSettings(c *gin.Context) {
	res, err := h.svc.GetERPSettings(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPSettingsHandler) UpdateERPSettings(c *gin.Context) {
	patch := make(map[string]any)
	if err := httputil.BindPayload(c, &patch); err != nil {
		response.HandleError(c, err)
		return
	}
	if err := h.svc.UpdateERPSettings(c.Request.Context(), patch); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

func (h *ERPSettingsHandler) GetTaxSettings(c *gin.Context) {
	res, err := h.svc.GetTaxSettings(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPSettingsHandler) UpdateTaxSettings(c *gin.Context) {
	patch := make(map[string]any)
	if err := httputil.BindPayload(c, &patch); err != nil {
		response.HandleError(c, err)
		return
	}
	res, err := h.svc.UpdateTaxSettings(c.Request.Context(), patch)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

type storefrontMediaPayload struct {
	Slot              string `json:"slot"`
	Eyebrow           string `json:"eyebrow"`
	Title             string `json:"title"`
	Subtitle          string `json:"subtitle"`
	CTALabel          string `json:"ctaLabel"`
	CTAHref           string `json:"ctaHref"`
	SecondaryCTALabel string `json:"secondaryCtaLabel"`
	SecondaryCTAHref  string `json:"secondaryCtaHref"`
	AltText           string `json:"altText"`
	ImageURL          string `json:"imageUrl"`
	SortOrder         int    `json:"order"`
	IsActive          *bool  `json:"isActive"`
}

func (p storefrontMediaPayload) toDomain(defaultActive bool) domain.StorefrontMedia {
	isActive := defaultActive
	if p.IsActive != nil {
		isActive = *p.IsActive
	}
	return domain.StorefrontMedia{
		Slot:              p.Slot,
		Eyebrow:           p.Eyebrow,
		Title:             p.Title,
		Subtitle:          p.Subtitle,
		CTALabel:          p.CTALabel,
		CTAHref:           p.CTAHref,
		SecondaryCTALabel: p.SecondaryCTALabel,
		SecondaryCTAHref:  p.SecondaryCTAHref,
		AltText:           p.AltText,
		ImageURL:          p.ImageURL,
		SortOrder:         p.SortOrder,
		IsActive:          isActive,
	}
}

func (h *ERPSettingsHandler) ListStorefrontMedia(c *gin.Context) {
	list, err := h.svc.ListStorefrontMedia(c.Request.Context(), c.Query("slot"), false)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPSettingsHandler) CreateStorefrontMedia(c *gin.Context) {
	var body storefrontMediaPayload
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	file, err := httputil.ReadUpload(c, "image", service.MaxStorefrontMediaBytes)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	res, err := h.svc.CreateStorefrontMedia(c.Request.Context(), body.toDomain(true), file)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, res)
}

func (h *ERPSettingsHandler) UpdateStorefrontMedia(c *gin.Context) {
	var body storefrontMediaPayload
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	file, err := httputil.ReadUpload(c, "image", service.MaxStorefrontMediaBytes)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	res, err := h.svc.UpdateStorefrontMedia(c.Request.Context(), c.Param("mediaId"), body.toDomain(false), body.IsActive != nil, file)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPSettingsHandler) DeleteStorefrontMedia(c *gin.Context) {
	if err := h.svc.DeleteStorefrontMedia(c.Request.Context(), c.Param("mediaId")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"id": c.Param("mediaId")})
}

func (h *ERPSettingsHandler) GetNavigation(c *gin.Context) {
	res, err := h.svc.GetNavigationConfig(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPSettingsHandler) SaveNavigation(c *gin.Context) {
	var cfg domain.NavigationConfig
	if err := httputil.BindPayload(c, &cfg); err != nil {
		response.HandleError(c, err)
		return
	}
	if err := h.svc.SaveNavigationConfig(c.Request.Context(), cfg); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

func (h *ERPSettingsHandler) ListShippingRules(c *gin.Context) {
	list, err := h.svc.ListShippingRules(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPSettingsHandler) CreateShippingRule(c *gin.Context) {
	var input domain.ShippingRule
	input.IsActive = true
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	id, err := h.svc.CreateShippingRule(c.Request.Context(), input)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, gin.H{"id": id, "message": "Shipping rule created successfully"})
}

func (h *ERPSettingsHandler) UpdateShippingRule(c *gin.Context) {
	patch := make(map[string]any)
	if err := httputil.BindPayload(c, &patch); err != nil {
		response.HandleError(c, err)
		return
	}
	if err := h.svc.UpdateShippingRule(c.Request.Context(), c.Param("id"), patch); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Shipping rule updated successfully"})
}

func (h *ERPSettingsHandler) DeleteShippingRule(c *gin.Context) {
	if err := h.svc.DeleteShippingRule(c.Request.Context(), c.Param("id")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Shipping rule deleted successfully"})
}
