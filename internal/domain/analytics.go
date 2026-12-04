package domain

// DashboardOverview holds aggregate sales and profit metrics for a time window.
type DashboardOverview struct {
	TotalOrders     int     `json:"totalOrders"`
	TotalGrossSales float64 `json:"totalGrossSales"`
	TotalNetSales   float64 `json:"totalNetSales"`
	TotalShipping   float64 `json:"totalShipping"`
	TotalDiscount   float64 `json:"totalDiscount"`
	TotalBuyingCost float64 `json:"totalBuyingCost"`
	TotalFees       float64 `json:"totalFees"`
	TotalProfit     float64 `json:"totalProfit"`
}

// MonthlyComparisonMetrics holds month-level totals.
type MonthlyComparisonMetrics struct {
	Orders  int     `json:"orders"`
	Revenue float64 `json:"revenue"`
	Profit  float64 `json:"profit"`
}

// MonthlyComparison compares current month vs prior month performance.
type MonthlyComparison struct {
	CurrentMonth     MonthlyComparisonMetrics `json:"currentMonth"`
	LastMonth        MonthlyComparisonMetrics `json:"lastMonth"`
	PercentageChange MonthlyComparisonMetrics `json:"percentageChange"`
}

// YearlySalesPerformance holds monthly order counts split by channel.
type YearlySalesPerformance struct {
	Website []int `json:"website"`
	Store   []int `json:"store"`
	Year    int   `json:"year"`
}

// OrderStatusDistribution counts orders by fulfillment status.
type OrderStatusDistribution struct {
	Pending    int `json:"pending"`
	Processing int `json:"processing"`
	Completed  int `json:"completed"`
	Cancelled  int `json:"cancelled"`
}

// ProfitMargins holds margin percentages and average order value.
type ProfitMargins struct {
	GrossMargin     float64 `json:"grossMargin"`
	NetMargin       float64 `json:"netMargin"`
	OperatingMargin float64 `json:"operatingMargin"`
	AvgOrderValue   float64 `json:"avgOrderValue"`
}

// RevenueByCategoryItem summarizes revenue share per product category.
type RevenueByCategoryItem struct {
	Category   string  `json:"category"`
	Revenue    float64 `json:"revenue"`
	Orders     int     `json:"orders"`
	Percentage float64 `json:"percentage"`
}

// LowStockAlertItem represents an inventory SKU below threshold.
type LowStockAlertItem struct {
	ProductID    string `json:"productId"`
	ProductName  string `json:"productName"`
	VariantName  string `json:"variantName"`
	Size         string `json:"size"`
	CurrentStock int    `json:"currentStock"`
	Thumbnail    string `json:"thumbnail,omitempty"`
}

// RecentOrderItem summarizes a recent order for the dashboard table.
type RecentOrderItem struct {
	OrderID        string  `json:"orderId"`
	PaymentStatus  string  `json:"paymentStatus"`
	CustomerName   string  `json:"customerName"`
	GrossAmount    float64 `json:"grossAmount"`
	DiscountAmount float64 `json:"discountAmount"`
	NetAmount      float64 `json:"netAmount"`
	CreatedAt      string  `json:"createdAt"`
}

// DashboardSummary bundles all widgets returned by GET /erp/dashboard/summary.
type DashboardSummary struct {
	Daily                   DashboardOverview       `json:"daily"`
	MonthlyComparison       MonthlyComparison       `json:"monthlyComparison"`
	YearlyPerformance       YearlySalesPerformance  `json:"yearlyPerformance"`
	OrderStatusDistribution OrderStatusDistribution `json:"orderStatusDistribution"`
	ProfitMargins           ProfitMargins           `json:"profitMargins"`
	RevenueByCategory       []RevenueByCategoryItem `json:"revenueByCategory"`
	PopularItems            []PopularItem           `json:"popularItems"`
	LowStock                []LowStockAlertItem     `json:"lowStock"`
	RecentOrders            []RecentOrderItem       `json:"recentOrders"`
}

