package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"server/internal/apperror"
	"server/internal/config"
	"server/internal/domain"
	"server/internal/repository"
)

var slZone = time.FixedZone("Asia/Colombo", 5*3600+30*60)

const summaryCacheTTL = 15 * time.Second

// AnalyticsService provides ERP dashboard KPIs, analytical reports, and Gemini AI helpers.
type AnalyticsService struct {
	cfg         config.Config
	repo        *repository.AnalyticsRepository
	catalogRepo *repository.CatalogRepository
	httpClient  *http.Client

	cacheMu     sync.RWMutex
	cachedAt    time.Time
	cachedValue *domain.DashboardSummary
}

// NewAnalyticsService creates an AnalyticsService.
func NewAnalyticsService(cfg config.Config, repo *repository.AnalyticsRepository, catalogRepo *repository.CatalogRepository) *AnalyticsService {
	return &AnalyticsService{
		cfg:         cfg,
		repo:        repo,
		catalogRepo: catalogRepo,
		httpClient:  &http.Client{Timeout: 30 * time.Second},
	}
}

type orderEconomics struct {
	grossSale      float64
	netSale        float64
	discount       float64
	buyingCost     float64
	shippingFee    float64
	transactionFee float64
	fee            float64
	profit         float64
	itemsSold      int
}

func computeOrderEconomics(o repository.OrderAnalyticsRow) orderEconomics {
	var itemsGross, itemDiscounts, buyingCost float64
	var itemsSold int
	for _, it := range o.Items {
		qty := it.Quantity
		if qty <= 0 {
			qty = 0
		}
		itemsSold += qty
		itemsGross += it.Price * float64(qty)
		itemDiscounts += it.Discount * float64(qty)
		buyingCost += it.EffectiveBuyingPrice() * float64(qty)
	}

	var netSale float64
	if o.Total > 0 {
		netSale = math.Max(0, o.Total-o.ShippingFee-o.Fee)
	} else {
		for _, it := range o.Items {
			netSale += math.Max(0, it.Price-it.Discount) * float64(it.Quantity)
		}
	}

	orderLevelDiscount := o.Discount + o.CouponDiscount + o.PromotionDiscount
	discountFromGross := math.Max(0, itemsGross-netSale)
	discount := math.Max(discountFromGross, math.Max(itemDiscounts, orderLevelDiscount))
	grossSale := math.Max(itemsGross, netSale+discount)

	// Apply immutable Return adjustments (partial returns keep remaining order revenue; damaged items retain COGS expense)
	for _, ra := range o.ReturnAdjustments {
		netSale = math.Max(0, netSale-ra.ReturnTotal)
		grossSale = math.Max(0, grossSale-ra.ReturnTotal)
		buyingCost = math.Max(0, buyingCost-ra.RestockedCOGS)
		itemsSold -= ra.ReturnedUnits
	}
	// Apply immutable Exchange adjustments (original invoice stays intact; net revenue & COGS reflect the exchange delta)
	for _, ex := range o.ExchangeAdjustments {
		netSale = math.Max(0, netSale+ex.PriceDifference)
		grossSale = math.Max(0, grossSale+ex.PriceDifference)
		buyingCost = math.Max(0, buyingCost+ex.ReplacementCOGS-ex.RestockedCOGS)
		itemsSold += ex.NetUnits
	}
	if itemsSold < 0 {
		itemsSold = 0
	}

	profit := netSale + o.Fee - buyingCost - o.TransactionFeeCharge

	return orderEconomics{
		grossSale:      grossSale,
		netSale:        netSale,
		discount:       discount,
		buyingCost:     buyingCost,
		shippingFee:    o.ShippingFee,
		transactionFee: o.TransactionFeeCharge,
		fee:            o.Fee,
		profit:         profit,
		itemsSold:      itemsSold,
	}
}

func aggregateOverview(orders []repository.OrderAnalyticsRow) domain.DashboardOverview {
	var out domain.DashboardOverview
	var totalTxnFee float64
	for _, o := range orders {
		ec := computeOrderEconomics(o)
		out.TotalOrders++
		out.TotalGrossSales += ec.grossSale
		out.TotalNetSales += ec.netSale
		out.TotalShipping += ec.shippingFee
		out.TotalDiscount += ec.discount
		out.TotalBuyingCost += ec.buyingCost
		out.TotalFees += ec.fee
		totalTxnFee += ec.transactionFee
	}
	out.TotalProfit = out.TotalNetSales + out.TotalFees - out.TotalBuyingCost - totalTxnFee
	return out
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func nowSL() time.Time {
	return time.Now().In(slZone)
}

func slMonthBounds(year int, month time.Month) (time.Time, time.Time) {
	start := time.Date(year, month, 1, 0, 0, 0, 0, slZone)
	end := start.AddDate(0, 1, 0).Add(-time.Millisecond)
	return start.UTC(), end.UTC()
}

func slDayBounds(t time.Time) (time.Time, time.Time) {
	local := t.In(slZone)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, slZone)
	end := time.Date(local.Year(), local.Month(), local.Day(), 23, 59, 59, 999000000, slZone)
	return start.UTC(), end.UTC()
}

