package repository

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
)

// FinanceRepository manages bank accounts, expense categories, petty cash, supplier invoices, and payment methods.
type FinanceRepository struct {
	db *sql.DB
}

// NewFinanceRepository creates a FinanceRepository.
func NewFinanceRepository(db *sql.DB) *FinanceRepository {
	return &FinanceRepository{db: db}
}

// ==================== Bank Accounts ====================

func (r *FinanceRepository) ListBankAccounts(ctx context.Context, activeOnly *bool) ([]domain.BankAccount, error) {
	where := "WHERE is_deleted = 0"
	var args []any
	if activeOnly != nil {
		where += " AND status = ?"
		args = append(args, boolToTinyInt(*activeOnly))
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, account_name, bank_name, account_number, account_type, current_balance, currency,
		        status, COALESCE(notes,''), is_deleted, created_at, updated_at
		 FROM bank_accounts `+where+` ORDER BY account_name ASC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.BankAccount, 0)
	for rows.Next() {
		var b domain.BankAccount
		var crAt, upAt sql.NullTime
		if err := rows.Scan(
			&b.ID, &b.AccountName, &b.BankName, &b.AccountNumber, &b.AccountType,
			&b.CurrentBalance, &b.Currency, &b.Status, &b.Notes, &b.IsDeleted, &crAt, &upAt,
		); err != nil {
			return nil, err
		}
		b.CreatedAt = formatTime(crAt)
		b.UpdatedAt = formatTime(upAt)
		list = append(list, b)
	}
	return list, rows.Err()
}

func (r *FinanceRepository) ListBankAccountDropdown(ctx context.Context) ([]domain.DropdownOption, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, CONCAT(account_name, ' (', bank_name, ')') FROM bank_accounts WHERE status = 1 AND is_deleted = 0 ORDER BY account_name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.DropdownOption, 0)
	for rows.Next() {
		var d domain.DropdownOption
		if err := rows.Scan(&d.ID, &d.Label); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (r *FinanceRepository) TotalBankBalance(ctx context.Context) (float64, error) {
	var total float64
	err := r.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(current_balance), 0) FROM bank_accounts WHERE status = 1 AND is_deleted = 0`).Scan(&total)
	return total, err
}

func (r *FinanceRepository) FindBankAccountByRef(ctx context.Context, ref string) (*domain.BankAccount, error) {
	var b domain.BankAccount
	var crAt, upAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, account_name, bank_name, account_number, account_type, current_balance, currency,
		        status, COALESCE(notes,''), is_deleted, created_at, updated_at
		 FROM bank_accounts WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	).Scan(
		&b.ID, &b.AccountName, &b.BankName, &b.AccountNumber, &b.AccountType,
		&b.CurrentBalance, &b.Currency, &b.Status, &b.Notes, &b.IsDeleted, &crAt, &upAt,
	)
	if err != nil {
		return nil, err
	}
	b.CreatedAt = formatTime(crAt)
	b.UpdatedAt = formatTime(upAt)
	return &b, nil
}

func (r *FinanceRepository) CreateBankAccount(ctx context.Context, b domain.BankAccount) (*domain.BankAccount, error) {
	now := time.Now().UTC()
	if b.AccountType == "" {
		b.AccountType = "checking"
	}
	if b.Currency == "" {
		b.Currency = "LKR"
	}
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO bank_accounts (ref, account_name, bank_name, account_number, account_type, current_balance, currency, status, notes, is_deleted, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), b.AccountName, b.BankName, b.AccountNumber, b.AccountType, b.CurrentBalance, b.Currency, boolToTinyInt(b.Status), emptyToNull(b.Notes), now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "bank_accounts", id, auth.RefPrefixBankAccount)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindBankAccountByRef(ctx, createdRef)
}

func (r *FinanceRepository) UpdateBankAccount(ctx context.Context, ref string, b domain.BankAccount) (*domain.BankAccount, error) {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE bank_accounts SET account_name = ?, bank_name = ?, account_number = ?, account_type = ?, current_balance = ?, currency = ?, status = ?, notes = ?, updated_at = UTC_TIMESTAMP(3)
		 WHERE ref = ? AND is_deleted = 0`,
		b.AccountName, b.BankName, b.AccountNumber, b.AccountType, b.CurrentBalance, b.Currency, boolToTinyInt(b.Status), emptyToNull(b.Notes), ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindBankAccountByRef(ctx, ref)
}