// ReportPeriod identifies a normalized YYYY-MM-DD report date range.
type ReportPeriod struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// ==================== Expense Report ====================

type ExpenseReportRow struct {
	ID          string  `json:"id"`
	Date        string  `json:"date"`
	Category    string  `json:"category"`
	Description string  `json:"description"`
	Amount      float64 `json:"amount"`
	Status      string  `json:"status"`
}

type ExpenseCategoryBreakdown struct {
	Category   string  `json:"category"`
	Amount     float64 `json:"amount"`
	Percentage float64 `json:"percentage"`
}

type ExpenseReportSummary struct {
	Total      float64                    `json:"total"`
	ByCategory []ExpenseCategoryBreakdown `json:"byCategory"`
	Count      int                        `json:"count"`
}

type ExpenseReport struct {
	Period   ReportPeriod         `json:"period"`
	Expenses []ExpenseReportRow   `json:"expenses"`
	Summary  ExpenseReportSummary `json:"summary"`
}

// ==================== Tax Report ====================

type TaxTransactionRow struct {
	Date          string  `json:"date"`
	OrderID       string  `json:"orderId"`
	OrderTotal    float64 `json:"orderTotal"`
	TaxableAmount float64 `json:"taxableAmount"`
	TaxCollected  float64 `json:"taxCollected"`
}

type TaxReportSummary struct {
	TotalOrders        int     `json:"totalOrders"`
	TotalSales         float64 `json:"totalSales"`
	TotalTaxableAmount float64 `json:"totalTaxableAmount"`
	TotalTaxCollected  float64 `json:"totalTaxCollected"`
	EffectiveTaxRate   float64 `json:"effectiveTaxRate"`
}

type TaxSettingsBrief struct {
	TaxEnabled bool    `json:"taxEnabled"`
	TaxName    string  `json:"taxName"`
	TaxRate    float64 `json:"taxRate"`
}

type TaxReport struct {
	Period       ReportPeriod        `json:"period"`
	Transactions []TaxTransactionRow `json:"transactions"`
	Summary      TaxReportSummary    `json:"summary"`
	TaxSettings  TaxSettingsBrief    `json:"taxSettings"`
}

// ==================== Customer Analytics ====================

type CustomerAnalyticsOverview struct {
	TotalCustomers     int     `json:"totalCustomers"`
	NewCustomers       int     `json:"newCustomers"`
	ReturningCustomers int     `json:"returningCustomers"`
	AverageOrderValue  float64 `json:"averageOrderValue"`
	OrdersPerCustomer  float64 `json:"ordersPerCustomer"`
}

type TopCustomerRow struct {
	Name        string  `json:"name"`
	Email       string  `json:"email"`
	Phone       string  `json:"phone"`
	TotalOrders int     `json:"totalOrders"`
	TotalSpent  float64 `json:"totalSpent"`
}

type AcquisitionSourceRow struct {
	Source     string  `json:"source"`
	Count      int     `json:"count"`
	Percentage float64 `json:"percentage"`
}

type CustomerAnalyticsReport struct {
	Period              ReportPeriod              `json:"period"`
	Overview            CustomerAnalyticsOverview `json:"overview"`
	TopCustomers        []TopCustomerRow          `json:"topCustomers"`
	AcquisitionBySource []AcquisitionSourceRow    `json:"acquisitionBySource"`
}

// ==================== Cash Flow ====================

type CashFlowDailyRow struct {
	Date            string  `json:"date"`
	Orders          int     `json:"orders"`
	CashIn          float64 `json:"cashIn"`
	TransactionFees float64 `json:"transactionFees"`
	Expenses        float64 `json:"expenses"`
	NetCashFlow     float64 `json:"netCashFlow"`
}

type CashFlowMethodRow struct {
	Method string  `json:"method"`
	Total  float64 `json:"total"`
	Fee    float64 `json:"fee"`
	Orders int     `json:"orders"`
}