func parseReportRange(fromStr, toStr string) (time.Time, time.Time, time.Time, time.Time, error) {
	startLocal, err := parseFlexibleDateSL(fromStr, false)
	if err != nil {
		return time.Time{}, time.Time{}, time.Time{}, time.Time{}, apperror.BadRequest("Invalid 'from' date parameter")
	}
	endLocal, err := parseFlexibleDateSL(toStr, true)
	if err != nil {
		return time.Time{}, time.Time{}, time.Time{}, time.Time{}, apperror.BadRequest("Invalid 'to' date parameter")
	}
	return startLocal, endLocal, startLocal.UTC(), endLocal.UTC(), nil
}

func parseFlexibleDateSL(raw string, endOfDay bool) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, fmt.Errorf("empty date")
	}
	for _, layout := range []string{"2006-01-02", time.RFC3339Nano, time.RFC3339, "2006-01"} {
		if t, err := time.Parse(layout, raw); err == nil {
			y, m, d := t.Date()
			if layout == time.RFC3339 || layout == time.RFC3339Nano {
				y, m, d = t.In(slZone).Date()
			}
			if layout == "2006-01" && endOfDay {
				first := time.Date(y, m, 1, 0, 0, 0, 0, slZone)
				return first.AddDate(0, 1, 0).Add(-time.Millisecond), nil
			}
			if endOfDay {
				return time.Date(y, m, d, 23, 59, 59, 999000000, slZone), nil
			}
			return time.Date(y, m, d, 0, 0, 0, 0, slZone), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid date: %s", raw)
}

// ==================== Dashboard Methods ====================

func (s *AnalyticsService) GetDashboardSummary(ctx context.Context, refresh bool) (*domain.DashboardSummary, error) {
	if !refresh {
		s.cacheMu.RLock()
		if s.cachedValue != nil && time.Since(s.cachedAt) < summaryCacheTTL {
			val := s.cachedValue
			s.cacheMu.RUnlock()
			return val, nil
		}
		s.cacheMu.RUnlock()
	}

	now := nowSL()
	var (
		summary domain.DashboardSummary
		firstErr error
		errMu   sync.Mutex
		wg      sync.WaitGroup
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}

	wg.Add(9)
	go func() {
		defer wg.Done()
		v, err := s.GetDailySnapshot(ctx)
		recordErr(err)
		summary.Daily = v
	}()
	go func() {
		defer wg.Done()
		v, err := s.GetMonthlyComparison(ctx)
		recordErr(err)
		summary.MonthlyComparison = v
	}()
	go func() {
		defer wg.Done()
		v, err := s.GetYearlySalesPerformance(ctx, now.Year())
		recordErr(err)
		summary.YearlyPerformance = v
	}()
	go func() {
		defer wg.Done()
		v, err := s.GetOrderStatusDistribution(ctx)
		recordErr(err)
		summary.OrderStatusDistribution = v
	}()
	go func() {
		defer wg.Done()
		v, err := s.GetProfitMargins(ctx)
		recordErr(err)
		summary.ProfitMargins = v
	}()
	go func() {
		defer wg.Done()
		v, err := s.GetRevenueByCategory(ctx)
		recordErr(err)
		summary.RevenueByCategory = v
	}()
	go func() {
		defer wg.Done()
		v, err := s.GetPopularItems(ctx, 10, int(now.Month())-1, now.Year())
		recordErr(err)
		summary.PopularItems = v
	}()
	go func() {
		defer wg.Done()
		v, err := s.GetLowStockAlerts(ctx, 5, 10)
		recordErr(err)
		summary.LowStock = v
	}()
	go func() {
		defer wg.Done()
		v, err := s.GetRecentOrders(ctx, 6)
		recordErr(err)
		summary.RecentOrders = v
	}()
	wg.Wait()

	if firstErr != nil {
		return nil, firstErr
	}

	s.cacheMu.Lock()
	s.cachedValue = &summary
	s.cachedAt = time.Now()
	s.cacheMu.Unlock()

	return &summary, nil
}

func (s *AnalyticsService) GetDailySnapshot(ctx context.Context) (domain.DashboardOverview, error) {
	startUTC, endUTC := slDayBounds(nowSL())
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, "", false, false)
	if err != nil {
		return domain.DashboardOverview{}, err
	}
	return aggregateOverview(orders), nil
}

func (s *AnalyticsService) GetMonthlyComparison(ctx context.Context) (domain.MonthlyComparison, error) {
	now := nowSL()
	currStart, currEnd := slMonthBounds(now.Year(), now.Month())
	prevLocal := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, slZone).AddDate(0, -1, 0)
	prevStart, prevEnd := slMonthBounds(prevLocal.Year(), prevLocal.Month())

	currOrders, err := s.repo.GetOrdersWithItemsInRange(ctx, currStart, currEnd, "", false, false)
	if err != nil {
		return domain.MonthlyComparison{}, err
	}
	prevOrders, err := s.repo.GetOrdersWithItemsInRange(ctx, prevStart, prevEnd, "", false, false)
	if err != nil {
		return domain.MonthlyComparison{}, err
	}

	currOv := aggregateOverview(currOrders)
	prevOv := aggregateOverview(prevOrders)

	calcPct := func(curr, prev float64) float64 {
		if prev == 0 {
			if curr > 0 {
				return 100
			}
			return 0
		}
		return math.Round(((curr - prev) / math.Abs(prev)) * 100)
	}
	orderPct := 0
	if prevOv.TotalOrders == 0 {
		if currOv.TotalOrders > 0 {
			orderPct = 100
		}
	} else {
		orderPct = int(math.Round((float64(currOv.TotalOrders-prevOv.TotalOrders) / float64(prevOv.TotalOrders)) * 100))
	}

	return domain.MonthlyComparison{
		CurrentMonth: domain.MonthlyComparisonMetrics{Orders: currOv.TotalOrders, Revenue: currOv.TotalNetSales, Profit: currOv.TotalProfit},
		LastMonth:    domain.MonthlyComparisonMetrics{Orders: prevOv.TotalOrders, Revenue: prevOv.TotalNetSales, Profit: prevOv.TotalProfit},
		PercentageChange: domain.MonthlyComparisonMetrics{
			Orders:  orderPct,
			Revenue: calcPct(currOv.TotalNetSales, prevOv.TotalNetSales),
			Profit:  calcPct(currOv.TotalProfit, prevOv.TotalProfit),
		},
	}, nil
}

