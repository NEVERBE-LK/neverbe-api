package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/response"
	"server/internal/service"
)

// ERPSettingsHandler exposes ERP Settings, Tax, Website Banners/Navigation, Shipping Rules, and Templates endpoints.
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

func (h *ERPSettingsHandler) ListBanners(c *gin.Context) {
	list, err := h.svc.ListBanners(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPSettingsHandler) AddBanner(c *gin.Context) {
	var body struct {
		Path string `json:"path"`
	}
	_ = httputil.BindPayload(c, &body)
	bannerFile, err := httputil.ReadUpload(c, "banner", 15<<20)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	res, err := h.svc.AddBanner(c.Request.Context(), body.Path, bannerFile)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPSettingsHandler) DeleteBanner(c *gin.Context) {
	if err := h.svc.DeleteBanner(c.Request.Context(), c.Param("bannerId")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"id": c.Param("bannerId")})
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

func (h *ERPSettingsHandler) ListEmailTemplates(c *gin.Context) {
	list, err := h.svc.ListEmailTemplates(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"data": list})
}

func (h *ERPSettingsHandler) UpdateEmailTemplate(c *gin.Context) {
	var body struct {
		Subject string `json:"subject"`
		HTML    string `json:"html"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if err := h.svc.UpdateEmailTemplate(c.Request.Context(), c.Param("id"), body.Subject, body.HTML); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

func (h *ERPSettingsHandler) ListSMSTemplates(c *gin.Context) {
	list, err := h.svc.ListSMSTemplates(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"data": list})
}

func (h *ERPSettingsHandler) UpdateSMSTemplate(c *gin.Context) {
	var body domain.SMSTemplate
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if err := h.svc.UpdateSMSTemplate(c.Request.Context(), c.Param("id"), body); err != nil {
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