func (r *FinanceRepository) UpdateBankAccountBalance(ctx context.Context, ref string, amount float64, op string) (*domain.BankAccount, error) {
	delta := amount
	if strings.EqualFold(op, "subtract") {
		delta = -amount
	}
	if _, err := r.db.ExecContext(ctx, `UPDATE bank_accounts SET current_balance = current_balance + ?, updated_at = UTC_TIMESTAMP(3) WHERE ref = ? AND is_deleted = 0`, delta, ref); err != nil {
		return nil, err
	}
	return r.FindBankAccountByRef(ctx, ref)
}

func (r *FinanceRepository) SoftDeleteBankAccount(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE bank_accounts SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, ref)
	return err
}

// ==================== Expense Categories ====================

func (r *FinanceRepository) ListExpenseCategories(ctx context.Context, catType string) ([]domain.ExpenseCategory, error) {
	where := "WHERE is_deleted = 0"
	var args []any
	if catType != "" {
		where += " AND LOWER(type) = ?"
		args = append(args, strings.ToLower(catType))
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, name, COALESCE(description,''), type, status, is_deleted, created_at, updated_at
		 FROM expense_categories `+where+` ORDER BY name ASC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.ExpenseCategory, 0)
	for rows.Next() {
		var ec domain.ExpenseCategory
		var crAt, upAt sql.NullTime
		if err := rows.Scan(&ec.ID, &ec.Name, &ec.Description, &ec.Type, &ec.Status, &ec.IsDeleted, &crAt, &upAt); err != nil {
			return nil, err
		}
		ec.CreatedAt = formatTime(crAt)
		ec.UpdatedAt = formatTime(upAt)
		list = append(list, ec)
	}
	return list, rows.Err()
}

func (r *FinanceRepository) FindExpenseCategoryByRef(ctx context.Context, ref string) (*domain.ExpenseCategory, error) {
	var ec domain.ExpenseCategory
	var crAt, upAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, name, COALESCE(description,''), type, status, is_deleted, created_at, updated_at
		 FROM expense_categories WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	).Scan(&ec.ID, &ec.Name, &ec.Description, &ec.Type, &ec.Status, &ec.IsDeleted, &crAt, &upAt)
	if err != nil {
		return nil, err
	}
	ec.CreatedAt = formatTime(crAt)
	ec.UpdatedAt = formatTime(upAt)
	return &ec, nil
}

func (r *FinanceRepository) CreateExpenseCategory(ctx context.Context, ec domain.ExpenseCategory) (*domain.ExpenseCategory, error) {
	now := time.Now().UTC()
	if ec.Type == "" {
		ec.Type = "expense"
	}
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO expense_categories (ref, name, description, type, status, is_deleted, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), ec.Name, emptyToNull(ec.Description), ec.Type, boolToTinyInt(ec.Status), now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "expense_categories", id, auth.RefPrefixExpenseCategory)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindExpenseCategoryByRef(ctx, createdRef)
}

func (r *FinanceRepository) UpdateExpenseCategory(ctx context.Context, ref string, ec domain.ExpenseCategory) (*domain.ExpenseCategory, error) {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE expense_categories SET name = ?, description = ?, type = ?, status = ?, updated_at = UTC_TIMESTAMP(3) WHERE ref = ? AND is_deleted = 0`,
		ec.Name, emptyToNull(ec.Description), ec.Type, boolToTinyInt(ec.Status), ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindExpenseCategoryByRef(ctx, ref)
}

func (r *FinanceRepository) SoftDeleteExpenseCategory(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE expense_categories SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, ref)
	return err
}

// ==================== Petty Cash / Expenses ====================

func (r *FinanceRepository) ListPettyCash(ctx context.Context, page, size int, status, expType, category, search, fromDate, toDate string) ([]domain.PettyCashEntry, int, error) {
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	where := "WHERE is_deleted = 0"
	var args []any
	if status != "" {
		where += " AND UPPER(status) = ?"
		args = append(args, strings.ToUpper(status))
	}
	if expType != "" {
		where += " AND LOWER(type) = ?"
		args = append(args, strings.ToLower(expType))
	}
	if category != "" {
		where += " AND (LOWER(COALESCE(category,'')) = ? OR COALESCE(category_ref,'') = ?)"
		args = append(args, strings.ToLower(category), category)
	}
	if search != "" {
		like := "%" + strings.ToLower(strings.TrimSpace(search)) + "%"
		where += " AND (LOWER(COALESCE(note,'')) LIKE ? OR LOWER(COALESCE(category,'')) LIKE ? OR LOWER(COALESCE(payee,'')) LIKE ? OR LOWER(COALESCE(voucher_no,'')) LIKE ?)"
		args = append(args, like, like, like, like)
	}
	if t := parseNullableTime(fromDate); t != nil {
		where += " AND COALESCE(expense_date, created_at) >= ?"
		args = append(args, t)
	}
	if t := parseNullableTime(toDate); t != nil {
		where += " AND COALESCE(expense_date, created_at) <= ?"
		args = append(args, t)
	}

	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM expenses `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * size
	queryArgs := append(append([]any{}, args...), size, offset)
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, expense_date, amount, COALESCE(attachment,''), COALESCE(category,''), COALESCE(category_ref,''),
		        COALESCE(sub_category,''), COALESCE(sub_category_ref,''), COALESCE(expense_for,''), COALESCE(note,''),
		        COALESCE(payment_method,''), COALESCE(payment_method_ref,''), COALESCE(bank_account_ref,''), COALESCE(bank_account_name,''),
		        type, status, COALESCE(voucher_no,''), COALESCE(payee,''), COALESCE(rejection_reason,''), COALESCE(stock_ref,''),
		        COALESCE(created_by,''), COALESCE(updated_by,''), COALESCE(reviewed_by,''), reviewed_at, is_deleted, created_at, updated_at
		 FROM expenses `+where+` ORDER BY COALESCE(expense_date, created_at) DESC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]domain.PettyCashEntry, 0)
	for rows.Next() {
		e, err := scanPettyCashRow(rows)
		if err != nil {
			return nil, 0, err
		}
		list = append(list, e)
	}
	return list, total, rows.Err()
}

