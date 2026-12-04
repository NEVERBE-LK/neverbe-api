package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"server/internal/apperror"
	"server/internal/auth"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/repository"
	"server/internal/storage"
)

// FinanceService handles Bank Accounts, Expense Categories, Petty Cash, Supplier Invoices, Payment Methods, and Finance Dashboard.
type FinanceService struct {
	repo *repository.FinanceRepository
	r2   *storage.R2Client
}

// NewFinanceService creates a FinanceService.
func NewFinanceService(repo *repository.FinanceRepository, r2 *storage.R2Client) *FinanceService {
	return &FinanceService{repo: repo, r2: r2}
}

func (s *FinanceService) requireRepo() error {
	if s.repo == nil {
		return apperror.ServiceUnavailable("Database not configured")
	}
	return nil
}

func (s *FinanceService) uploadFile(ctx context.Context, file *httputil.UploadedFile, key string) (string, error) {
	if s.r2 == nil {
		return "", apperror.ServiceUnavailable("Storage client is not configured")
	}
	ct := strings.TrimSpace(file.ContentType)
	if ct == "" {
		ct = http.DetectContentType(file.Data)
	}
	return s.r2.Upload(ctx, key, bytes.NewReader(file.Data), ct)
}

// ==================== Bank Accounts ====================

func (s *FinanceService) ListBankAccounts(ctx context.Context) ([]domain.BankAccount, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListBankAccounts(ctx, nil)
	if err != nil {
		return nil, apperror.Internal("Failed to load bank accounts", err)
	}
	return list, nil
}

func (s *FinanceService) BankAccountsDropdown(ctx context.Context) ([]domain.DropdownOption, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListBankAccountDropdown(ctx)
	if err != nil {
		return nil, apperror.Internal("Failed to load bank accounts dropdown", err)
	}
	return list, nil
}

func (s *FinanceService) TotalBankBalance(ctx context.Context) (float64, error) {
	if err := s.requireRepo(); err != nil {
		return 0, err
	}
	total, err := s.repo.TotalBankBalance(ctx)
	if err != nil {
		return 0, apperror.Internal("Failed to compute total balance", err)
	}
	return total, nil
}

func (s *FinanceService) GetBankAccount(ctx context.Context, id string) (*domain.BankAccount, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	b, err := s.repo.FindBankAccountByRef(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Account not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load bank account", err)
	}
	return b, nil
}

func (s *FinanceService) CreateBankAccount(ctx context.Context, input domain.BankAccount) (*domain.BankAccount, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	input.ID = auth.NewRef("ba-", 8, false)
	created, err := s.repo.CreateBankAccount(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to create bank account", err)
	}
	return created, nil
}

func (s *FinanceService) UpdateBankAccount(ctx context.Context, id string, patch map[string]any, parsed domain.BankAccount) (*domain.BankAccount, error) {
	existing, err := s.GetBankAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	if bu, _ := patch["balanceUpdate"].(bool); bu {
		amt := asFloat(patch["amount"])
		typ, _ := patch["type"].(string)
		updated, err := s.repo.UpdateBankAccountBalance(ctx, id, amt, typ)
		if err != nil {
			return nil, apperror.Internal("Failed to update account balance", err)
		}
		return updated, nil
	}

	merged := *existing
	if _, ok := patch["accountName"]; ok {
		merged.AccountName = parsed.AccountName
	}
	if _, ok := patch["bankName"]; ok {
		merged.BankName = parsed.BankName
	}
	if _, ok := patch["accountNumber"]; ok {
		merged.AccountNumber = parsed.AccountNumber
	}
	if _, ok := patch["accountType"]; ok {
		merged.AccountType = parsed.AccountType
	}
	if _, ok := patch["currentBalance"]; ok {
		merged.CurrentBalance = parsed.CurrentBalance
	}
	if _, ok := patch["currency"]; ok {
		merged.Currency = parsed.Currency
	}
	if _, ok := patch["status"]; ok {
		merged.Status = parsed.Status
	}
	if _, ok := patch["notes"]; ok {
		merged.Notes = parsed.Notes
	}
	updated, err := s.repo.UpdateBankAccount(ctx, id, merged)
	if err != nil {
		return nil, apperror.Internal("Failed to update bank account", err)
	}
	return updated, nil
}

func (s *FinanceService) DeleteBankAccount(ctx context.Context, id string) error {
	if _, err := s.GetBankAccount(ctx, id); err != nil {
		return err
	}
	if err := s.repo.SoftDeleteBankAccount(ctx, id); err != nil {
		return apperror.Internal("Failed to delete bank account", err)
	}
	return nil
}