type CashFlowSummary struct {
	TotalOrders          int                 `json:"totalOrders"`
	TotalCashIn          float64             `json:"totalCashIn"`
	TotalTransactionFees float64             `json:"totalTransactionFees"`
	TotalExpenses        float64             `json:"totalExpenses"`
	TotalNetCashFlow     float64             `json:"totalNetCashFlow"`
	ByMethod             []CashFlowMethodRow `json:"byMethod"`
	Daily                []CashFlowDailyRow  `json:"daily"`
}

type CashFlowReport struct {
	Summary CashFlowSummary `json:"summary"`
}

// ==================== Revenue Reports ====================

type RevenuePeriodRow struct {
	Date                string  `json:"date,omitempty"`
	Month               string  `json:"month,omitempty"`
	Year                int     `json:"year,omitempty"`
	TotalSales          float64 `json:"totalSales"`
	TotalNetSales       float64 `json:"totalNetSales"`
	TotalCOGS           float64 `json:"totalCOGS"`
	TotalOrders         int     `json:"totalOrders"`
	TotalDiscount       float64 `json:"totalDiscount"`
	TotalTransactionFee float64 `json:"totalTransactionFee"`
	TotalExpenses       float64 `json:"totalExpenses"`
	TotalOtherIncome    float64 `json:"totalOtherIncome"`
	GrossProfit         float64 `json:"grossProfit"`
	GrossProfitMargin   float64 `json:"grossProfitMargin"`
	NetProfit           float64 `json:"netProfit"`
	NetProfitMargin     float64 `json:"netProfitMargin"`
}

type YearlyRevenueSummary struct {
	TotalSales          float64 `json:"totalSales"`
	TotalNetSales       float64 `json:"totalNetSales"`
	TotalCOGS           float64 `json:"totalCOGS"`
	TotalOrders         int     `json:"totalOrders"`
	TotalDiscount       float64 `json:"totalDiscount"`
	TotalTransactionFee float64 `json:"totalTransactionFee"`
	TotalExpenses       float64 `json:"totalExpenses"`
	TotalOtherIncome    float64 `json:"totalOtherIncome"`
	OverallGrossProfit  float64 `json:"overallGrossProfit"`
	OverallGrossMargin  float64 `json:"overallGrossMargin"`
	OverallNetProfit    float64 `json:"overallNetProfit"`
	OverallNetMargin    float64 `json:"overallNetMargin"`
	GrossProfit         float64 `json:"grossProfit"`
	GrossProfitMargin   float64 `json:"grossProfitMargin"`
	NetProfit           float64 `json:"netProfit"`
	NetProfitMargin     float64 `json:"netProfitMargin"`
}

type DailyRevenueReport struct {
	Daily   []RevenuePeriodRow `json:"daily"`
	Summary RevenuePeriodRow   `json:"summary"`
}

type MonthlyRevenueReport struct {
	Monthly []RevenuePeriodRow `json:"monthly"`
	Summary RevenuePeriodRow   `json:"summary"`
}

type YearlyRevenueReport struct {
	Yearly  []RevenuePeriodRow   `json:"yearly"`
	Summary YearlyRevenueSummary `json:"summary"`
}

// ==================== Profit & Loss ====================

type PNLRevenue struct {
	GrossSales     float64 `json:"grossSales"`
	Discounts      float64 `json:"discounts"`
	NetSales       float64 `json:"netSales"`
	ShippingIncome float64 `json:"shippingIncome"`
	OtherIncome    float64 `json:"otherIncome"`
	TotalRevenue   float64 `json:"totalRevenue"`
}

type PNLCOGS struct {
	ProductCost  float64 `json:"productCost"`
	ShippingCost float64 `json:"shippingCost"`
	TotalCOGS    float64 `json:"totalCOGS"`
}

type PNLCategoryExpense struct {
	Category string  `json:"category"`
	Amount   float64 `json:"amount"`
}