func (r *FinanceRepository) FindPettyCashByRef(ctx context.Context, ref string) (*domain.PettyCashEntry, error) {
	row := r.db.QueryRowContext(
		ctx,
		`SELECT ref, expense_date, amount, COALESCE(attachment,''), COALESCE(category,''), COALESCE(category_ref,''),
		        COALESCE(sub_category,''), COALESCE(sub_category_ref,''), COALESCE(expense_for,''), COALESCE(note,''),
		        COALESCE(payment_method,''), COALESCE(payment_method_ref,''), COALESCE(bank_account_ref,''), COALESCE(bank_account_name,''),
		        type, status, COALESCE(voucher_no,''), COALESCE(payee,''), COALESCE(rejection_reason,''), COALESCE(stock_ref,''),
		        COALESCE(created_by,''), COALESCE(updated_by,''), COALESCE(reviewed_by,''), reviewed_at, is_deleted, created_at, updated_at
		 FROM expenses WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	)
	e, err := scanPettyCashRow(row)
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func scanPettyCashRow(s scanner) (domain.PettyCashEntry, error) {
	var e domain.PettyCashEntry
	var expDt, revDt, crAt, upAt sql.NullTime
	err := s.Scan(
		&e.ID, &expDt, &e.Amount, &e.Attachment, &e.Category, &e.CategoryID,
		&e.SubCategory, &e.SubCategoryID, &e.For, &e.Note,
		&e.PaymentMethod, &e.PaymentMethodID, &e.BankAccountID, &e.BankAccountName,
		&e.Type, &e.Status, &e.VoucherNo, &e.Payee, &e.RejectionReason, &e.StockID,
		&e.CreatedBy, &e.UpdatedBy, &e.ReviewedBy, &revDt, &e.IsDeleted, &crAt, &upAt,
	)
	if err != nil {
		return e, err
	}
	e.Date = formatTime(expDt)
	if e.Date == "" {
		e.Date = formatTime(crAt)
	}
	e.ReviewedAt = formatTime(revDt)
	e.CreatedAt = formatTime(crAt)
	e.UpdatedAt = formatTime(upAt)
	return e, nil
}

func (r *FinanceRepository) CreatePettyCash(ctx context.Context, e domain.PettyCashEntry) (*domain.PettyCashEntry, error) {
	now := time.Now().UTC()
	expDate := parseNullableTime(e.Date)
	if expDate == nil {
		expDate = now
	}
	if e.Type == "" {
		e.Type = "expense"
	}
	if e.Status == "" {
		e.Status = "APPROVED"
	}
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO expenses (
			    ref, expense_date, amount, attachment, category, category_ref,
			    sub_category, sub_category_ref, expense_for, note, payment_method, payment_method_ref,
			    bank_account_ref, bank_account_name, type, status, voucher_no, payee, rejection_reason,
			    stock_ref, created_by, updated_by, is_deleted, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), expDate, e.Amount, emptyToNull(e.Attachment), emptyToNull(e.Category), emptyToNull(e.CategoryID),
			emptyToNull(e.SubCategory), emptyToNull(e.SubCategoryID), emptyToNull(e.For), emptyToNull(e.Note),
			emptyToNull(e.PaymentMethod), emptyToNull(e.PaymentMethodID), emptyToNull(e.BankAccountID), emptyToNull(e.BankAccountName),
			e.Type, e.Status, emptyToNull(e.VoucherNo), emptyToNull(e.Payee), emptyToNull(e.RejectionReason),
			emptyToNull(e.StockID), emptyToNull(e.CreatedBy), emptyToNull(e.UpdatedBy), now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "expenses", id, auth.RefPrefixExpense)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindPettyCashByRef(ctx, createdRef)
}

func (r *FinanceRepository) UpdatePettyCash(ctx context.Context, ref string, e domain.PettyCashEntry) (*domain.PettyCashEntry, error) {
	expDate := parseNullableTime(e.Date)
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE expenses SET
		    expense_date = COALESCE(?, expense_date), amount = ?, attachment = ?, category = ?, category_ref = ?,
		    sub_category = ?, sub_category_ref = ?, expense_for = ?, note = ?, payment_method = ?, payment_method_ref = ?,
		    bank_account_ref = ?, bank_account_name = ?, type = ?, status = ?, voucher_no = ?, payee = ?,
		    rejection_reason = ?, stock_ref = ?, updated_by = ?, updated_at = UTC_TIMESTAMP(3)
		 WHERE ref = ? AND is_deleted = 0`,
		expDate, e.Amount, emptyToNull(e.Attachment), emptyToNull(e.Category), emptyToNull(e.CategoryID),
		emptyToNull(e.SubCategory), emptyToNull(e.SubCategoryID), emptyToNull(e.For), emptyToNull(e.Note),
		emptyToNull(e.PaymentMethod), emptyToNull(e.PaymentMethodID), emptyToNull(e.BankAccountID), emptyToNull(e.BankAccountName),
		e.Type, e.Status, emptyToNull(e.VoucherNo), emptyToNull(e.Payee), emptyToNull(e.RejectionReason),
		emptyToNull(e.StockID), emptyToNull(e.UpdatedBy), ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindPettyCashByRef(ctx, ref)
}

func (r *FinanceRepository) ReviewPettyCash(ctx context.Context, ref, status, reviewer, reason string) (*domain.PettyCashEntry, error) {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE expenses SET status = ?, reviewed_by = ?, reviewed_at = UTC_TIMESTAMP(3), rejection_reason = COALESCE(?, rejection_reason), updated_by = ?, updated_at = UTC_TIMESTAMP(3)
		 WHERE ref = ? AND is_deleted = 0`,
		strings.ToUpper(status), reviewer, emptyToNull(reason), reviewer, ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindPettyCashByRef(ctx, ref)
}

func (r *FinanceRepository) SoftDeletePettyCash(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE expenses SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, ref)
	return err
}

// ==================== Supplier Invoices ====================

func (r *FinanceRepository) ListSupplierInvoices(ctx context.Context, supplierRef, status string) ([]domain.SupplierInvoice, error) {
	where := "WHERE is_deleted = 0"
	var args []any
	if supplierRef != "" {
		where += " AND supplier_ref = ?"
		args = append(args, supplierRef)
	}
	if status != "" {
		where += " AND UPPER(status) = ?"
		args = append(args, strings.ToUpper(status))
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, invoice_number, supplier_ref, COALESCE(supplier_name,''), COALESCE(purchase_order_ref,''),
		        issue_date, due_date, amount, paid_amount, balance, currency, status,
		        COALESCE(notes,''), COALESCE(attachment,''), is_deleted, COALESCE(created_by,''), created_at, updated_at
		 FROM supplier_invoices `+where+` ORDER BY created_at DESC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.SupplierInvoice, 0)
	for rows.Next() {
		inv, err := scanSupplierInvoiceRow(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, inv)
	}
	return list, rows.Err()
}

func (r *FinanceRepository) FindSupplierInvoiceByRef(ctx context.Context, ref string) (*domain.SupplierInvoice, error) {
	row := r.db.QueryRowContext(
		ctx,
		`SELECT ref, invoice_number, supplier_ref, COALESCE(supplier_name,''), COALESCE(purchase_order_ref,''),
		        issue_date, due_date, amount, paid_amount, balance, currency, status,
		        COALESCE(notes,''), COALESCE(attachment,''), is_deleted, COALESCE(created_by,''), created_at, updated_at
		 FROM supplier_invoices WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	)
	inv, err := scanSupplierInvoiceRow(row)
	if err != nil {
		return nil, err
	}
	return &inv, nil
}