// ==================== Expense Categories ====================

func (s *FinanceService) ListExpenseCategories(ctx context.Context, catType string) ([]domain.ExpenseCategory, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListExpenseCategories(ctx, catType)
	if err != nil {
		return nil, apperror.Internal("Failed to load expense categories", err)
	}
	return list, nil
}

func (s *FinanceService) ExpenseCategoriesDropdown(ctx context.Context, catType string) ([]domain.DropdownOption, error) {
	cats, err := s.ListExpenseCategories(ctx, catType)
	if err != nil {
		return nil, err
	}
	out := make([]domain.DropdownOption, 0, len(cats))
	for _, c := range cats {
		if c.Status {
			out = append(out, domain.DropdownOption{ID: c.ID, Label: c.Name})
		}
	}
	return out, nil
}

func (s *FinanceService) GetExpenseCategory(ctx context.Context, id string) (*domain.ExpenseCategory, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	ec, err := s.repo.FindExpenseCategoryByRef(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Category not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load expense category", err)
	}
	return ec, nil
}

func (s *FinanceService) CreateExpenseCategory(ctx context.Context, input domain.ExpenseCategory) (*domain.ExpenseCategory, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	input.ID = auth.NewRef("ec-", 8, false)
	created, err := s.repo.CreateExpenseCategory(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to create expense category", err)
	}
	return created, nil
}

func (s *FinanceService) UpdateExpenseCategory(ctx context.Context, id string, patch map[string]any, parsed domain.ExpenseCategory) (*domain.ExpenseCategory, error) {
	existing, err := s.GetExpenseCategory(ctx, id)
	if err != nil {
		return nil, err
	}
	merged := *existing
	if _, ok := patch["name"]; ok {
		merged.Name = parsed.Name
	}
	if _, ok := patch["description"]; ok {
		merged.Description = parsed.Description
	}
	if _, ok := patch["type"]; ok {
		merged.Type = parsed.Type
	}
	if _, ok := patch["status"]; ok {
		merged.Status = parsed.Status
	}
	updated, err := s.repo.UpdateExpenseCategory(ctx, id, merged)
	if err != nil {
		return nil, apperror.Internal("Failed to update expense category", err)
	}
	return updated, nil
}

func (s *FinanceService) DeleteExpenseCategory(ctx context.Context, id string) error {
	if _, err := s.GetExpenseCategory(ctx, id); err != nil {
		return err
	}
	if err := s.repo.SoftDeleteExpenseCategory(ctx, id); err != nil {
		return apperror.Internal("Failed to delete expense category", err)
	}
	return nil
}

// ==================== Petty Cash ====================

func (s *FinanceService) ListPettyCash(ctx context.Context, page, size int, status, expType, category, search, fromDate, toDate string) (domain.ListResult[domain.PettyCashEntry], error) {
	if err := s.requireRepo(); err != nil {
		return domain.ListResult[domain.PettyCashEntry]{}, err
	}
	list, total, err := s.repo.ListPettyCash(ctx, page, size, status, expType, category, search, fromDate, toDate)
	if err != nil {
		return domain.ListResult[domain.PettyCashEntry]{}, apperror.Internal("Failed to load petty cash", err)
	}
	return domain.ListResult[domain.PettyCashEntry]{DataList: list, RowCount: total, Total: total}, nil
}

func (s *FinanceService) GetPettyCash(ctx context.Context, id string) (*domain.PettyCashEntry, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	e, err := s.repo.FindPettyCashByRef(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Petty Cash entry not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load petty cash entry", err)
	}
	return e, nil
}

func (s *FinanceService) CreatePettyCash(ctx context.Context, input domain.PettyCashEntry, attachment *httputil.UploadedFile, actorName string) (*domain.PettyCashEntry, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	input.ID = auth.NewRef("pc-", 8, false)
	if input.CreatedBy == "" {
		input.CreatedBy = actorName
	}
	if input.UpdatedBy == "" {
		input.UpdatedBy = actorName
	}
	if attachment != nil && len(attachment.Data) > 0 {
		key := fmt.Sprintf("petty-cash/%d-%s", time.Now().UTC().UnixMilli(), sanitizeFilename(attachment.Filename))
		url, err := s.uploadFile(ctx, attachment, key)
		if err != nil {
			return nil, apperror.Internal("Failed to upload attachment", err)
		}
		input.Attachment = url
	}
	created, err := s.repo.CreatePettyCash(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to create petty cash entry", err)
	}
	return created, nil
}

