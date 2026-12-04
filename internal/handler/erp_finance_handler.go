package handler

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"server/internal/apperror"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/response"
	"server/internal/service"
)

// ERPFinanceHandler exposes ERP Finance Dashboard, Bank Accounts, Expense Categories, Payment Methods, Petty Cash, and Supplier Invoices.
type ERPFinanceHandler struct {
	svc *service.FinanceService
}

// NewERPFinanceHandler creates an ERPFinanceHandler.
func NewERPFinanceHandler(svc *service.FinanceService) *ERPFinanceHandler {
	return &ERPFinanceHandler{svc: svc}
}

func (h *ERPFinanceHandler) GetDashboard(c *gin.Context) {
	data, err := h.svc.GetDashboard(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, data)
}

// ==================== Bank Accounts ====================

func (h *ERPFinanceHandler) ListBankAccounts(c *gin.Context) {
	if c.Query("dropdown") == "true" {
		list, err := h.svc.BankAccountsDropdown(c.Request.Context())
		if err != nil {
			response.HandleError(c, err)
			return
		}
		response.JSON(c, http.StatusOK, list)
		return
	}
	if c.Query("summary") == "true" {
		total, err := h.svc.TotalBankBalance(c.Request.Context())
		if err != nil {
			response.HandleError(c, err)
			return
		}
		response.JSON(c, http.StatusOK, gin.H{"totalBalance": total})
		return
	}
	list, err := h.svc.ListBankAccounts(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPFinanceHandler) GetBankAccount(c *gin.Context) {
	b, err := h.svc.GetBankAccount(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, b)
}

func (h *ERPFinanceHandler) CreateBankAccount(c *gin.Context) {
	var input domain.BankAccount
	input.Status = true
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	created, err := h.svc.CreateBankAccount(c.Request.Context(), input)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPFinanceHandler) UpdateBankAccount(c *gin.Context) {
	var patch map[string]any
	var parsed domain.BankAccount
	if err := bindPatchAndStruct(c, &patch, &parsed); err != nil {
		response.HandleError(c, err)
		return
	}
	updated, err := h.svc.UpdateBankAccount(c.Request.Context(), c.Param("id"), patch, parsed)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, updated)
}