func scanSupplierInvoiceRow(s scanner) (domain.SupplierInvoice, error) {
	var inv domain.SupplierInvoice
	var issDt, dueDt, crAt, upAt sql.NullTime
	err := s.Scan(
		&inv.ID, &inv.InvoiceNumber, &inv.SupplierID, &inv.SupplierName, &inv.PurchaseOrderID,
		&issDt, &dueDt, &inv.Amount, &inv.PaidAmount, &inv.Balance, &inv.Currency, &inv.Status,
		&inv.Notes, &inv.Attachment, &inv.IsDeleted, &inv.CreatedBy, &crAt, &upAt,
	)
	if err != nil {
		return inv, err
	}
	inv.IssueDate = formatDateString(issDt)
	inv.DueDate = formatDateString(dueDt)
	inv.CreatedAt = formatTime(crAt)
	inv.UpdatedAt = formatTime(upAt)
	return inv, nil
}

func (r *FinanceRepository) CreateSupplierInvoice(ctx context.Context, inv domain.SupplierInvoice) (*domain.SupplierInvoice, error) {
	now := time.Now().UTC()
	var supID, poID any
	if inv.SupplierID != "" {
		var s uint64
		if r.db.QueryRowContext(ctx, `SELECT id FROM suppliers WHERE ref = ? LIMIT 1`, inv.SupplierID).Scan(&s) == nil {
			supID = s
		}
	}
	if inv.PurchaseOrderID != "" {
		var p uint64
		if r.db.QueryRowContext(ctx, `SELECT id FROM purchase_orders WHERE ref = ? LIMIT 1`, inv.PurchaseOrderID).Scan(&p) == nil {
			poID = p
		}
	}
	if inv.Currency == "" {
		inv.Currency = "LKR"
	}
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO supplier_invoices (
			    ref, invoice_number, supplier_id, supplier_ref, supplier_name, purchase_order_id, purchase_order_ref,
			    issue_date, due_date, amount, paid_amount, balance, currency, status, notes, attachment,
			    is_deleted, created_by, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
			auth.NewTempRef(), inv.InvoiceNumber, supID, inv.SupplierID, emptyToNull(inv.SupplierName), poID, emptyToNull(inv.PurchaseOrderID),
			parseNullableTime(inv.IssueDate), parseNullableTime(inv.DueDate),
			inv.Amount, inv.PaidAmount, inv.Balance, inv.Currency, inv.Status,
			emptyToNull(inv.Notes), emptyToNull(inv.Attachment), emptyToNull(inv.CreatedBy), now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "supplier_invoices", id, auth.RefPrefixSupplierInvoice)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindSupplierInvoiceByRef(ctx, createdRef)
}