func (s *FinanceService) UpdatePettyCash(ctx context.Context, id string, patch map[string]any, parsed domain.PettyCashEntry, attachment *httputil.UploadedFile, actorRef, actorName string) (*domain.PettyCashEntry, error) {
	existing, err := s.GetPettyCash(ctx, id)
	if err != nil {
		return nil, err
	}
	if st, _ := patch["status"].(string); strings.EqualFold(st, "APPROVED") || strings.EqualFold(st, "REJECTED") {
		reason, _ := patch["rejectionReason"].(string)
		updated, err := s.repo.ReviewPettyCash(ctx, id, st, actorName, reason)
		if err != nil {
			return nil, apperror.Internal("Failed to review petty cash entry", err)
		}
		return updated, nil
	}

	merged := *existing
	if _, ok := patch["date"]; ok {
		merged.Date = parsed.Date
	}
	if _, ok := patch["amount"]; ok {
		merged.Amount = parsed.Amount
	}
	if _, ok := patch["category"]; ok {
		merged.Category = parsed.Category
	}
	if _, ok := patch["categoryId"]; ok {
		merged.CategoryID = parsed.CategoryID
	}
	if _, ok := patch["subCategory"]; ok {
		merged.SubCategory = parsed.SubCategory
	}
	if _, ok := patch["subCategoryId"]; ok {
		merged.SubCategoryID = parsed.SubCategoryID
	}
	if _, ok := patch["for"]; ok {
		merged.For = parsed.For
	}
	if _, ok := patch["note"]; ok {
		merged.Note = parsed.Note
	}
	if _, ok := patch["paymentMethod"]; ok {
		merged.PaymentMethod = parsed.PaymentMethod
	}
	if _, ok := patch["paymentMethodId"]; ok {
		merged.PaymentMethodID = parsed.PaymentMethodID
	}
	if _, ok := patch["bankAccountId"]; ok {
		merged.BankAccountID = parsed.BankAccountID
	}
	if _, ok := patch["bankAccountName"]; ok {
		merged.BankAccountName = parsed.BankAccountName
	}
	if _, ok := patch["type"]; ok {
		merged.Type = parsed.Type
	}
	if _, ok := patch["status"]; ok {
		merged.Status = parsed.Status
	}
	if _, ok := patch["voucherNo"]; ok {
		merged.VoucherNo = parsed.VoucherNo
	}
	if _, ok := patch["payee"]; ok {
		merged.Payee = parsed.Payee
	}
	if _, ok := patch["stockId"]; ok {
		merged.StockID = parsed.StockID
	}
	merged.UpdatedBy = actorRef

	if attachment != nil && len(attachment.Data) > 0 {
		key := fmt.Sprintf("petty-cash/%d-%s", time.Now().UTC().UnixMilli(), sanitizeFilename(attachment.Filename))
		url, err := s.uploadFile(ctx, attachment, key)
		if err != nil {
			return nil, apperror.Internal("Failed to upload attachment", err)
		}
		merged.Attachment = url
	}

	updated, err := s.repo.UpdatePettyCash(ctx, id, merged)
	if err != nil {
		return nil, apperror.Internal("Failed to update petty cash entry", err)
	}
	return updated, nil
}

func (s *FinanceService) DeletePettyCash(ctx context.Context, id string) error {
	if _, err := s.GetPettyCash(ctx, id); err != nil {
		return err
	}
	if err := s.repo.SoftDeletePettyCash(ctx, id); err != nil {
		return apperror.Internal("Failed to delete petty cash entry", err)
	}
	return nil
}

// ==================== Supplier Invoices ====================

func (s *FinanceService) ListSupplierInvoices(ctx context.Context, supplierID, status string) ([]domain.SupplierInvoice, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListSupplierInvoices(ctx, supplierID, status)
	if err != nil {
		return nil, apperror.Internal("Failed to load supplier invoices", err)
	}
	return list, nil
}

func (s *FinanceService) GetInvoiceAgingSummary(ctx context.Context) (domain.InvoiceAgingSummary, error) {
	if err := s.requireRepo(); err != nil {
		return domain.InvoiceAgingSummary{}, err
	}
	pending, err := s.repo.ListSupplierInvoices(ctx, "", "PENDING")
	if err != nil {
		return domain.InvoiceAgingSummary{}, apperror.Internal("Failed to load pending invoices", err)
	}
	partial, err := s.repo.ListSupplierInvoices(ctx, "", "PARTIAL")
	if err != nil {
		return domain.InvoiceAgingSummary{}, apperror.Internal("Failed to load partial invoices", err)
	}
	all := append(pending, partial...)
	now := time.Now().In(colomboLoc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, colomboLoc)
	next7 := today.AddDate(0, 0, 7)

	summary := domain.InvoiceAgingSummary{Count: len(all)}
	for _, inv := range all {
		summary.TotalPayable += inv.Balance
		if inv.DueDate != "" {
			if due, ok := parseISOOrDate(inv.DueDate); ok {
				if due.Before(today) {
					summary.Overdue += inv.Balance
				} else if !due.After(next7) {
					summary.Due7Days += inv.Balance
				}
			}
		}
	}
	return summary, nil
}