type PNLOperatingExpenses struct {
	ByCategory    []PNLCategoryExpense `json:"byCategory"`
	TotalExpenses float64              `json:"totalExpenses"`
}

type PNLOtherExpenses struct {
	TransactionFees float64 `json:"transactionFees"`
	OtherFees       float64 `json:"otherFees"`
	TotalOther      float64 `json:"totalOther"`
}

type ProfitLossReport struct {
	Period            ReportPeriod         `json:"period"`
	Revenue           PNLRevenue           `json:"revenue"`
	CostOfGoodsSold   PNLCOGS              `json:"costOfGoodsSold"`
	GrossProfit       float64              `json:"grossProfit"`
	GrossProfitMargin float64              `json:"grossProfitMargin"`
	OperatingExpenses PNLOperatingExpenses `json:"operatingExpenses"`
	OperatingIncome   float64              `json:"operatingIncome"`
	OtherExpenses     PNLOtherExpenses     `json:"otherExpenses"`
	NetProfit         float64              `json:"netProfit"`
	NetProfitMargin   float64              `json:"netProfitMargin"`
}

// ==================== Stock Reports ====================

type StockReportItem struct {
	ID          string  `json:"id"`
	ProductID   string  `json:"productId"`
	ProductName string  `json:"productName"`
	VariantID   string  `json:"variantId"`
	VariantName string  `json:"variantName"`
	Size        string  `json:"size"`
	StockID     string  `json:"stockId"`
	StockName   string  `json:"stockName"`
	Quantity    int     `json:"quantity"`
	Threshold   int     `json:"threshold,omitempty"`
	BuyingPrice float64 `json:"buyingPrice,omitempty"`
	Valuation   float64 `json:"valuation,omitempty"`
}

type StockReportSummary struct {
	TotalProducts  int     `json:"totalProducts"`
	TotalQuantity  int     `json:"totalQuantity"`
	TotalValuation float64 `json:"totalValuation"`
}

type StockReport struct {
	Stock   []StockReportItem  `json:"stock"`
	Summary StockReportSummary `json:"summary"`
}

// ==================== Sales Reports ====================

type SalesSummaryRow struct {
	Date              string  `json:"date,omitempty"`
	Month             string  `json:"month,omitempty"`
	Year              int     `json:"year,omitempty"`
	Orders            int     `json:"orders"`
	Sales             float64 `json:"sales"`
	NetSales          float64 `json:"netSales"`
	COGS              float64 `json:"cogs"`
	GrossProfit       float64 `json:"grossProfit"`
	GrossProfitMargin float64 `json:"grossProfitMargin"`
	AverageOrderValue float64 `json:"averageOrderValue"`
	Shipping          float64 `json:"shipping"`
	Discount          float64 `json:"discount"`
	TransactionFee    float64 `json:"transactionFee"`
	ItemsSold         int     `json:"itemsSold"`
}

type SalesYearlyBucket struct {
	SalesSummaryRow
	Monthly []SalesSummaryRow `json:"monthly"`
}

type SalesSummaryTotals struct {
	TotalOrders       int                 `json:"totalOrders"`
	TotalSales        float64             `json:"totalSales"`
	TotalNetSales     float64             `json:"totalNetSales"`
	TotalCOGS         float64             `json:"totalCOGS"`
	TotalGrossProfit  float64             `json:"totalGrossProfit"`
	TotalGrossProfitM float64             `json:"totalGrossProfitMargin"`
	AverageOrderValue float64             `json:"averageOrderValue"`
	TotalShipping     float64             `json:"totalShipping"`
	TotalDiscount     float64             `json:"totalDiscount"`
	TotalTransactionF float64             `json:"totalTransactionFee"`
	TotalItemsSold    int                 `json:"totalItemsSold"`
	Daily             []SalesSummaryRow   `json:"daily,omitempty"`
	Monthly           []SalesSummaryRow   `json:"monthly,omitempty"`
	Yearly            []SalesYearlyBucket `json:"yearly,omitempty"`
}