func (h *ERPFinanceHandler) DeleteBankAccount(c *gin.Context) {
	if err := h.svc.DeleteBankAccount(c.Request.Context(), c.Param("id")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

// ==================== Expense Categories ====================

func (h *ERPFinanceHandler) ListExpenseCategories(c *gin.Context) {
	catType := strings.TrimSpace(c.Query("type"))
	if c.Query("dropdown") == "true" {
		list, err := h.svc.ExpenseCategoriesDropdown(c.Request.Context(), catType)
		if err != nil {
			response.HandleError(c, err)
			return
		}
		response.JSON(c, http.StatusOK, list)
		return
	}
	list, err := h.svc.ListExpenseCategories(c.Request.Context(), catType)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPFinanceHandler) GetExpenseCategory(c *gin.Context) {
	ec, err := h.svc.GetExpenseCategory(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, ec)
}

func (h *ERPFinanceHandler) CreateExpenseCategory(c *gin.Context) {
	var input domain.ExpenseCategory
	input.Status = true
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	created, err := h.svc.CreateExpenseCategory(c.Request.Context(), input)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPFinanceHandler) UpdateExpenseCategory(c *gin.Context) {
	var patch map[string]any
	var parsed domain.ExpenseCategory
	if err := bindPatchAndStruct(c, &patch, &parsed); err != nil {
		response.HandleError(c, err)
		return
	}
	updated, err := h.svc.UpdateExpenseCategory(c.Request.Context(), c.Param("id"), patch, parsed)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, updated)
}

func (h *ERPFinanceHandler) DeleteExpenseCategory(c *gin.Context) {
	if err := h.svc.DeleteExpenseCategory(c.Request.Context(), c.Param("id")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

// ==================== Petty Cash ====================

func (h *ERPFinanceHandler) ListPettyCash(c *gin.Context) {
	pg := httputil.ParsePagination(c, 20, 500)
	fromDate := strings.TrimSpace(c.Query("fromDate"))
	toDate := strings.TrimSpace(c.Query("toDate"))
	if dateStr := strings.TrimSpace(c.Query("date")); dateStr != "" && fromDate == "" && toDate == "" {
		fromDate = dateStr + "T00:00:00+05:30"
		toDate = dateStr + "T23:59:59+05:30"
	}
	res, err := h.svc.ListPettyCash(
		c.Request.Context(),
		pg.Page,
		pg.Size,
		strings.TrimSpace(c.Query("status")),
		strings.TrimSpace(c.Query("type")),
		strings.TrimSpace(c.Query("category")),
		pg.Search,
		fromDate,
		toDate,
	)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPFinanceHandler) GetPettyCash(c *gin.Context) {
	entry, err := h.svc.GetPettyCash(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, entry)
}

func (h *ERPFinanceHandler) CreatePettyCash(c *gin.Context) {
	var input domain.PettyCashEntry
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	attachment, err := httputil.ReadUpload(c, "attachment", 0)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	_, actorName := actorFromContext(c)
	created, err := h.svc.CreatePettyCash(c.Request.Context(), input, attachment, actorName)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPFinanceHandler) UpdatePettyCash(c *gin.Context) {
	var patch map[string]any
	var parsed domain.PettyCashEntry
	if err := bindPatchAndStruct(c, &patch, &parsed); err != nil {
		response.HandleError(c, err)
		return
	}
	attachment, err := httputil.ReadUpload(c, "attachment", 0)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	actorRef, actorName := actorFromContext(c)
	updated, err := h.svc.UpdatePettyCash(c.Request.Context(), c.Param("id"), patch, parsed, attachment, actorRef, actorName)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, updated)
}

func (h *ERPFinanceHandler) DeletePettyCash(c *gin.Context) {
	if err := h.svc.DeletePettyCash(c.Request.Context(), c.Param("id")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Petty Cash entry deleted successfully"})
}

// ==================== Supplier Invoices ====================

func (h *ERPFinanceHandler) ListSupplierInvoices(c *gin.Context) {
	if c.Query("summary") == "true" {
		summary, err := h.svc.GetInvoiceAgingSummary(c.Request.Context())
		if err != nil {
			response.HandleError(c, err)
			return
		}
		response.JSON(c, http.StatusOK, summary)
		return
	}
	list, err := h.svc.ListSupplierInvoices(
		c.Request.Context(),
		strings.TrimSpace(c.Query("supplierId")),
		strings.TrimSpace(c.Query("status")),
	)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPFinanceHandler) GetSupplierInvoice(c *gin.Context) {
	inv, err := h.svc.GetSupplierInvoice(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, inv)
}

func (h *ERPFinanceHandler) CreateSupplierInvoice(c *gin.Context) {
	var input domain.SupplierInvoice
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	attachment, err := httputil.ReadUpload(c, "attachment", 0)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	actorRef, _ := actorFromContext(c)
	created, err := h.svc.CreateSupplierInvoice(c.Request.Context(), input, attachment, actorRef)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPFinanceHandler) UpdateSupplierInvoice(c *gin.Context) {
	var patch map[string]any
	var parsed domain.SupplierInvoice
	if err := bindPatchAndStruct(c, &patch, &parsed); err != nil {
		response.HandleError(c, err)
		return
	}
	attachment, err := httputil.ReadUpload(c, "attachment", 0)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	updated, err := h.svc.UpdateSupplierInvoice(c.Request.Context(), c.Param("id"), patch, parsed, attachment)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, updated)
}

func (h *ERPFinanceHandler) DeleteSupplierInvoice(c *gin.Context) {
	if err := h.svc.DeleteSupplierInvoice(c.Request.Context(), c.Param("id")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

func (h *ERPFinanceHandler) RecordInvoicePayment(c *gin.Context) {
	var req struct {
		Amount        float64 `json:"amount"`
		BankAccountID string  `json:"bankAccountId"`
		Notes         string  `json:"notes"`
	}
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	if req.Amount <= 0 {
		response.HandleError(c, apperror.BadRequest("Invalid amount"))
		return
	}
	actorRef, _ := actorFromContext(c)
	inv, err := h.svc.RecordInvoicePayment(c.Request.Context(), c.Param("id"), req.Amount, req.BankAccountID, req.Notes, actorRef)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, inv)
}

// ==================== Payment Methods ====================

func (h *ERPFinanceHandler) ListPaymentMethods(c *gin.Context) {
	list, err := h.svc.ListPaymentMethods(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPFinanceHandler) CreatePaymentMethod(c *gin.Context) {
	var input domain.PaymentMethod
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	image, err := httputil.ReadUpload(c, "image", 0)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	created, err := h.svc.CreatePaymentMethod(c.Request.Context(), input, image)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "method": created})
}

func (h *ERPFinanceHandler) UpdatePaymentMethod(c *gin.Context) {
	var patch map[string]any
	var parsed domain.PaymentMethod
	if err := bindPatchAndStruct(c, &patch, &parsed); err != nil {
		response.HandleError(c, err)
		return
	}
	image, err := httputil.ReadUpload(c, "image", 0)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	if err := h.svc.UpdatePaymentMethod(c.Request.Context(), c.Param("id"), patch, parsed, image); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}

func (h *ERPFinanceHandler) DeletePaymentMethod(c *gin.Context) {
	if err := h.svc.DeletePaymentMethod(c.Request.Context(), c.Param("id")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true})
}