func (s *AnalyticsService) GetOrderStatusDistribution(ctx context.Context) (domain.OrderStatusDistribution, error) {
	now := nowSL()
	startUTC, endUTC := slMonthBounds(now.Year(), now.Month())
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, "", true, false)
	if err != nil {
		return domain.OrderStatusDistribution{}, err
	}

	var dist domain.OrderStatusDistribution
	for _, o := range orders {
		switch domain.NormalizeOrderStatus(o.Status) {
		case domain.OrderStatusPending:
			dist.Pending++
		case domain.OrderStatusProcessing:
			dist.Processing++
		case domain.OrderStatusShipped:
			dist.Shipped++
		case domain.OrderStatusDelivered:
			dist.Delivered++
		case domain.OrderStatusCompleted:
			dist.Completed++
		case domain.OrderStatusCancelled:
			dist.Cancelled++
		case domain.OrderStatusReturned:
			dist.Returned++
		case domain.OrderStatusRefusedRTO:
			dist.RefusedRTO++
		}
	}
	return dist, nil
}

func (s *AnalyticsService) GetProfitMargins(ctx context.Context) (domain.ProfitMargins, error) {
	now := nowSL()
	startUTC, endUTC := slMonthBounds(now.Year(), now.Month())
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, "", false, false)
	if err != nil {
		return domain.ProfitMargins{}, err
	}
	ov := aggregateOverview(orders)

	var grossMargin, netMargin, aov float64
	if ov.TotalGrossSales > 0 {
		grossMargin = ((ov.TotalGrossSales - ov.TotalBuyingCost) / ov.TotalGrossSales) * 100
	}
	if ov.TotalNetSales > 0 {
		netMargin = (ov.TotalProfit / ov.TotalNetSales) * 100
	}
	if ov.TotalOrders > 0 {
		aov = ov.TotalGrossSales / float64(ov.TotalOrders)
	}

	return domain.ProfitMargins{
		GrossMargin:     round2(grossMargin),
		NetMargin:       round2(netMargin),
		OperatingMargin: round2(netMargin * 0.8),
		AvgOrderValue:   round2(aov),
	}, nil
}

func (s *AnalyticsService) GetRevenueByCategory(ctx context.Context) ([]domain.RevenueByCategoryItem, error) {
	now := nowSL()
	startUTC, endUTC := slMonthBounds(now.Year(), now.Month())
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, "PAID", false, false)
	if err != nil {
		return nil, err
	}

	catMap := make(map[string]*domain.RevenueByCategoryItem)
	var totalRev float64
	for _, o := range orders {
		for _, it := range o.Items {
			cat := it.EffectiveCategory()
			rev := it.Price * float64(it.Quantity)
			entry, ok := catMap[cat]
			if !ok {
				entry = &domain.RevenueByCategoryItem{Category: cat}
				catMap[cat] = entry
			}
			entry.Revenue += rev
			entry.Orders++
			totalRev += rev
		}
	}

	out := make([]domain.RevenueByCategoryItem, 0, len(catMap))
	for _, entry := range catMap {
		if totalRev > 0 {
			entry.Percentage = math.Round((entry.Revenue / totalRev) * 100)
		}
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Revenue > out[j].Revenue })
	return out, nil
}

func (s *AnalyticsService) GetYearlySalesPerformance(ctx context.Context, year int) (domain.YearlySalesPerformance, error) {
	if year <= 0 {
		year = nowSL().Year()
	}
	start := time.Date(year, 1, 1, 0, 0, 0, 0, slZone).UTC()
	end := time.Date(year, 12, 31, 23, 59, 59, 999000000, slZone).UTC()
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, start, end, "", false, false)
	if err != nil {
		return domain.YearlySalesPerformance{}, err
	}

	website := make([]int, 12)
	store := make([]int, 12)
	for _, o := range orders {
		idx := int(o.CreatedAt.In(slZone).Month()) - 1
		if idx < 0 || idx >= 12 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(o.EffectiveSource()), "store") {
			store[idx]++
		} else {
			website[idx]++
		}
	}
	return domain.YearlySalesPerformance{Website: website, Store: store, Year: year}, nil
}