func (s *FinanceService) GetSupplierInvoice(ctx context.Context, id string) (*domain.SupplierInvoice, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	inv, err := s.repo.FindSupplierInvoiceByRef(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound(fmt.Sprintf("Supplier Invoice with ID %s not found", id))
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load supplier invoice", err)
	}
	return inv, nil
}

func (s *FinanceService) CreateSupplierInvoice(ctx context.Context, input domain.SupplierInvoice, attachment *httputil.UploadedFile, actorRef string) (*domain.SupplierInvoice, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	input.ID = auth.NewRef("inv-", 8, false)
	input.CreatedBy = actorRef
	input.Balance = input.Amount - input.PaidAmount
	if input.Balance <= 0 {
		input.Status = "PAID"
		input.Balance = 0
	} else if input.PaidAmount > 0 {
		input.Status = "PARTIAL"
	} else {
		input.Status = "PENDING"
	}
	if attachment != nil && len(attachment.Data) > 0 {
		key := fmt.Sprintf("invoices/%s/%d_%s", input.ID, time.Now().UTC().UnixMilli(), sanitizeFilename(attachment.Filename))
		url, err := s.uploadFile(ctx, attachment, key)
		if err != nil {
			return nil, apperror.Internal("Failed to upload invoice attachment", err)
		}
		input.Attachment = url
	}
	created, err := s.repo.CreateSupplierInvoice(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to create supplier invoice", err)
	}
	return created, nil
}

func (s *FinanceService) UpdateSupplierInvoice(ctx context.Context, id string, patch map[string]any, parsed domain.SupplierInvoice, attachment *httputil.UploadedFile) (*domain.SupplierInvoice, error) {
	existing, err := s.GetSupplierInvoice(ctx, id)
	if err != nil {
		return nil, err
	}
	merged := *existing
	if _, ok := patch["invoiceNumber"]; ok {
		merged.InvoiceNumber = parsed.InvoiceNumber
	}
	if _, ok := patch["supplierId"]; ok {
		merged.SupplierID = parsed.SupplierID
	}
	if _, ok := patch["supplierName"]; ok {
		merged.SupplierName = parsed.SupplierName
	}
	if _, ok := patch["purchaseOrderId"]; ok {
		merged.PurchaseOrderID = parsed.PurchaseOrderID
	}
	if _, ok := patch["issueDate"]; ok {
		merged.IssueDate = parsed.IssueDate
	}
	if _, ok := patch["dueDate"]; ok {
		merged.DueDate = parsed.DueDate
	}
	if _, ok := patch["amount"]; ok {
		merged.Amount = parsed.Amount
	}
	if _, ok := patch["paidAmount"]; ok {
		merged.PaidAmount = parsed.PaidAmount
	}
	if _, ok := patch["currency"]; ok {
		merged.Currency = parsed.Currency
	}
	if _, ok := patch["notes"]; ok {
		merged.Notes = parsed.Notes
	}
	merged.Balance = merged.Amount - merged.PaidAmount
	if merged.Balance <= 0 {
		merged.Status = "PAID"
		merged.Balance = 0
	} else if merged.PaidAmount > 0 {
		merged.Status = "PARTIAL"
	} else {
		merged.Status = "PENDING"
	}

	if attachment != nil && len(attachment.Data) > 0 {
		key := fmt.Sprintf("invoices/%s/%d_%s", id, time.Now().UTC().UnixMilli(), sanitizeFilename(attachment.Filename))
		url, err := s.uploadFile(ctx, attachment, key)
		if err != nil {
			return nil, apperror.Internal("Failed to upload invoice attachment", err)
		}
		merged.Attachment = url
	}

	updated, err := s.repo.UpdateSupplierInvoice(ctx, id, merged)
	if err != nil {
		return nil, apperror.Internal("Failed to update supplier invoice", err)
	}
	return updated, nil
}