type SalesSummaryEnvelope struct {
	Summary SalesSummaryTotals `json:"summary"`
}

type TopSellingProductRow struct {
	ProductID         string  `json:"productId"`
	Name              string  `json:"name"`
	VariantName       string  `json:"variantName"`
	Brand             string  `json:"brand"`
	Category          string  `json:"category"`
	TotalQuantity     int     `json:"totalQuantity"`
	TotalSales        float64 `json:"totalSales"`
	TotalNetSales     float64 `json:"totalNetSales"`
	TotalCOGS         float64 `json:"totalCOGS"`
	TotalGrossProfit  float64 `json:"totalGrossProfit"`
	GrossProfitMargin float64 `json:"grossProfitMargin"`
	TotalDiscount     float64 `json:"totalDiscount"`
}

type BrandSalesRow struct {
	Brand             string  `json:"brand"`
	TotalOrders       int     `json:"totalOrders"`
	TotalQuantity     int     `json:"totalQuantity"`
	TotalSales        float64 `json:"totalSales"`
	TotalNetSales     float64 `json:"totalNetSales"`
	TotalCOGS         float64 `json:"totalCOGS"`
	TotalGrossProfit  float64 `json:"totalGrossProfit"`
	GrossProfitMargin float64 `json:"grossProfitMargin"`
	TotalDiscount     float64 `json:"totalDiscount"`
}

type CategorySalesRow struct {
	Category          string  `json:"category"`
	TotalOrders       int     `json:"totalOrders"`
	TotalQuantity     int     `json:"totalQuantity"`
	TotalSales        float64 `json:"totalSales"`
	TotalNetSales     float64 `json:"totalNetSales"`
	TotalCOGS         float64 `json:"totalCOGS"`
	TotalGrossProfit  float64 `json:"totalGrossProfit"`
	GrossProfitMargin float64 `json:"grossProfitMargin"`
	TotalDiscount     float64 `json:"totalDiscount"`
}

type PaymentMethodSalesRow struct {
	PaymentMethod string  `json:"paymentMethod"`
	TotalAmount   float64 `json:"totalAmount"`
	TotalOrders   int     `json:"totalOrders"`
	Transactions  int     `json:"transactions"`
}

type SalesVsDiscountRow struct {
	Period              string  `json:"period"`
	TotalOrders         int     `json:"totalOrders"`
	TotalSales          float64 `json:"totalSales"`
	TotalNetSales       float64 `json:"totalNetSales"`
	TotalDiscount       float64 `json:"totalDiscount"`
	TotalTransactionFee float64 `json:"totalTransactionFee"`
}

type RefundReturnRow struct {
	OrderID      string  `json:"orderId"`
	Status       string  `json:"status"`
	RefundAmount float64 `json:"refundAmount"`
	Restocked    bool    `json:"restocked"`
	RestockedAt  string  `json:"restockedAt,omitempty"`
	CreatedAt    string  `json:"createdAt"`
}

type RefundsReturnsReport struct {
	TotalOrders         int               `json:"totalOrders"`
	TotalRefundAmount   float64           `json:"totalRefundAmount"`
	TotalRestockedItems int               `json:"totalRestockedItems"`
	Items               []RefundReturnRow `json:"items"`
	Data                []RefundReturnRow `json:"data"`
}

// ==================== AI Request / Response ====================

type GenerateDescriptionInput struct {
	Name     string   `json:"name"`
	Category string   `json:"category"`
	Brand    string   `json:"brand"`
	Gender   []string `json:"gender"`
	Tags     []string `json:"tags"`
}

type SuggestAttributesInput struct {
	Name        string `json:"name"`
	Category    string `json:"category"`
	Brand       string `json:"brand"`
	Description string `json:"description"`
}

type SuggestAttributesOutput struct {
	Gender   []string `json:"gender"`
	Occasion []string `json:"occasion"`
	Style    []string `json:"style"`
	Season   []string `json:"season"`
	Fit      string   `json:"fit"`
	Material string   `json:"material"`
}