// GetPopularItems aggregates paid orders for the given 0-indexed JS month and year.
func (s *AnalyticsService) GetPopularItems(ctx context.Context, limit, jsMonth, year int) ([]domain.PopularItem, error) {
	if limit <= 0 {
		limit = 10
	}
	now := nowSL()
	if year <= 0 {
		year = now.Year()
	}
	if jsMonth < 0 || jsMonth > 11 {
		jsMonth = int(now.Month()) - 1
	}
	startUTC, endUTC := slMonthBounds(year, time.Month(jsMonth+1))
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, "PAID", false, false)
	if err != nil {
		return nil, err
	}

	counts := make(map[string]int)
	for _, o := range orders {
		for _, it := range o.Items {
			counts[it.ItemRef] += it.Quantity
		}
	}

	type kv struct {
		ref   string
		count int
	}
	var pairs []kv
	for k, v := range counts {
		pairs = append(pairs, kv{ref: k, count: v})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].count > pairs[j].count })
	if len(pairs) > limit {
		pairs = pairs[:limit]
	}
	if len(pairs) == 0 {
		return []domain.PopularItem{}, nil
	}

	refs := make([]string, len(pairs))
	for i, p := range pairs {
		refs[i] = p.ref
	}
	products, err := s.catalogRepo.FindProductsByRefs(ctx, refs, true)
	if err != nil {
		return nil, err
	}
	prodMap := make(map[string]domain.Product, len(products))
	for _, p := range products {
		prodMap[p.ID] = p
	}

	out := make([]domain.PopularItem, 0, len(pairs))
	for _, pair := range pairs {
		if prod, ok := prodMap[pair.ref]; ok {
			out = append(out, domain.PopularItem{Item: prod, SoldCount: pair.count})
		}
	}
	return out, nil
}

func (s *AnalyticsService) GetLowStockAlerts(ctx context.Context, threshold, limit int) ([]domain.LowStockAlertItem, error) {
	return s.repo.GetLowStockAlerts(ctx, threshold, limit)
}

func (s *AnalyticsService) GetRecentOrders(ctx context.Context, limit int) ([]domain.RecentOrderItem, error) {
	orders, err := s.repo.GetRecentOrders(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]domain.RecentOrderItem, 0, len(orders))
	for _, o := range orders {
		ec := computeOrderEconomics(o)
		name := strings.TrimSpace(o.CustomerName)
		if name == "" {
			name = "Guest Customer"
		}
		netAmt := o.Total
		if o.NetTotal > 0 || domain.IsTerminalOrderStatus(o.Status) || domain.NormalizePaymentStatus(o.PaymentStatus) == domain.PaymentStatusRefunded {
			netAmt = o.NetTotal
		}
		out = append(out, domain.RecentOrderItem{
			OrderID:        o.Ref,
			Status:         o.Status,
			PaymentStatus:  o.PaymentStatus,
			CustomerName:   name,
			GrossAmount:    ec.grossSale,
			DiscountAmount: o.Discount,
			NetAmount:      netAmt,
			CreatedAt:      o.CreatedAt.In(slZone).Format("2006-01-02 15:04:05"),
		})
	}
	return out, nil
}

// ==================== Reports Methods ====================

func (s *AnalyticsService) GetProfitLossStatement(ctx context.Context, fromStr, toStr string) (*domain.ProfitLossReport, error) {
	startLocal, endLocal, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, "PAID", false, false)
	if err != nil {
		return nil, err
	}
	entries, err := s.repo.GetExpensesInRange(ctx, startUTC, endUTC, "", "APPROVED", "")
	if err != nil {
		return nil, err
	}

	var grossSales, discounts, netSales, shippingIncome, productCost, orderFees, txnFees float64
	for _, o := range orders {
		ec := computeOrderEconomics(o)
		grossSales += ec.grossSale
		discounts += ec.discount
		netSales += ec.netSale
		shippingIncome += ec.shippingFee
		productCost += ec.buyingCost
		orderFees += ec.fee
		txnFees += ec.transactionFee
	}

	expByCat := make(map[string]float64)
	var totalOpExpenses, ledgerOtherIncome float64
	for _, e := range entries {
		if strings.EqualFold(e.Type, "income") {
			ledgerOtherIncome += e.Amount
		} else {
			expByCat[e.Category] += e.Amount
			totalOpExpenses += e.Amount
		}
	}

	catRows := make([]domain.PNLCategoryExpense, 0, len(expByCat))
	for cat, amt := range expByCat {
		catRows = append(catRows, domain.PNLCategoryExpense{Category: cat, Amount: amt})
	}
	sort.Slice(catRows, func(i, j int) bool { return catRows[i].Amount > catRows[j].Amount })

	otherIncome := ledgerOtherIncome + orderFees
	totalRevenue := netSales + shippingIncome + otherIncome
	grossProfit := netSales - productCost
	grossMargin := 0.0
	if netSales > 0 {
		grossMargin = round2((grossProfit / netSales) * 100)
	}
	operatingIncome := totalRevenue - productCost - totalOpExpenses
	totalOther := txnFees
	netProfit := operatingIncome - totalOther
	netMargin := 0.0
	if totalRevenue > 0 {
		netMargin = round2((netProfit / totalRevenue) * 100)
	}

	return &domain.ProfitLossReport{
		Period: domain.ReportPeriod{From: startLocal.Format("2006-01-02"), To: endLocal.Format("2006-01-02")},
		Revenue: domain.PNLRevenue{
			GrossSales:     grossSales,
			Discounts:      discounts,
			NetSales:       netSales,
			ShippingIncome: shippingIncome,
			OtherIncome:    otherIncome,
			TotalRevenue:   totalRevenue,
		},
		CostOfGoodsSold: domain.PNLCOGS{
			ProductCost:  productCost,
			ShippingCost: 0,
			TotalCOGS:    productCost,
		},
		GrossProfit:       grossProfit,
		GrossProfitMargin: grossMargin,
		OperatingExpenses: domain.PNLOperatingExpenses{
			ByCategory:    catRows,
			TotalExpenses: totalOpExpenses,
		},
		OperatingIncome: operatingIncome,
		OtherExpenses: domain.PNLOtherExpenses{
			TransactionFees: txnFees,
			OtherFees:       0,
			TotalOther:      totalOther,
		},
		NetProfit:       netProfit,
		NetProfitMargin: netMargin,
	}, nil
}