func (s *FinanceService) DeleteSupplierInvoice(ctx context.Context, id string) error {
	if _, err := s.GetSupplierInvoice(ctx, id); err != nil {
		return err
	}
	if err := s.repo.SoftDeleteSupplierInvoice(ctx, id); err != nil {
		return apperror.Internal("Failed to delete supplier invoice", err)
	}
	return nil
}

func (s *FinanceService) RecordInvoicePayment(ctx context.Context, invID string, amount float64, bankAccountID, notes, actorRef string) (*domain.SupplierInvoice, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if amount <= 0 {
		return nil, apperror.BadRequest("Invalid amount")
	}
	inv, err := s.repo.RecordInvoicePaymentTx(ctx, invID, amount, bankAccountID, notes, actorRef)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Supplier invoice or bank account not found")
	}
	if err != nil {
		if strings.Contains(err.Error(), "payment_exceeds_balance") {
			return nil, apperror.BadRequest("Payment amount exceeds balance")
		}
		return nil, apperror.Internal("Failed to record invoice payment", err)
	}
	return inv, nil
}

// ==================== Payment Methods ====================

func (s *FinanceService) ListPaymentMethods(ctx context.Context) ([]domain.PaymentMethod, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListPaymentMethods(ctx)
	if err != nil {
		return nil, apperror.Internal("Failed to load payment methods", err)
	}
	return list, nil
}

func (s *FinanceService) CreatePaymentMethod(ctx context.Context, input domain.PaymentMethod, image *httputil.UploadedFile) (*domain.PaymentMethod, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Name) == "" {
		return nil, apperror.BadRequest("Name is required")
	}
	if strings.TrimSpace(input.PaymentID) == "" {
		input.PaymentID = auth.NewRef("pm-", 6, true)
	}
	input.ID = strings.ToLower(strings.TrimSpace(input.PaymentID))
	if image != nil && len(image.Data) > 0 {
		key := fmt.Sprintf("payment-methods/%s/%d%s", input.PaymentID, time.Now().UTC().UnixMilli(), safeFileExt(image.Filename))
		url, err := s.uploadFile(ctx, image, key)
		if err != nil {
			return nil, apperror.Internal("Failed to upload payment method icon", err)
		}
		input.ImageURL = url
	}
	created, err := s.repo.CreatePaymentMethod(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to create payment method", err)
	}
	return created, nil
}

func (s *FinanceService) UpdatePaymentMethod(ctx context.Context, idOrPaymentID string, patch map[string]any, parsed domain.PaymentMethod, image *httputil.UploadedFile) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	existing, err := s.repo.FindPaymentMethodByRefOrID(ctx, idOrPaymentID)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Payment method not found")
	}
	if err != nil {
		return apperror.Internal("Failed to load payment method", err)
	}
	merged := *existing
	if _, ok := patch["name"]; ok {
		merged.Name = parsed.Name
	}
	if _, ok := patch["fee"]; ok {
		merged.Fee = parsed.Fee
	}
	if _, ok := patch["customerFee"]; ok {
		merged.CustomerFee = parsed.CustomerFee
	}
	if _, ok := patch["status"]; ok {
		merged.Status = parsed.Status
	}
	if _, ok := patch["available"]; ok {
		merged.Available = parsed.Available
	}
	if _, ok := patch["description"]; ok {
		merged.Description = parsed.Description
	}
	if _, ok := patch["paymentId"]; ok {
		merged.PaymentID = parsed.PaymentID
	}
	if image != nil && len(image.Data) > 0 {
		key := fmt.Sprintf("payment-methods/%s/%d%s", idOrPaymentID, time.Now().UTC().UnixMilli(), safeFileExt(image.Filename))
		url, err := s.uploadFile(ctx, image, key)
		if err != nil {
			return apperror.Internal("Failed to upload payment method icon", err)
		}
		merged.ImageURL = url
	}
	if err := s.repo.UpdatePaymentMethod(ctx, idOrPaymentID, merged); err != nil {
		return apperror.Internal("Failed to update payment method", err)
	}
	return nil
}

func (s *FinanceService) DeletePaymentMethod(ctx context.Context, idOrPaymentID string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	if err := s.repo.SoftDeletePaymentMethod(ctx, idOrPaymentID); err != nil {
		return apperror.Internal("Failed to delete payment method", err)
	}
	return nil
}

// ==================== Finance Dashboard ====================

func (s *FinanceService) GetDashboard(ctx context.Context) (*domain.FinanceDashboardData, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	data, err := s.repo.GetFinanceDashboard(ctx)
	if err != nil {
		return nil, apperror.Internal("Failed to generate finance dashboard", err)
	}
	return data, nil
}
