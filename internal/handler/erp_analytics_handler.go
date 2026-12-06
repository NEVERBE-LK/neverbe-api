package handler

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"server/internal/apperror"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/response"
	"server/internal/service"
)

// ERPAnalyticsHandler serves ERP Dashboard widgets, Reports, and Gemini AI endpoints.
type ERPAnalyticsHandler struct {
	svc *service.AnalyticsService
}

// NewERPAnalyticsHandler creates an ERPAnalyticsHandler.
func NewERPAnalyticsHandler(svc *service.AnalyticsService) *ERPAnalyticsHandler {
	return &ERPAnalyticsHandler{svc: svc}
}

func queryInt(c *gin.Context, key string, fallback int) int {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return v
}

func requireFromTo(c *gin.Context) (string, string, bool) {
	from := strings.TrimSpace(c.Query("from"))
	to := strings.TrimSpace(c.Query("to"))
	if from == "" {
		from = strings.TrimSpace(c.Query("fromDate"))
	}
	if to == "" {
		to = strings.TrimSpace(c.Query("toDate"))
	}
	if from == "" || to == "" {
		response.Error(c, http.StatusBadRequest, "Missing required parameters: from, to", nil)
		return "", "", false
	}
	return from, to, true
}

func defaultFromTo(c *gin.Context) (string, string) {
	from := strings.TrimSpace(c.Query("from"))
	to := strings.TrimSpace(c.Query("to"))
	if from == "" {
		from = strings.TrimSpace(c.Query("fromDate"))
	}
	if to == "" {
		to = strings.TrimSpace(c.Query("toDate"))
	}
	sl := time.FixedZone("Asia/Colombo", 5*3600+30*60)
	now := time.Now().In(sl)
	if to == "" {
		to = now.Format("2006-01-02")
	}
	if from == "" {
		from = now.AddDate(0, 0, -30).Format("2006-01-02")
	}
	return from, to
}

// ==================== Dashboard ====================

func (h *ERPAnalyticsHandler) GetDashboardSummary(c *gin.Context) {
	refresh := strings.EqualFold(c.Query("refresh"), "true")
	data, err := h.svc.GetDashboardSummary(c.Request.Context(), refresh)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetDailyOverview(c *gin.Context) {
	data, err := h.svc.GetDailySnapshot(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetMonthlyComparison(c *gin.Context) {
	data, err := h.svc.GetMonthlyComparison(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetOrderStatusDistribution(c *gin.Context) {
	data, err := h.svc.GetOrderStatusDistribution(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetProfitMargins(c *gin.Context) {
	data, err := h.svc.GetProfitMargins(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetRevenueByCategory(c *gin.Context) {
	data, err := h.svc.GetRevenueByCategory(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetYearlySales(c *gin.Context) {
	sl := time.FixedZone("Asia/Colombo", 5*3600+30*60)
	year := queryInt(c, "year", time.Now().In(sl).Year())
	data, err := h.svc.GetYearlySalesPerformance(c.Request.Context(), year)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetPopularItems(c *gin.Context) {
	sl := time.FixedZone("Asia/Colombo", 5*3600+30*60)
	now := time.Now().In(sl)
	size := queryInt(c, "size", 10)
	month := queryInt(c, "month", int(now.Month())-1)
	year := queryInt(c, "year", now.Year())
	data, err := h.svc.GetPopularItems(c.Request.Context(), size, month, year)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetLowStockAlerts(c *gin.Context) {
	threshold := queryInt(c, "threshold", 5)
	limit := queryInt(c, "limit", 10)
	data, err := h.svc.GetLowStockAlerts(c.Request.Context(), threshold, limit)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetRecentOrders(c *gin.Context) {
	limit := queryInt(c, "limit", 6)
	data, err := h.svc.GetRecentOrders(c.Request.Context(), limit)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

// ==================== Reports ====================

func (h *ERPAnalyticsHandler) GetProfitLossStatement(c *gin.Context) {
	from, to, ok := requireFromTo(c)
	if !ok {
		return
	}
	data, err := h.svc.GetProfitLossStatement(c.Request.Context(), from, to)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetDailySalesSummary(c *gin.Context) {
	from, to := defaultFromTo(c)
	status := strings.TrimSpace(c.DefaultQuery("status", "Paid"))
	data, err := h.svc.GetDailySalesSummary(c.Request.Context(), from, to, status)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetCashFlowReport(c *gin.Context) {
	from, to := defaultFromTo(c)
	data, err := h.svc.GetCashFlowReport(c.Request.Context(), from, to)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetItemMovementReport(c *gin.Context) {
	from, to := defaultFromTo(c)
	stockRef := strings.TrimSpace(c.Query("stockId"))
	search := strings.TrimSpace(c.Query("search"))
	data, err := h.svc.GetItemMovementReport(c.Request.Context(), from, to, stockRef, search)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetExpenseReport(c *gin.Context) {
	from, to := defaultFromTo(c)
	category := strings.TrimSpace(c.Query("category"))
	data, err := h.svc.GetExpenseReport(c.Request.Context(), from, to, category)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

func (h *ERPAnalyticsHandler) GetInventoryValuationReport(c *gin.Context) {
	stockRef := strings.TrimSpace(c.Query("stockId"))
	search := strings.TrimSpace(c.Query("search"))
	data, err := h.svc.GetInventoryValuationReport(c.Request.Context(), stockRef, search)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

// ==================== AI ====================

func (h *ERPAnalyticsHandler) GenerateDescription(c *gin.Context) {
	var input domain.GenerateDescriptionInput
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, apperror.BadRequest("Missing or invalid data payload"))
		return
	}
	desc, err := h.svc.GenerateDescription(c.Request.Context(), input)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"success": true,
		"data":    gin.H{"description": desc},
	})
}

func (h *ERPAnalyticsHandler) SuggestAttributes(c *gin.Context) {
	var input domain.SuggestAttributesInput
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, apperror.BadRequest("Missing or invalid data payload"))
		return
	}
	suggested, err := h.svc.SuggestAttributes(c.Request.Context(), input)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{
		"success": true,
		"data":    suggested,
	})
}