// ==================== Daily Sales Summary ====================

func accumulateSalesRow(row *domain.SalesSummaryRow, o repository.OrderAnalyticsRow) {
	ec := computeOrderEconomics(o)
	row.Orders++
	row.Sales += ec.grossSale
	row.NetSales += ec.netSale
	row.COGS += ec.buyingCost
	row.Shipping += ec.shippingFee
	row.Discount += ec.discount
	row.TransactionFee += ec.transactionFee
	row.ItemsSold += ec.itemsSold
}

func finalizeSalesRow(row *domain.SalesSummaryRow) {
	row.GrossProfit = row.NetSales - row.COGS
	if row.NetSales > 0 {
		row.GrossProfitMargin = round2((row.GrossProfit / row.NetSales) * 100)
	}
	if row.Orders > 0 {
		row.AverageOrderValue = round2(row.Sales / float64(row.Orders))
	}
}

func (s *AnalyticsService) GetDailySalesSummary(ctx context.Context, fromStr, toStr, statusFilter string) (*domain.SalesSummaryEnvelope, error) {
	startLocal, endLocal, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	includeCancelled := strings.EqualFold(strings.TrimSpace(statusFilter), "Refunded")
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, statusFilter, includeCancelled, false)
	if err != nil {
		return nil, err
	}

	buckets := make(map[string]*domain.SalesSummaryRow)
	var keys []string
	for cur := time.Date(startLocal.Year(), startLocal.Month(), startLocal.Day(), 0, 0, 0, 0, slZone); !cur.After(endLocal); cur = cur.AddDate(0, 0, 1) {
		k := cur.Format("2006-01-02")
		keys = append(keys, k)
		buckets[k] = &domain.SalesSummaryRow{Date: k}
	}
	for _, o := range orders {
		k := o.CreatedAt.In(slZone).Format("2006-01-02")
		if b, ok := buckets[k]; ok {
			accumulateSalesRow(b, o)
		}
	}

	daily := make([]domain.SalesSummaryRow, 0, len(keys))
	var tot domain.SalesSummaryTotals
	for _, k := range keys {
		b := buckets[k]
		finalizeSalesRow(b)
		daily = append(daily, *b)
		addSalesTotals(&tot, *b)
	}
	finalizeSalesTotals(&tot)
	tot.Daily = daily
	return &domain.SalesSummaryEnvelope{Summary: tot}, nil
}

func addSalesTotals(t *domain.SalesSummaryTotals, row domain.SalesSummaryRow) {
	t.TotalOrders += row.Orders
	t.TotalSales += row.Sales
	t.TotalNetSales += row.NetSales
	t.TotalCOGS += row.COGS
	t.TotalShipping += row.Shipping
	t.TotalDiscount += row.Discount
	t.TotalTransactionF += row.TransactionFee
	t.TotalItemsSold += row.ItemsSold
}

func finalizeSalesTotals(t *domain.SalesSummaryTotals) {
	t.TotalGrossProfit = t.TotalNetSales - t.TotalCOGS
	if t.TotalNetSales > 0 {
		t.TotalGrossProfitM = round2((t.TotalGrossProfit / t.TotalNetSales) * 100)
	}
	if t.TotalOrders > 0 {
		t.AverageOrderValue = round2(t.TotalSales / float64(t.TotalOrders))
	}
}

