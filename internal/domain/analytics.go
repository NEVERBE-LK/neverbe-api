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
	Shipped    int `json:"shipped"`
	Delivered  int `json:"delivered"`
	Completed  int `json:"completed"`
	Cancelled  int `json:"cancelled"`
	Returned   int `json:"returned"`
	RefusedRTO int `json:"refusedRto"`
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
	Status         string  `json:"status,omitempty"`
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

// ==================== Daily Sales Summary ====================

type SalesSummaryRow struct {
	Date              string  `json:"date,omitempty"`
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

type SalesSummaryTotals struct {
	TotalOrders       int               `json:"totalOrders"`
	TotalSales        float64           `json:"totalSales"`
	TotalNetSales     float64           `json:"totalNetSales"`
	TotalCOGS         float64           `json:"totalCOGS"`
	TotalGrossProfit  float64           `json:"totalGrossProfit"`
	TotalGrossProfitM float64           `json:"totalGrossProfitMargin"`
	AverageOrderValue float64           `json:"averageOrderValue"`
	TotalShipping     float64           `json:"totalShipping"`
	TotalDiscount     float64           `json:"totalDiscount"`
	TotalTransactionF float64           `json:"totalTransactionFee"`
	TotalItemsSold    int               `json:"totalItemsSold"`
	Daily             []SalesSummaryRow `json:"daily,omitempty"`
}

type SalesSummaryEnvelope struct {
	Summary SalesSummaryTotals `json:"summary"`
}

// ==================== Cash Flow Report ====================

type CashFlowSummary struct {
	TotalInflow     float64 `json:"totalInflow"`
	TotalOutflow    float64 `json:"totalOutflow"`
	NetCashFlow     float64 `json:"netCashFlow"`
	SalesInflow     float64 `json:"salesInflow"`
	OtherInflow     float64 `json:"otherInflow"`
	ExpenseOutflow  float64 `json:"expenseOutflow"`
	SupplierOutflow float64 `json:"supplierOutflow"`
	RefundOutflow   float64 `json:"refundOutflow"`
}

type CashFlowMethodRow struct {
	Method string  `json:"method"`
	Amount float64 `json:"amount"`
	Count  int     `json:"count"`
}

type CashFlowDailyRow struct {
	Date    string  `json:"date"`
	Inflow  float64 `json:"inflow"`
	Outflow float64 `json:"outflow"`
	Net     float64 `json:"net"`
}

type CashFlowReport struct {
	Period   ReportPeriod        `json:"period"`
	Summary  CashFlowSummary     `json:"summary"`
	ByMethod []CashFlowMethodRow `json:"byMethod"`
	Daily    []CashFlowDailyRow  `json:"daily"`
}

// ==================== Item Movement Report ====================

type ItemMovementSummary struct {
	TotalItems    int `json:"totalItems"`
	TotalSold     int `json:"totalSold"`
	TotalReceived int `json:"totalReceived"`
	TotalReturned int `json:"totalReturned"`
	TotalAdjusted int `json:"totalAdjusted"`
	TotalOnHand   int `json:"totalOnHand"`
}

type ItemMovementRow struct {
	ProductRef   string `json:"productRef"`
	ProductName  string `json:"productName"`
	VariantRef   string `json:"variantRef"`
	VariantName  string `json:"variantName"`
	Size         string `json:"size"`
	SoldQty      int    `json:"soldQty"`
	ReceivedQty  int    `json:"receivedQty"`
	ReturnedQty  int    `json:"returnedQty"`
	AdjustedQty  int    `json:"adjustedQty"`
	NetMovement  int    `json:"netMovement"`
	CurrentStock int    `json:"currentStock"`
}

type ItemMovementReport struct {
	Period  ReportPeriod        `json:"period"`
	Summary ItemMovementSummary `json:"summary"`
	Items   []ItemMovementRow   `json:"items"`
}

// ==================== Expense Breakdown Report ====================

type ExpenseReportSummary struct {
	TotalExpenses float64 `json:"totalExpenses"`
	TotalIncome   float64 `json:"totalIncome"`
	NetExpense    float64 `json:"netExpense"`
	Count         int     `json:"count"`
}

type ExpenseCategoryRow struct {
	Category string  `json:"category"`
	Amount   float64 `json:"amount"`
	Count    int     `json:"count"`
	Share    float64 `json:"share"`
}

type ExpenseReportItem struct {
	Ref         string  `json:"ref"`
	Date        string  `json:"date"`
	Category    string  `json:"category"`
	Description string  `json:"description"`
	Type        string  `json:"type"`
	Amount      float64 `json:"amount"`
}

type ExpenseReport struct {
	Period     ReportPeriod         `json:"period"`
	Summary    ExpenseReportSummary `json:"summary"`
	ByCategory []ExpenseCategoryRow `json:"byCategory"`
	Items      []ExpenseReportItem  `json:"items"`
}

// ==================== Inventory Valuation Report ====================

type InventoryValuationSummary struct {
	TotalSKUs       int     `json:"totalSKUs"`
	TotalUnits      int     `json:"totalUnits"`
	TotalCostValue  float64 `json:"totalCostValue"`
	TotalRetailVal  float64 `json:"totalRetailValue"`
	PotentialProfit float64 `json:"potentialProfit"`
	MarginPct       float64 `json:"marginPct"`
}

type InventoryLocationSummary struct {
	StockRef    string  `json:"stockRef"`
	StockName   string  `json:"stockName"`
	Units       int     `json:"units"`
	CostValue   float64 `json:"costValue"`
	RetailValue float64 `json:"retailValue"`
}

type InventoryValuationItem struct {
	ProductRef   string  `json:"productRef"`
	ProductName  string  `json:"productName"`
	Category     string  `json:"category"`
	Brand        string  `json:"brand"`
	VariantName  string  `json:"variantName"`
	Size         string  `json:"size"`
	StockName    string  `json:"stockName"`
	Quantity     int     `json:"quantity"`
	BuyingPrice  float64 `json:"buyingPrice"`
	SellingPrice float64 `json:"sellingPrice"`
	CostValue    float64 `json:"costValue"`
	RetailValue  float64 `json:"retailValue"`
}

type InventoryValuationReport struct {
	Summary    InventoryValuationSummary  `json:"summary"`
	ByLocation []InventoryLocationSummary `json:"byLocation"`
	Items      []InventoryValuationItem   `json:"items"`
}

// ==================== AI Request / Response ====================

type GenerateDescriptionInput struct {
	Name      string   `json:"name"`
	Category  string   `json:"category"`
	Brand     string   `json:"brand"`
	Gender    []string `json:"gender"`
	Tags      []string `json:"tags"`
	MaxLength int      `json:"maxLength,omitempty"`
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