func (r *FinanceRepository) UpdateSupplierInvoice(ctx context.Context, ref string, inv domain.SupplierInvoice) (*domain.SupplierInvoice, error) {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE supplier_invoices SET
		    invoice_number = ?, supplier_ref = ?, supplier_name = ?, purchase_order_ref = ?,
		    issue_date = COALESCE(?, issue_date), due_date = COALESCE(?, due_date),
		    amount = ?, paid_amount = ?, balance = ?, currency = ?, status = ?, notes = ?, attachment = ?,
		    updated_at = UTC_TIMESTAMP(3)
		 WHERE ref = ? AND is_deleted = 0`,
		inv.InvoiceNumber, inv.SupplierID, emptyToNull(inv.SupplierName), emptyToNull(inv.PurchaseOrderID),
		parseNullableTime(inv.IssueDate), parseNullableTime(inv.DueDate),
		inv.Amount, inv.PaidAmount, inv.Balance, inv.Currency, inv.Status, emptyToNull(inv.Notes), emptyToNull(inv.Attachment),
		ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindSupplierInvoiceByRef(ctx, ref)
}

func (r *FinanceRepository) SoftDeleteSupplierInvoice(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE supplier_invoices SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, ref)
	return err
}

func (r *FinanceRepository) RecordInvoicePaymentTx(ctx context.Context, invRef string, amount float64, bankAccountRef, notes, actorRef string) (*domain.SupplierInvoice, error) {
	now := time.Now().UTC()
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var invNum string
		var total, paid float64
		if err := tx.QueryRowContext(
			ctx,
			`SELECT invoice_number, amount, paid_amount FROM supplier_invoices WHERE ref = ? AND is_deleted = 0 FOR UPDATE`,
			invRef,
		).Scan(&invNum, &total, &paid); err != nil {
			return err
		}

		newPaid := paid + amount
		newBal := total - newPaid
		if newBal < 0 {
			return fmt.Errorf("payment_exceeds_balance")
		}
		newStatus := "PARTIAL"
		if newBal <= 0 {
			newStatus = "PAID"
			newBal = 0
		}

		var bankName string
		payMethod := "cash"
		if bankAccountRef != "" {
			if err := tx.QueryRowContext(ctx, `SELECT account_name FROM bank_accounts WHERE ref = ? AND is_deleted = 0 FOR UPDATE`, bankAccountRef).Scan(&bankName); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE bank_accounts SET current_balance = current_balance - ?, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, amount, bankAccountRef); err != nil {
				return err
			}
			payMethod = "bank_transfer"
		}

		desc := strings.TrimSpace(notes)
		if desc == "" {
			desc = "Payment for Invoice #" + invNum
		}
		resPay, err := tx.ExecContext(
			ctx,
			`INSERT INTO payment_records (ref, type, amount, record_date, category, description, related_ref, related_collection, bank_account_ref, bank_account_name, payment_method, created_by, created_at)
			 VALUES (?, 'expense', ?, ?, 'Supplier Payment', ?, ?, 'supplier_invoices', ?, ?, ?, ?, ?)`,
			auth.NewTempRef(), amount, now, desc, invRef, emptyToNull(bankAccountRef), emptyToNull(bankName), payMethod, emptyToNull(actorRef), now,
		)
		if err != nil {
			return err
		}
		payID, _ := resPay.LastInsertId()
		if _, err := database.AssignRefTx(ctx, tx, "payment_records", payID, auth.RefPrefixPaymentRecord); err != nil {
			return err
		}

		_, err = tx.ExecContext(
			ctx,
			`UPDATE supplier_invoices SET paid_amount = ?, balance = ?, status = ?, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`,
			newPaid, newBal, newStatus, invRef,
		)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindSupplierInvoiceByRef(ctx, invRef)
}

// ==================== Payment Methods CRUD ====================

func (r *FinanceRepository) ListPaymentMethods(ctx context.Context) ([]domain.PaymentMethod, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, payment_id, name, COALESCE(description,''), fee, customer_fee, COALESCE(image_url,''), available, status, is_deleted, created_at, updated_at
		 FROM payment_methods WHERE is_deleted = 0 ORDER BY name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.PaymentMethod, 0)
	for rows.Next() {
		pm, err := scanPaymentMethodRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, pm)
	}
	return out, rows.Err()
}

func (r *FinanceRepository) FindPaymentMethodByRefOrID(ctx context.Context, idOrRef string) (*domain.PaymentMethod, error) {
	row := r.db.QueryRowContext(
		ctx,
		`SELECT ref, payment_id, name, COALESCE(description,''), fee, customer_fee, COALESCE(image_url,''), available, status, is_deleted, created_at, updated_at
		 FROM payment_methods WHERE (ref = ? OR LOWER(payment_id) = LOWER(?)) AND is_deleted = 0 LIMIT 1`,
		idOrRef, idOrRef,
	)
	pm, err := scanPaymentMethodRow(row)
	if err != nil {
		return nil, err
	}
	return &pm, nil
}

func scanPaymentMethodRow(s scanner) (domain.PaymentMethod, error) {
	var pm domain.PaymentMethod
	var availRaw []byte
	var crAt, upAt sql.NullTime
	err := s.Scan(&pm.ID, &pm.PaymentID, &pm.Name, &pm.Description, &pm.Fee, &pm.CustomerFee, &pm.ImageURL, &availRaw, &pm.Status, &pm.IsDeleted, &crAt, &upAt)
	if err != nil {
		return pm, err
	}
	pm.Available = []string{}
	unmarshalJSONSlice(availRaw, &pm.Available)
	pm.CreatedAt = formatTime(crAt)
	pm.UpdatedAt = formatTime(upAt)
	return pm, nil
}

func (r *FinanceRepository) CreatePaymentMethod(ctx context.Context, pm domain.PaymentMethod) (*domain.PaymentMethod, error) {
	now := time.Now().UTC()
	if len(pm.Available) == 0 {
		pm.Available = []string{"Store"}
	}
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO payment_methods (ref, payment_id, name, description, fee, customer_fee, image_url, available, status, is_deleted, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), pm.PaymentID, pm.Name, emptyToNull(pm.Description), pm.Fee, pm.CustomerFee, emptyToNull(pm.ImageURL),
			marshalJSONRequired(pm.Available, "[]"), boolToTinyInt(pm.Status), now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "payment_methods", id, auth.RefPrefixPaymentMethod)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.FindPaymentMethodByRefOrID(ctx, createdRef)
}

func (r *FinanceRepository) UpdatePaymentMethod(ctx context.Context, idOrRef string, pm domain.PaymentMethod) error {
	res, err := r.db.ExecContext(
		ctx,
		`UPDATE payment_methods SET payment_id = ?, name = ?, description = ?, fee = ?, customer_fee = ?, image_url = ?, available = ?, status = ?, updated_at = UTC_TIMESTAMP(3)
		 WHERE (ref = ? OR LOWER(payment_id) = LOWER(?)) AND is_deleted = 0`,
		pm.PaymentID, pm.Name, emptyToNull(pm.Description), pm.Fee, pm.CustomerFee, emptyToNull(pm.ImageURL),
		marshalJSONRequired(pm.Available, "[]"), boolToTinyInt(pm.Status), idOrRef, idOrRef,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (r *FinanceRepository) SoftDeletePaymentMethod(ctx context.Context, idOrRef string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE payment_methods SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ? OR LOWER(payment_id) = LOWER(?)`, idOrRef, idOrRef)
	return err
}