func (s *AnalyticsService) GetCashFlowReport(ctx context.Context, fromStr, toStr string) (*domain.CashFlowReport, error) {
	startLocal, endLocal, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, "PAID", false, false)
	if err != nil {
		return nil, err
	}
	expenses, err := s.repo.GetExpensesInRange(ctx, startUTC, endUTC, "", "APPROVED", "")
	if err != nil {
		return nil, err
	}
	payments, err := s.repo.GetPaymentRecordsInRange(ctx, startUTC, endUTC)
	if err != nil {
		return nil, err
	}
	refunds, err := s.repo.GetRefundsInRange(ctx, startUTC, endUTC)
	if err != nil {
		return nil, err
	}

	dailyMap := make(map[string]*domain.CashFlowDailyRow)
	ensureDay := func(t time.Time) *domain.CashFlowDailyRow {
		k := t.In(slZone).Format("2006-01-02")
		if d, ok := dailyMap[k]; ok {
			return d
		}
		d := &domain.CashFlowDailyRow{Date: k}
		dailyMap[k] = d
		return d
	}

	methodMap := make(map[string]*domain.CashFlowMethodRow)
	var summary domain.CashFlowSummary

	for _, o := range orders {
		ec := computeOrderEconomics(o)
		amt := o.Total - ec.transactionFee
		if amt < 0 {
			amt = 0
		}
		summary.SalesInflow += amt
		ensureDay(o.CreatedAt).Inflow += amt

		method := strings.TrimSpace(o.PaymentMethod)
		if method == "" {
			method = "Other"
		}
		m, ok := methodMap[method]
		if !ok {
			m = &domain.CashFlowMethodRow{Method: method}
			methodMap[method] = m
		}
		m.Amount += amt
		m.Count++
	}

	for _, e := range expenses {
		if strings.EqualFold(e.Type, "income") {
			summary.OtherInflow += e.Amount
			ensureDay(e.ExpenseDate).Inflow += e.Amount
		} else {
			summary.ExpenseOutflow += e.Amount
			ensureDay(e.ExpenseDate).Outflow += e.Amount
		}
	}

	for _, p := range payments {
		if p.Type == "income" {
			summary.OtherInflow += p.Amount
			ensureDay(p.RecordDate).Inflow += p.Amount
		} else {
			summary.SupplierOutflow += p.Amount
			ensureDay(p.RecordDate).Outflow += p.Amount
		}
	}

	for _, rf := range refunds {
		summary.RefundOutflow += rf.Amount
		ensureDay(rf.CreatedAt).Outflow += rf.Amount
	}

	summary.TotalInflow = round2(summary.SalesInflow + summary.OtherInflow)
	summary.TotalOutflow = round2(summary.ExpenseOutflow + summary.SupplierOutflow + summary.RefundOutflow)
	summary.NetCashFlow = round2(summary.TotalInflow - summary.TotalOutflow)

	byMethod := make([]domain.CashFlowMethodRow, 0, len(methodMap))
	for _, m := range methodMap {
		m.Amount = round2(m.Amount)
		byMethod = append(byMethod, *m)
	}
	sort.Slice(byMethod, func(i, j int) bool { return byMethod[i].Amount > byMethod[j].Amount })

	daily := make([]domain.CashFlowDailyRow, 0, len(dailyMap))
	for _, d := range dailyMap {
		d.Inflow = round2(d.Inflow)
		d.Outflow = round2(d.Outflow)
		d.Net = round2(d.Inflow - d.Outflow)
		daily = append(daily, *d)
	}
	sort.Slice(daily, func(i, j int) bool { return daily[i].Date < daily[j].Date })

	return &domain.CashFlowReport{
		Period:   domain.ReportPeriod{From: startLocal.Format("2006-01-02"), To: endLocal.Format("2006-01-02")},
		Summary:  summary,
		ByMethod: byMethod,
		Daily:    daily,
	}, nil
}

func (s *AnalyticsService) GetItemMovementReport(ctx context.Context, fromStr, toStr, stockRef, search string) (*domain.ItemMovementReport, error) {
	startLocal, endLocal, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	items, err := s.repo.GetItemMovement(ctx, startUTC, endUTC, strings.TrimSpace(stockRef), search)
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].SoldQty != items[j].SoldQty {
			return items[i].SoldQty > items[j].SoldQty
		}
		return items[i].ProductName < items[j].ProductName
	})

	var summary domain.ItemMovementSummary
	summary.TotalItems = len(items)
	for _, it := range items {
		summary.TotalSold += it.SoldQty
		summary.TotalReceived += it.ReceivedQty
		summary.TotalReturned += it.ReturnedQty
		summary.TotalAdjusted += it.AdjustedQty
		summary.TotalOnHand += it.CurrentStock
	}

	return &domain.ItemMovementReport{
		Period:  domain.ReportPeriod{From: startLocal.Format("2006-01-02"), To: endLocal.Format("2006-01-02")},
		Summary: summary,
		Items:   items,
	}, nil
}

func (s *AnalyticsService) GetExpenseReport(ctx context.Context, fromStr, toStr, category string) (*domain.ExpenseReport, error) {
	startLocal, endLocal, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	entries, err := s.repo.GetExpensesInRange(ctx, startUTC, endUTC, category, "APPROVED", "")
	if err != nil {
		return nil, err
	}

	type catAcc struct {
		amount float64
		count  int
	}
	catMap := make(map[string]*catAcc)
	var summary domain.ExpenseReportSummary
	summary.Count = len(entries)
	items := make([]domain.ExpenseReportItem, 0, len(entries))

	for _, e := range entries {
		items = append(items, domain.ExpenseReportItem{
			Ref:         e.Ref,
			Date:        e.ExpenseDate.In(slZone).Format("2006-01-02"),
			Category:    e.Category,
			Description: e.Description,
			Type:        e.Type,
			Amount:      round2(e.Amount),
		})
		if strings.EqualFold(e.Type, "income") {
			summary.TotalIncome += e.Amount
		} else {
			summary.TotalExpenses += e.Amount
			acc, ok := catMap[e.Category]
			if !ok {
				acc = &catAcc{}
				catMap[e.Category] = acc
			}
			acc.amount += e.Amount
			acc.count++
		}
	}
	summary.TotalExpenses = round2(summary.TotalExpenses)
	summary.TotalIncome = round2(summary.TotalIncome)
	summary.NetExpense = round2(summary.TotalExpenses - summary.TotalIncome)

	byCat := make([]domain.ExpenseCategoryRow, 0, len(catMap))
	for cat, acc := range catMap {
		share := 0.0
		if summary.TotalExpenses > 0 {
			share = round2((acc.amount / summary.TotalExpenses) * 100)
		}
		byCat = append(byCat, domain.ExpenseCategoryRow{
			Category: cat,
			Amount:   round2(acc.amount),
			Count:    acc.count,
			Share:    share,
		})
	}
	sort.Slice(byCat, func(i, j int) bool { return byCat[i].Amount > byCat[j].Amount })

	return &domain.ExpenseReport{
		Period:     domain.ReportPeriod{From: startLocal.Format("2006-01-02"), To: endLocal.Format("2006-01-02")},
		Summary:    summary,
		ByCategory: byCat,
		Items:      items,
	}, nil
}

