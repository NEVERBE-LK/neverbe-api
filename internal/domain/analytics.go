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