// ==================== Finance Dashboard Aggregation ====================

func (r *FinanceRepository) GetFinanceDashboard(ctx context.Context) (*domain.FinanceDashboardData, error) {
	out := &domain.FinanceDashboardData{
		RecentTransactions: []map[string]any{},
	}

	out.Cards.TotalBankBalance, _ = r.TotalBankBalance(ctx)
	_ = r.db.QueryRowContext(
		ctx,
		`SELECT COALESCE(SUM(balance), 0) FROM supplier_invoices WHERE is_deleted = 0 AND UPPER(status) IN ('PENDING','PARTIAL')`,
	).Scan(&out.Cards.TotalPayable)

	colombo := time.FixedZone("Asia/Colombo", 5*3600+30*60)
	nowLocal := time.Now().In(colombo)
	monthStartUTC := time.Date(nowLocal.Year(), nowLocal.Month(), 1, 0, 0, 0, 0, colombo).UTC()
	monthEndUTC := monthStartUTC.AddDate(0, 1, 0)

	cashFlowMap := make(map[string]*struct {
		income  float64
		expense float64
		ts      time.Time
	})
	addCashFlow := func(t time.Time, income, expense float64) {
		locT := t.In(colombo)
		key := locT.Format("Jan 02")
		entry, ok := cashFlowMap[key]
		if !ok {
			entry = &struct {
				income  float64
				expense float64
				ts      time.Time
			}{ts: time.Date(locT.Year(), locT.Month(), locT.Day(), 0, 0, 0, 0, colombo)}
			cashFlowMap[key] = entry
		}
		entry.income += income
		entry.expense += expense
	}

	// Orders income in current Colombo month
	ordRows, err := r.db.QueryContext(
		ctx,
		`SELECT total, created_at FROM orders
		 WHERE created_at >= ? AND created_at < ?
		   AND UPPER(payment_status) = 'PAID'
		   AND UPPER(status) NOT IN ('CANCELLED','CANCEL','REFUNDED','RETURNED')`,
		monthStartUTC, monthEndUTC,
	)
	if err == nil {
		defer ordRows.Close()
		for ordRows.Next() {
			var amt float64
			var dt time.Time
			if ordRows.Scan(&amt, &dt) == nil {
				out.Cards.MonthlyIncome += amt
				addCashFlow(dt, amt, 0)
			}
		}
	}

	catTotals := make(map[string]float64)

	// Petty cash in current Colombo month
	expRows, err := r.db.QueryContext(
		ctx,
		`SELECT amount, LOWER(type), COALESCE(category,'Uncategorized'), COALESCE(expense_date, created_at)
		 FROM expenses
		 WHERE is_deleted = 0 AND UPPER(COALESCE(status,'APPROVED')) = 'APPROVED'
		   AND COALESCE(expense_date, created_at) >= ? AND COALESCE(expense_date, created_at) < ?`,
		monthStartUTC, monthEndUTC,
	)
	if err == nil {
		defer expRows.Close()
		for expRows.Next() {
			var amt float64
			var typ, cat string
			var dt time.Time
			if expRows.Scan(&amt, &typ, &cat, &dt) == nil {
				if typ == "expense" {
					out.Cards.MonthlyExpenses += amt
					catTotals[cat] += amt
					addCashFlow(dt, 0, amt)
				} else if typ == "income" && cat != "Float Replenishment" {
					out.Cards.MonthlyIncome += amt
					addCashFlow(dt, amt, 0)
				}
			}
		}
	}

	// Supplier payment records in current Colombo month
	payRows, err := r.db.QueryContext(
		ctx,
		`SELECT amount, COALESCE(category,'Supplier Payment'), COALESCE(record_date, created_at)
		 FROM payment_records
		 WHERE COALESCE(record_date, created_at) >= ? AND COALESCE(record_date, created_at) < ?`,
		monthStartUTC, monthEndUTC,
	)
	if err == nil {
		defer payRows.Close()
		for payRows.Next() {
			var amt float64
			var cat string
			var dt time.Time
			if payRows.Scan(&amt, &cat, &dt) == nil {
				out.Cards.MonthlyExpenses += amt
				catTotals[cat] += amt
				addCashFlow(dt, 0, amt)
			}
		}
	}

	palette := []string{"#16a34a", "#10b981", "#34d399", "#059669", "#047857"}
	type catKV struct {
		cat string
		amt float64
	}
	var cats []catKV
	for k, v := range catTotals {
		cats = append(cats, catKV{cat: k, amt: v})
	}
	sort.Slice(cats, func(i, j int) bool { return cats[i].amt > cats[j].amt })
	if len(cats) > 5 {
		cats = cats[:5]
	}
	for i, c := range cats {
		out.ExpenseBreakdown = append(out.ExpenseBreakdown, struct {
			Category string  `json:"category"`
			Amount   float64 `json:"amount"`
			Color    string  `json:"color"`
		}{Category: c.cat, Amount: c.amt, Color: palette[i%len(palette)]})
	}

	type cfKV struct {
		date            string
		income, expense float64
		ts              time.Time
	}
	var cfs []cfKV
	for k, v := range cashFlowMap {
		cfs = append(cfs, cfKV{date: k, income: v.income, expense: v.expense, ts: v.ts})
	}
	sort.Slice(cfs, func(i, j int) bool { return cfs[i].ts.Before(cfs[j].ts) })
	for _, c := range cfs {
		out.CashFlow = append(out.CashFlow, struct {
			Date    string  `json:"date"`
			Income  float64 `json:"income"`
			Expense float64 `json:"expense"`
		}{Date: c.date, Income: c.income, Expense: c.expense})
	}

	// Recent 5 combined transactions (expenses + supplier payment records)
	type txEntry struct {
		ts   int64
		item map[string]any
	}
	var combined []txEntry
	r1, err := r.db.QueryContext(ctx, `SELECT ref, amount, type, COALESCE(category,''), COALESCE(note,''), COALESCE(expense_date, created_at) FROM expenses WHERE is_deleted = 0 ORDER BY COALESCE(expense_date, created_at) DESC LIMIT 5`)
	if err == nil {
		defer r1.Close()
		for r1.Next() {
			var ref, typ, cat, note string
			var amt float64
			var dt time.Time
			if r1.Scan(&ref, &amt, &typ, &cat, &note, &dt) == nil {
				if note == "" {
					note = "No Note"
				}
				combined = append(combined, txEntry{
					ts: dt.UnixMilli(),
					item: map[string]any{
						"id":       ref,
						"date":     dt.In(colombo).Format("02/01/2006"),
						"category": cat,
						"amount":   amt,
						"type":     typ,
						"note":     note,
					},
				})
			}
		}
	}
	r2, err := r.db.QueryContext(ctx, `SELECT ref, amount, COALESCE(category,'Supplier Payment'), COALESCE(description,'') , COALESCE(record_date, created_at) FROM payment_records ORDER BY COALESCE(record_date, created_at) DESC LIMIT 5`)
	if err == nil {
		defer r2.Close()
		for r2.Next() {
			var ref, cat, desc string
			var amt float64
			var dt time.Time
			if r2.Scan(&ref, &amt, &cat, &desc, &dt) == nil {
				combined = append(combined, txEntry{
					ts: dt.UnixMilli(),
					item: map[string]any{
						"id":       ref,
						"date":     dt.In(colombo).Format("02/01/2006"),
						"category": cat,
						"amount":   amt,
						"type":     "expense",
						"note":     desc,
					},
				})
			}
		}
	}
	sort.Slice(combined, func(i, j int) bool { return combined[i].ts > combined[j].ts })
	if len(combined) > 5 {
		combined = combined[:5]
	}
	for _, x := range combined {
		out.RecentTransactions = append(out.RecentTransactions, x.item)
	}
	return out, nil
}