func (s *AnalyticsService) GetInventoryValuationReport(ctx context.Context, stockRef, search string) (*domain.InventoryValuationReport, error) {
	items, byLocMap, err := s.repo.GetInventoryValuation(ctx, strings.TrimSpace(stockRef), search)
	if err != nil {
		return nil, err
	}

	var summary domain.InventoryValuationSummary
	summary.TotalSKUs = len(items)
	for i := range items {
		items[i].CostValue = round2(items[i].CostValue)
		items[i].RetailValue = round2(items[i].RetailValue)
		summary.TotalUnits += items[i].Quantity
		summary.TotalCostValue += items[i].CostValue
		summary.TotalRetailVal += items[i].RetailValue
	}
	summary.TotalCostValue = round2(summary.TotalCostValue)
	summary.TotalRetailVal = round2(summary.TotalRetailVal)
	summary.PotentialProfit = round2(summary.TotalRetailVal - summary.TotalCostValue)
	if summary.TotalRetailVal > 0 {
		summary.MarginPct = round2((summary.PotentialProfit / summary.TotalRetailVal) * 100)
	}

	byLoc := make([]domain.InventoryLocationSummary, 0, len(byLocMap))
	for _, loc := range byLocMap {
		loc.CostValue = round2(loc.CostValue)
		loc.RetailValue = round2(loc.RetailValue)
		byLoc = append(byLoc, *loc)
	}
	sort.Slice(byLoc, func(i, j int) bool { return byLoc[i].CostValue > byLoc[j].CostValue })

	return &domain.InventoryValuationReport{
		Summary:    summary,
		ByLocation: byLoc,
		Items:      items,
	}, nil
}

// ==================== AI (Gemini REST API) ====================

type geminiRequest struct {
	Contents []geminiContent `json:"contents"`
}

