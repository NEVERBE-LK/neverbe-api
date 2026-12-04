package domain

// BankAccount represents a financial bank account (`bank_accounts` table).
type BankAccount struct {
	ID             string  `json:"id"`
	AccountName    string  `json:"accountName"`
	BankName       string  `json:"bankName"`
	AccountNumber  string  `json:"accountNumber"`
	AccountType    string  `json:"accountType"`
	CurrentBalance float64 `json:"currentBalance"`
	Currency       string  `json:"currency"`
	Status         bool    `json:"status"`
	Notes          string  `json:"notes,omitempty"`
	IsDeleted      bool    `json:"isDeleted"`
	CreatedAt      string  `json:"createdAt"`
	UpdatedAt      string  `json:"updatedAt"`
}

// ExpenseCategory represents an income or expense category (`expense_categories` table).
type ExpenseCategory struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type"`
	Status      bool   `json:"status"`
	IsDeleted   bool   `json:"isDeleted"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

// SupplierInvoice represents a vendor payable invoice (`supplier_invoices` table).
type SupplierInvoice struct {
	ID              string  `json:"id"`
	InvoiceNumber   string  `json:"invoiceNumber"`
	SupplierID      string  `json:"supplierId"`
	SupplierName    string  `json:"supplierName,omitempty"`
	PurchaseOrderID string  `json:"purchaseOrderId,omitempty"`
	IssueDate       string  `json:"issueDate,omitempty"`
	DueDate         string  `json:"dueDate,omitempty"`
	Amount          float64 `json:"amount"`
	PaidAmount      float64 `json:"paidAmount"`
	Balance         float64 `json:"balance"`
	Currency        string  `json:"currency"`
	Status          string  `json:"status"`
	Notes           string  `json:"notes,omitempty"`
	Attachment      string  `json:"attachment,omitempty"`
	IsDeleted       bool    `json:"isDeleted"`
	CreatedBy       string  `json:"createdBy,omitempty"`
	CreatedAt       string  `json:"createdAt"`
	UpdatedAt       string  `json:"updatedAt"`
}

// InvoiceAgingSummary aggregates payables overdue and due within 7 days.
type InvoiceAgingSummary struct {
	Overdue      float64 `json:"overdue"`
	Due7Days     float64 `json:"due7Days"`
	TotalPayable float64 `json:"totalPayable"`
	Count        int     `json:"count"`
}

// PettyCashEntry represents a petty cash / expense transaction (`expenses` table).
type PettyCashEntry struct {
	ID              string  `json:"id"`
	Date            string  `json:"date"`
	Amount          float64 `json:"amount"`
	Attachment      string  `json:"attachment,omitempty"`
	Category        string  `json:"category,omitempty"`
	CategoryID      string  `json:"categoryId,omitempty"`
	SubCategory     string  `json:"subCategory,omitempty"`
	SubCategoryID   string  `json:"subCategoryId,omitempty"`
	For             string  `json:"for,omitempty"`
	Note            string  `json:"note,omitempty"`
	PaymentMethod   string  `json:"paymentMethod,omitempty"`
	PaymentMethodID string  `json:"paymentMethodId,omitempty"`
	BankAccountID   string  `json:"bankAccountId,omitempty"`
	BankAccountName string  `json:"bankAccountName,omitempty"`
	Type            string  `json:"type"`
	Status          string  `json:"status"`
	VoucherNo       string  `json:"voucherNo,omitempty"`
	Payee           string  `json:"payee,omitempty"`
	RejectionReason string  `json:"rejectionReason,omitempty"`
	StockID         string  `json:"stockId,omitempty"`
	CreatedBy       string  `json:"createdBy,omitempty"`
	UpdatedBy       string  `json:"updatedBy,omitempty"`
	ReviewedBy      string  `json:"reviewedBy,omitempty"`
	ReviewedAt      string  `json:"reviewedAt,omitempty"`
	IsDeleted       bool    `json:"isDeleted"`
	CreatedAt       string  `json:"createdAt"`
	UpdatedAt       string  `json:"updatedAt"`
}

// PaymentMethod represents a configured store/website payment method (`payment_methods` table).
type PaymentMethod struct {
	ID          string   `json:"id"`
	PaymentID   string   `json:"paymentId"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Fee         float64  `json:"fee"`
	CustomerFee float64  `json:"customerFee"`
	ImageURL    string   `json:"imageUrl,omitempty"`
	Available   []string `json:"available"`
	Status      bool     `json:"status"`
	IsDeleted   bool     `json:"isDeleted"`
	CreatedAt   string   `json:"createdAt"`
	UpdatedAt   string   `json:"updatedAt"`
}

// FinanceDashboardData matches GET /api/v1/erp/finance/dashboard response contract.
type FinanceDashboardData struct {
	Cards struct {
		TotalBankBalance float64 `json:"totalBankBalance"`
		TotalPayable     float64 `json:"totalPayable"`
		MonthlyExpenses  float64 `json:"monthlyExpenses"`
		MonthlyIncome    float64 `json:"monthlyIncome"`
	} `json:"cards"`
	ExpenseBreakdown []struct {
		Category string  `json:"category"`
		Amount   float64 `json:"amount"`
		Color    string  `json:"color"`
	} `json:"expenseBreakdown"`
	RecentTransactions []map[string]any `json:"recentTransactions"`
	CashFlow           []struct {
		Date    string  `json:"date"`
		Income  float64 `json:"income"`
		Expense float64 `json:"expense"`
	} `json:"cashFlow"`
}