type geminiContent struct {
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text string `json:"text"`
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (s *AnalyticsService) callGemini(ctx context.Context, model, prompt string) (string, error) {
	apiKey := strings.TrimSpace(s.cfg.GeminiAPIKey)
	if apiKey == "" {
		return "", apperror.Internal("GEMINI_API_KEY is not configured", nil)
	}
	url := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent?key=%s", model, apiKey)
	bodyBytes, err := json.Marshal(geminiRequest{
		Contents: []geminiContent{{Parts: []geminiPart{{Text: prompt}}}},
	})
	if err != nil {
		return "", apperror.Internal("failed to encode Gemini request", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", apperror.Internal("failed to create Gemini request", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", apperror.Internal("Gemini API request failed", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", apperror.Internal("failed to read Gemini response", err)
	}
	var parsed geminiResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", apperror.Internal("invalid Gemini response JSON", err)
	}
	if resp.StatusCode >= 400 {
		msg := fmt.Sprintf("Gemini API returned status %d", resp.StatusCode)
		if parsed.Error != nil && parsed.Error.Message != "" {
			msg = parsed.Error.Message
		}
		return "", apperror.Internal(msg, nil)
	}
	if len(parsed.Candidates) == 0 || len(parsed.Candidates[0].Content.Parts) == 0 {
		return "", apperror.Internal("Gemini returned empty candidates", nil)
	}
	return strings.TrimSpace(parsed.Candidates[0].Content.Parts[0].Text), nil
}

func (s *AnalyticsService) GenerateDescription(ctx context.Context, input domain.GenerateDescriptionInput) (string, error) {
	if strings.TrimSpace(input.Name) == "" {
		return "", apperror.BadRequest("Product name is required")
	}
	isPromotion := strings.EqualFold(strings.TrimSpace(input.Category), "Promotion")
	maxLen := input.MaxLength
	if isPromotion && (maxLen <= 0 || maxLen > MaxPromotionDescriptionLength) {
		maxLen = MaxPromotionDescriptionLength
	}

	var details []string
	if isPromotion {
		details = append(details, "Campaign: "+strings.TrimSpace(input.Name))
	} else {
		details = append(details, "Product: "+strings.TrimSpace(input.Name))
	}
	if strings.TrimSpace(input.Brand) != "" {
		details = append(details, "Brand: "+strings.TrimSpace(input.Brand))
	}
	if strings.TrimSpace(input.Category) != "" {
		details = append(details, "Category: "+strings.TrimSpace(input.Category))
	}
	if len(input.Gender) > 0 {
		details = append(details, "Target audience: "+strings.Join(input.Gender, ", "))
	}
	if len(input.Tags) > 0 {
		details = append(details, "Tags/Keywords: "+strings.Join(input.Tags, ", "))
	}

	var prompt string
	if isPromotion {
		prompt = fmt.Sprintf(`You are a copywriter for a Sri Lankan footwear & apparel store called NeverBe.

Write a short, punchy campaign description based on:
%s

Requirements:
- Plain text only (no markdown, no headings, no bullet lists, no quotes)
- 1-2 short sentences highlighting the offer clearly
- Strictly %d characters or fewer including spaces
- Output ONLY the description text`, strings.Join(details, "\n"), maxLen)
	} else {
		prompt = fmt.Sprintf(`You are a professional e-commerce copywriter for a Sri Lankan fashion/lifestyle brand called NeverBe.

Write a compelling, SEO-friendly product description in Markdown format based on these details:
%s

Requirements:
- 2-3 short paragraphs (no headings)
- Use **bold** for key features or selling points
- Include a bullet list (using -) of 3-5 key features/benefits at the end
- Keep it concise, engaging, and conversion-optimized
- Tone: modern, premium, slightly aspirational
- Do NOT include the product name as a heading at the top
- Output ONLY the markdown description, nothing else`, strings.Join(details, "\n"))
	}

	desc, err := s.callGemini(ctx, "gemini-2.5-flash", prompt)
	if err != nil {
		return "", err
	}
	if maxLen > 0 {
		desc = trimToMaxRunes(desc, maxLen)
	}
	return desc, nil
}

func trimToMaxRunes(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if maxLen <= 0 || len(runes) <= maxLen {
		return s
	}
	if maxLen == 1 {
		return string(runes[:1])
	}
	clipped := string(runes[:maxLen-1])
	if idx := strings.LastIndexAny(clipped, " .!;"); idx > maxLen/2 {
		clipped = clipped[:idx]
	}
	clipped = strings.TrimRight(strings.TrimSpace(clipped), ",;:-.")
	if clipped == "" {
		return string(runes[:maxLen])
	}
	return clipped + "."
}

func (s *AnalyticsService) SuggestAttributes(ctx context.Context, input domain.SuggestAttributesInput) (*domain.SuggestAttributesOutput, error) {
	if strings.TrimSpace(input.Name) == "" {
		return nil, apperror.BadRequest("Product name is required for AI auto select")
	}
	var details []string
	details = append(details, "Product Name: "+strings.TrimSpace(input.Name))
	if strings.TrimSpace(input.Brand) != "" {
		details = append(details, "Brand: "+strings.TrimSpace(input.Brand))
	}
	if strings.TrimSpace(input.Category) != "" {
		details = append(details, "Category: "+strings.TrimSpace(input.Category))
	}
	if strings.TrimSpace(input.Description) != "" {
		details = append(details, "Description: "+strings.TrimSpace(input.Description))
	}

	prompt := fmt.Sprintf(`You are a professional e-commerce product categorization AI for a premium Sri Lankan fashion brand called NeverBe.

Based on the product details below, predict the best fitting attributes from the allowed option values.

Product Details:
%s

Allowed Options (Use exactly these values):
- gender (subset of): ["men", "women", "kids", "unisex"]
- occasion (subset of): ["casual", "formal", "business-casual", "sport", "party", "office", "beach", "lounge", "travel", "gym"]
- style (subset of): ["modern", "vintage", "streetwear", "minimalist", "boho", "athleisure", "classic", "grunge", "chic", "casual", "high-fashion"]
- season (subset of): ["summer", "winter", "spring", "autumn", "monsoon", "all-season"]
- fit (one of): ["regular", "slim", "oversized", "loose", "skinny", "relaxed", "athletic", "tailored", "boxy"]
- material (one of): ["cotton", "polyester", "linen", "nylon", "spandex", "viscose", "rayon", "satin", "velvet", "fleece", "knitwear", "leather", "suede", "canvas", "chiffon", "silk", "wool"]

Return ONLY a raw JSON object with the keys "gender", "occasion", "style", "season", "fit", and "material". 
Your output must be parseable JSON and nothing else. No markdown wrapping, no backticks.`, strings.Join(details, "\n"))

	text, err := s.callGemini(ctx, "gemini-2.5-flash", prompt)
	if err != nil {
		return nil, err
	}
	cleaned := strings.TrimSpace(text)
	cleaned = strings.TrimPrefix(cleaned, "```json")
	cleaned = strings.TrimPrefix(cleaned, "```")
	cleaned = strings.TrimSuffix(cleaned, "```")
	cleaned = strings.TrimSpace(cleaned)

	var out domain.SuggestAttributesOutput
	if err := json.Unmarshal([]byte(cleaned), &out); err != nil {
		return nil, apperror.Internal("AI returned malformed JSON attributes", err)
	}
	if out.Gender == nil {
		out.Gender = []string{}
	}
	if out.Occasion == nil {
		out.Occasion = []string{}
	}
	if out.Style == nil {
		out.Style = []string{}
	}
	if out.Season == nil {
		out.Season = []string{}
	}
	return &out, nil
}
