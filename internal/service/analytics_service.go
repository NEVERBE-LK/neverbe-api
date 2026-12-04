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
		switch strings.ToLower(strings.TrimSpace(o.Status)) {
		case "pending":
			dist.Pending++
		case "processing":
			dist.Processing++
		case "completed":
			dist.Completed++
		case "cancelled", "canceled":
			dist.Cancelled++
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
		out = append(out, domain.RecentOrderItem{
			OrderID:        o.Ref,
			PaymentStatus:  o.PaymentStatus,
			CustomerName:   name,
			GrossAmount:    ec.grossSale,
			DiscountAmount: o.Discount,
			NetAmount:      o.Total,
			CreatedAt:      o.CreatedAt.In(slZone).Format("2006-01-02 15:04:05"),
		})
	}
	return out, nil
}

// ==================== Reports Methods ====================

func (s *AnalyticsService) GetExpenseReport(ctx context.Context, fromStr, toStr, category string) (*domain.ExpenseReport, error) {
	startLocal, endLocal, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.GetExpensesInRange(ctx, startUTC, endUTC, category, "", "expense")
	if err != nil {
		return nil, err
	}

	outRows := make([]domain.ExpenseReportRow, 0, len(rows))
	catTotals := make(map[string]float64)
	var total float64
	for _, r := range rows {
		dateStr := r.ExpenseDate.In(slZone).Format("2006-01-02")
		outRows = append(outRows, domain.ExpenseReportRow{
			ID:          r.Ref,
			Date:        dateStr,
			Category:    r.Category,
			Description: r.Description,
			Amount:      r.Amount,
			Status:      r.Status,
		})
		catTotals[r.Category] += r.Amount
		total += r.Amount
	}

	byCat := make([]domain.ExpenseCategoryBreakdown, 0, len(catTotals))
	for cat, amt := range catTotals {
		pct := 0.0
		if total > 0 {
			pct = round2((amt / total) * 100)
		}
		byCat = append(byCat, domain.ExpenseCategoryBreakdown{
			Category:   cat,
			Amount:     amt,
			Percentage: pct,
		})
	}
	sort.Slice(byCat, func(i, j int) bool { return byCat[i].Amount > byCat[j].Amount })

	return &domain.ExpenseReport{
		Period:   domain.ReportPeriod{From: startLocal.Format("2006-01-02"), To: endLocal.Format("2006-01-02")},
		Expenses: outRows,
		Summary: domain.ExpenseReportSummary{
			Total:      total,
			ByCategory: byCat,
			Count:      len(outRows),
		},
	}, nil
}

func (s *AnalyticsService) GetTaxReport(ctx context.Context, fromStr, toStr string) (*domain.TaxReport, error) {
	startLocal, endLocal, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	taxCfg, err := s.repo.GetTaxSettings(ctx)
	if err != nil {
		return nil, err
	}
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, "PAID", false, false)
	if err != nil {
		return nil, err
	}

	txns := make([]domain.TaxTransactionRow, 0, len(orders))
	var totalSales, totalTaxable, totalTax float64

	for _, o := range orders {
		orderTotal := o.Total
		var taxable, taxAmt float64
		if taxCfg.TaxEnabled && taxCfg.TaxRate > 0 {
			base := orderTotal
			if !taxCfg.ApplyToShipping {
				base = math.Max(0, orderTotal-o.ShippingFee)
			}
			if taxCfg.MinimumOrderForTax <= 0 || orderTotal >= taxCfg.MinimumOrderForTax {
				if taxCfg.TaxIncludedInPrice {
					taxable = base / (1 + taxCfg.TaxRate/100)
					taxAmt = base - taxable
				} else {
					taxable = base
					taxAmt = base * (taxCfg.TaxRate / 100)
				}
			} else {
				taxable = base
			}
		} else {
			taxable = math.Max(0, orderTotal-o.ShippingFee)
		}

		totalSales += orderTotal
		totalTaxable += taxable
		totalTax += taxAmt

		txns = append(txns, domain.TaxTransactionRow{
			Date:          o.CreatedAt.In(slZone).Format("2006-01-02"),
			OrderID:       o.Ref,
			OrderTotal:    round2(orderTotal),
			TaxableAmount: round2(taxable),
			TaxCollected:  round2(taxAmt),
		})
	}

	effectiveRate := 0.0
	if totalTaxable > 0 {
		effectiveRate = round2((totalTax / totalTaxable) * 100)
	}

	return &domain.TaxReport{
		Period:       domain.ReportPeriod{From: startLocal.Format("2006-01-02"), To: endLocal.Format("2006-01-02")},
		Transactions: txns,
		Summary: domain.TaxReportSummary{
			TotalOrders:        len(txns),
			TotalSales:         round2(totalSales),
			TotalTaxableAmount: round2(totalTaxable),
			TotalTaxCollected:  round2(totalTax),
			EffectiveTaxRate:   effectiveRate,
		},
		TaxSettings: domain.TaxSettingsBrief{
			TaxEnabled: taxCfg.TaxEnabled,
			TaxName:    taxCfg.TaxName,
			TaxRate:    taxCfg.TaxRate,
		},
	}, nil
}

func (s *AnalyticsService) GetCustomerAnalytics(ctx context.Context, fromStr, toStr string) (*domain.CustomerAnalyticsReport, error) {
	startLocal, endLocal, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, "", false, true)
	if err != nil {
		return nil, err
	}
	priorSeen, err := s.repo.GetPriorCustomerKeys(ctx, startUTC)
	if err != nil {
		return nil, err
	}

	type custAgg struct {
		domain.TopCustomerRow
		ordersInPeriod int
	}
	customers := make(map[string]*custAgg)
	sourceCounts := make(map[string]int)
	var totalRevenue float64

	for _, o := range orders {
		src := o.EffectiveSource()
		sourceCounts[src]++
		totalRevenue += o.Total

		key := repository.NormalizeCustomerIdentity(o.CustomerPhone, o.CustomerEmail, o.CustomerName)
		if key == "" {
			key = "anon:" + o.Ref
		}
		agg, ok := customers[key]
		if !ok {
			agg = &custAgg{
				TopCustomerRow: domain.TopCustomerRow{
					Name:  strings.TrimSpace(o.CustomerName),
					Email: strings.TrimSpace(o.CustomerEmail),
					Phone: strings.TrimSpace(o.CustomerPhone),
				},
			}
			if agg.Name == "" {
				agg.Name = "Guest Customer"
			}
			customers[key] = agg
		}
		agg.TotalOrders++
		agg.TotalSpent += o.Total
		agg.ordersInPeriod++
	}

	var newCount, returningCount int
	topList := make([]domain.TopCustomerRow, 0, len(customers))
	for key, agg := range customers {
		if priorSeen[key] || agg.ordersInPeriod > 1 {
			returningCount++
		} else {
			newCount++
		}
		agg.TotalSpent = round2(agg.TotalSpent)
		topList = append(topList, agg.TopCustomerRow)
	}
	sort.Slice(topList, func(i, j int) bool { return topList[i].TotalSpent > topList[j].TotalSpent })
	if len(topList) > 20 {
		topList = topList[:20]
	}

	totalOrders := len(orders)
	totalCustomers := len(customers)
	aov, opc := 0.0, 0.0
	if totalOrders > 0 {
		aov = round2(totalRevenue / float64(totalOrders))
	}
	if totalCustomers > 0 {
		opc = round2(float64(totalOrders) / float64(totalCustomers))
	}

	sources := make([]domain.AcquisitionSourceRow, 0, len(sourceCounts))
	for src, count := range sourceCounts {
		pct := 0.0
		if totalOrders > 0 {
			pct = round2((float64(count) / float64(totalOrders)) * 100)
		}
		sources = append(sources, domain.AcquisitionSourceRow{Source: src, Count: count, Percentage: pct})
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].Count > sources[j].Count })

	return &domain.CustomerAnalyticsReport{
		Period: domain.ReportPeriod{From: startLocal.Format("2006-01-02"), To: endLocal.Format("2006-01-02")},
		Overview: domain.CustomerAnalyticsOverview{
			TotalCustomers:     totalCustomers,
			NewCustomers:       newCount,
			ReturningCustomers: returningCount,
			AverageOrderValue:  aov,
			OrdersPerCustomer:  opc,
		},
		TopCustomers:        topList,
		AcquisitionBySource: sources,
	}, nil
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
	expenses, err := s.repo.GetExpensesInRange(ctx, startUTC, endUTC, "", "APPROVED", "expense")
	if err != nil {
		return nil, err
	}

	dailyMap := make(map[string]*domain.CashFlowDailyRow)
	var orderedDates []string
	for cur := time.Date(startLocal.Year(), startLocal.Month(), startLocal.Day(), 0, 0, 0, 0, slZone); !cur.After(endLocal); cur = cur.AddDate(0, 0, 1) {
		ds := cur.Format("2006-01-02")
		orderedDates = append(orderedDates, ds)
		dailyMap[ds] = &domain.CashFlowDailyRow{Date: ds}
	}

	methodMap := make(map[string]*domain.CashFlowMethodRow)
	var sum domain.CashFlowSummary
	for _, o := range orders {
		ds := o.CreatedAt.In(slZone).Format("2006-01-02")
		fee := o.TransactionFeeCharge + o.Fee
		if d, ok := dailyMap[ds]; ok {
			d.Orders++
			d.CashIn += o.Total
			d.TransactionFees += fee
		}
		methodName := strings.TrimSpace(o.PaymentMethod)
		if methodName == "" {
			methodName = "Unknown"
		}
		m, ok := methodMap[methodName]
		if !ok {
			m = &domain.CashFlowMethodRow{Method: methodName}
			methodMap[methodName] = m
		}
		m.Total += o.Total
		m.Fee += fee
		m.Orders++

		sum.TotalOrders++
		sum.TotalCashIn += o.Total
		sum.TotalTransactionFees += fee
	}

	for _, ex := range expenses {
		ds := ex.ExpenseDate.In(slZone).Format("2006-01-02")
		if d, ok := dailyMap[ds]; ok {
			d.Expenses += ex.Amount
		}
		sum.TotalExpenses += ex.Amount
	}

	dailyRows := make([]domain.CashFlowDailyRow, 0, len(orderedDates))
	for _, ds := range orderedDates {
		d := dailyMap[ds]
		d.NetCashFlow = d.CashIn - d.TransactionFees - d.Expenses
		dailyRows = append(dailyRows, *d)
	}
	sum.TotalNetCashFlow = sum.TotalCashIn - sum.TotalTransactionFees - sum.TotalExpenses
	sum.Daily = dailyRows

	byMethod := make([]domain.CashFlowMethodRow, 0, len(methodMap))
	for _, m := range methodMap {
		byMethod = append(byMethod, *m)
	}
	sort.Slice(byMethod, func(i, j int) bool { return byMethod[i].Total > byMethod[j].Total })
	sum.ByMethod = byMethod

	return &domain.CashFlowReport{Summary: sum}, nil
}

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

func (s *AnalyticsService) computeRevenueBuckets(
	ctx context.Context,
	startLocal, endLocal time.Time,
	granularity string,
) ([]domain.RevenuePeriodRow, domain.RevenuePeriodRow, error) {
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startLocal.UTC(), endLocal.UTC(), "PAID", false, false)
	if err != nil {
		return nil, domain.RevenuePeriodRow{}, err
	}
	entries, err := s.repo.GetExpensesInRange(ctx, startLocal.UTC(), endLocal.UTC(), "", "APPROVED", "")
	if err != nil {
		return nil, domain.RevenuePeriodRow{}, err
	}

	buckets := make(map[string]*domain.RevenuePeriodRow)
	var keys []string

	switch granularity {
	case "day":
		for cur := time.Date(startLocal.Year(), startLocal.Month(), startLocal.Day(), 0, 0, 0, 0, slZone); !cur.After(endLocal); cur = cur.AddDate(0, 0, 1) {
			k := cur.Format("2006-01-02")
			keys = append(keys, k)
			buckets[k] = &domain.RevenuePeriodRow{Date: k}
		}
	case "month":
		for cur := time.Date(startLocal.Year(), startLocal.Month(), 1, 0, 0, 0, 0, slZone); !cur.After(endLocal); cur = cur.AddDate(0, 1, 0) {
			k := cur.Format("2006-01")
			keys = append(keys, k)
			buckets[k] = &domain.RevenuePeriodRow{Month: k}
		}
	case "year":
		for y := startLocal.Year(); y <= endLocal.Year(); y++ {
			k := fmt.Sprintf("%d", y)
			keys = append(keys, k)
			buckets[k] = &domain.RevenuePeriodRow{Year: y}
		}
	}

	bucketKey := func(t time.Time) string {
		local := t.In(slZone)
		switch granularity {
		case "day":
			return local.Format("2006-01-02")
		case "month":
			return local.Format("2006-01")
		default:
			return fmt.Sprintf("%d", local.Year())
		}
	}

	for _, o := range orders {
		k := bucketKey(o.CreatedAt)
		b, ok := buckets[k]
		if !ok {
			continue
		}
		ec := computeOrderEconomics(o)
		b.TotalOrders++
		b.TotalSales += ec.grossSale
		b.TotalNetSales += ec.netSale
		b.TotalCOGS += ec.buyingCost
		b.TotalDiscount += ec.discount
		b.TotalTransactionFee += ec.transactionFee
		b.TotalOtherIncome += ec.shippingFee + ec.fee
	}

	for _, e := range entries {
		k := bucketKey(e.ExpenseDate)
		b, ok := buckets[k]
		if !ok {
			continue
		}
		if strings.EqualFold(e.Type, "income") {
			b.TotalOtherIncome += e.Amount
		} else {
			b.TotalExpenses += e.Amount
		}
	}

	rows := make([]domain.RevenuePeriodRow, 0, len(keys))
	var summary domain.RevenuePeriodRow
	for _, k := range keys {
		b := buckets[k]
		finalizeRevenueRow(b)
		rows = append(rows, *b)

		summary.TotalOrders += b.TotalOrders
		summary.TotalSales += b.TotalSales
		summary.TotalNetSales += b.TotalNetSales
		summary.TotalCOGS += b.TotalCOGS
		summary.TotalDiscount += b.TotalDiscount
		summary.TotalTransactionFee += b.TotalTransactionFee
		summary.TotalExpenses += b.TotalExpenses
		summary.TotalOtherIncome += b.TotalOtherIncome
	}
	finalizeRevenueRow(&summary)
	return rows, summary, nil
}

func finalizeRevenueRow(r *domain.RevenuePeriodRow) {
	r.GrossProfit = r.TotalNetSales - r.TotalCOGS
	if r.TotalNetSales > 0 {
		r.GrossProfitMargin = round2((r.GrossProfit / r.TotalNetSales) * 100)
	}
	r.NetProfit = r.GrossProfit + r.TotalOtherIncome - r.TotalExpenses - r.TotalTransactionFee
	if r.TotalNetSales > 0 {
		r.NetProfitMargin = round2((r.NetProfit / r.TotalNetSales) * 100)
	}
}

func (s *AnalyticsService) GetDailyRevenue(ctx context.Context, fromStr, toStr string) (*domain.DailyRevenueReport, error) {
	startLocal, endLocal, _, _, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	rows, summary, err := s.computeRevenueBuckets(ctx, startLocal, endLocal, "day")
	if err != nil {
		return nil, err
	}
	return &domain.DailyRevenueReport{Daily: rows, Summary: summary}, nil
}

func (s *AnalyticsService) GetMonthlyRevenue(ctx context.Context, fromStr, toStr string) (*domain.MonthlyRevenueReport, error) {
	startLocal, endLocal, _, _, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	rows, summary, err := s.computeRevenueBuckets(ctx, startLocal, endLocal, "month")
	if err != nil {
		return nil, err
	}
	return &domain.MonthlyRevenueReport{Monthly: rows, Summary: summary}, nil
}

func (s *AnalyticsService) GetYearlyRevenue(ctx context.Context, fromStr, toStr string) (*domain.YearlyRevenueReport, error) {
	startLocal, endLocal, _, _, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	rows, summary, err := s.computeRevenueBuckets(ctx, startLocal, endLocal, "year")
	if err != nil {
		return nil, err
	}
	return &domain.YearlyRevenueReport{
		Yearly: rows,
		Summary: domain.YearlyRevenueSummary{
			TotalSales:          summary.TotalSales,
			TotalNetSales:       summary.TotalNetSales,
			TotalCOGS:           summary.TotalCOGS,
			TotalOrders:         summary.TotalOrders,
			TotalDiscount:       summary.TotalDiscount,
			TotalTransactionFee: summary.TotalTransactionFee,
			TotalExpenses:       summary.TotalExpenses,
			TotalOtherIncome:    summary.TotalOtherIncome,
			OverallGrossProfit:  summary.GrossProfit,
			OverallGrossMargin:  summary.GrossProfitMargin,
			OverallNetProfit:    summary.NetProfit,
			OverallNetMargin:    summary.NetProfitMargin,
			GrossProfit:         summary.GrossProfit,
			GrossProfitMargin:   summary.GrossProfitMargin,
			NetProfit:           summary.NetProfit,
			NetProfitMargin:     summary.NetProfitMargin,
		},
	}, nil
}

// ==================== Stock Reports ====================

func (s *AnalyticsService) GetLiveStockReport(ctx context.Context, stockRef string) (*domain.StockReport, error) {
	items, summary, err := s.repo.GetStockReportItems(ctx, stockRef, 0, false)
	if err != nil {
		return nil, err
	}
	return &domain.StockReport{Stock: items, Summary: summary}, nil
}

func (s *AnalyticsService) GetLowStockReport(ctx context.Context, stockRef string, threshold int) (*domain.StockReport, error) {
	if threshold <= 0 {
		threshold = 10
	}
	items, summary, err := s.repo.GetStockReportItems(ctx, stockRef, threshold, true)
	if err != nil {
		return nil, err
	}
	return &domain.StockReport{Stock: items, Summary: summary}, nil
}

func (s *AnalyticsService) GetStockValuationReport(ctx context.Context, stockRef string) (*domain.StockReport, error) {
	items, summary, err := s.repo.GetStockReportItems(ctx, stockRef, 0, false)
	if err != nil {
		return nil, err
	}
	return &domain.StockReport{Stock: items, Summary: summary}, nil
}

// ==================== Sales Reports ====================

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
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, statusFilter, false, false)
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

func (s *AnalyticsService) GetMonthlySalesSummary(ctx context.Context, fromStr, toStr, statusFilter string) (*domain.SalesSummaryEnvelope, error) {
	startLocal, endLocal, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, statusFilter, false, false)
	if err != nil {
		return nil, err
	}

	buckets := make(map[string]*domain.SalesSummaryRow)
	var keys []string
	for cur := time.Date(startLocal.Year(), startLocal.Month(), 1, 0, 0, 0, 0, slZone); !cur.After(endLocal); cur = cur.AddDate(0, 1, 0) {
		k := cur.Format("2006-01")
		keys = append(keys, k)
		buckets[k] = &domain.SalesSummaryRow{Month: k}
	}
	for _, o := range orders {
		k := o.CreatedAt.In(slZone).Format("2006-01")
		if b, ok := buckets[k]; ok {
			accumulateSalesRow(b, o)
		}
	}

	monthly := make([]domain.SalesSummaryRow, 0, len(keys))
	var tot domain.SalesSummaryTotals
	for _, k := range keys {
		b := buckets[k]
		finalizeSalesRow(b)
		monthly = append(monthly, *b)
		addSalesTotals(&tot, *b)
	}
	finalizeSalesTotals(&tot)
	tot.Monthly = monthly
	return &domain.SalesSummaryEnvelope{Summary: tot}, nil
}

func (s *AnalyticsService) GetYearlySalesSummary(ctx context.Context, fromStr, toStr, statusFilter string) (*domain.SalesSummaryEnvelope, error) {
	startLocal, endLocal, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, statusFilter, false, false)
	if err != nil {
		return nil, err
	}

	yearOrders := make(map[int][]repository.OrderAnalyticsRow)
	for _, o := range orders {
		y := o.CreatedAt.In(slZone).Year()
		yearOrders[y] = append(yearOrders[y], o)
	}

	yearly := make([]domain.SalesYearlyBucket, 0, endLocal.Year()-startLocal.Year()+1)
	var tot domain.SalesSummaryTotals

	for y := startLocal.Year(); y <= endLocal.Year(); y++ {
		monthMap := make(map[string]*domain.SalesSummaryRow, 12)
		var mKeys []string
		for m := 1; m <= 12; m++ {
			mk := fmt.Sprintf("%04d-%02d", y, m)
			mKeys = append(mKeys, mk)
			monthMap[mk] = &domain.SalesSummaryRow{Month: mk}
		}
		var yRow domain.SalesSummaryRow
		yRow.Year = y
		for _, o := range yearOrders[y] {
			accumulateSalesRow(&yRow, o)
			mk := o.CreatedAt.In(slZone).Format("2006-01")
			if mb, ok := monthMap[mk]; ok {
				accumulateSalesRow(mb, o)
			}
		}
		finalizeSalesRow(&yRow)
		months := make([]domain.SalesSummaryRow, 0, 12)
		for _, mk := range mKeys {
			mb := monthMap[mk]
			finalizeSalesRow(mb)
			months = append(months, *mb)
		}
		yearly = append(yearly, domain.SalesYearlyBucket{SalesSummaryRow: yRow, Monthly: months})
		addSalesTotals(&tot, yRow)
	}
	finalizeSalesTotals(&tot)
	tot.Yearly = yearly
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

// computeOrderItemAllocations returns item-level netSales & discount prorating any order-level discounts cleanly.
func allocateOrderItems(o repository.OrderAnalyticsRow) []struct {
	it       repository.OrderItemAnalyticsRow
	gross    float64
	netSales float64
	cogs     float64
	discount float64
} {
	ec := computeOrderEconomics(o)
	var itemsGross float64
	for _, it := range o.Items {
		itemsGross += it.Price * float64(it.Quantity)
	}
	res := make([]struct {
		it       repository.OrderItemAnalyticsRow
		gross    float64
		netSales float64
		cogs     float64
		discount float64
	}, 0, len(o.Items))
	for _, it := range o.Items {
		gross := it.Price * float64(it.Quantity)
		share := 0.0
		if itemsGross > 0 {
			share = gross / itemsGross
		} else if len(o.Items) > 0 {
			share = 1.0 / float64(len(o.Items))
		}
		itemDisc := math.Max(it.Discount*float64(it.Quantity), ec.discount*share)
		net := math.Max(0, ec.netSale*share)
		cogs := it.EffectiveBuyingPrice() * float64(it.Quantity)
		res = append(res, struct {
			it       repository.OrderItemAnalyticsRow
			gross    float64
			netSales float64
			cogs     float64
			discount float64
		}{it: it, gross: gross, netSales: net, cogs: cogs, discount: itemDisc})
	}
	return res
}

func (s *AnalyticsService) GetTopSellingProducts(ctx context.Context, fromStr, toStr string, limit int, statusFilter string) ([]domain.TopSellingProductRow, error) {
	_, _, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, statusFilter, false, false)
	if err != nil {
		return nil, err
	}

	agg := make(map[string]*domain.TopSellingProductRow)
	for _, o := range orders {
		for _, a := range allocateOrderItems(o) {
			key := a.it.ItemRef + "::" + a.it.VariantRef
			row, ok := agg[key]
			if !ok {
				row = &domain.TopSellingProductRow{
					ProductID:   a.it.ItemRef,
					Name:        a.it.Name,
					VariantName: a.it.VariantName,
					Brand:       a.it.EffectiveBrand(),
					Category:    a.it.EffectiveCategory(),
				}
				agg[key] = row
			}
			row.TotalQuantity += a.it.Quantity
			row.TotalSales += a.gross
			row.TotalNetSales += a.netSales
			row.TotalCOGS += a.cogs
			row.TotalDiscount += a.discount
		}
	}

	out := make([]domain.TopSellingProductRow, 0, len(agg))
	for _, r := range agg {
		r.TotalGrossProfit = r.TotalNetSales - r.TotalCOGS
		if r.TotalNetSales > 0 {
			r.GrossProfitMargin = round2((r.TotalGrossProfit / r.TotalNetSales) * 100)
		}
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TotalQuantity > out[j].TotalQuantity })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *AnalyticsService) GetSalesByBrand(ctx context.Context, fromStr, toStr string) ([]domain.BrandSalesRow, error) {
	_, _, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, "PAID", false, false)
	if err != nil {
		return nil, err
	}

	agg := make(map[string]*domain.BrandSalesRow)
	seenOrders := make(map[string]map[uint64]bool)
	for _, o := range orders {
		for _, a := range allocateOrderItems(o) {
			brand := a.it.EffectiveBrand()
			row, ok := agg[brand]
			if !ok {
				row = &domain.BrandSalesRow{Brand: brand}
				agg[brand] = row
				seenOrders[brand] = make(map[uint64]bool)
			}
			seenOrders[brand][o.DBID] = true
			row.TotalQuantity += a.it.Quantity
			row.TotalSales += a.gross
			row.TotalNetSales += a.netSales
			row.TotalCOGS += a.cogs
			row.TotalDiscount += a.discount
		}
	}

	out := make([]domain.BrandSalesRow, 0, len(agg))
	for brand, r := range agg {
		r.TotalOrders = len(seenOrders[brand])
		r.TotalGrossProfit = r.TotalNetSales - r.TotalCOGS
		if r.TotalNetSales > 0 {
			r.GrossProfitMargin = round2((r.TotalGrossProfit / r.TotalNetSales) * 100)
		}
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TotalSales > out[j].TotalSales })
	return out, nil
}

func (s *AnalyticsService) GetSalesByCategory(ctx context.Context, fromStr, toStr, statusFilter string) ([]domain.CategorySalesRow, error) {
	_, _, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, statusFilter, false, false)
	if err != nil {
		return nil, err
	}

	agg := make(map[string]*domain.CategorySalesRow)
	seenOrders := make(map[string]map[uint64]bool)
	for _, o := range orders {
		for _, a := range allocateOrderItems(o) {
			cat := a.it.EffectiveCategory()
			row, ok := agg[cat]
			if !ok {
				row = &domain.CategorySalesRow{Category: cat}
				agg[cat] = row
				seenOrders[cat] = make(map[uint64]bool)
			}
			seenOrders[cat][o.DBID] = true
			row.TotalQuantity += a.it.Quantity
			row.TotalSales += a.gross
			row.TotalNetSales += a.netSales
			row.TotalCOGS += a.cogs
			row.TotalDiscount += a.discount
		}
	}

	out := make([]domain.CategorySalesRow, 0, len(agg))
	for cat, r := range agg {
		r.TotalOrders = len(seenOrders[cat])
		r.TotalGrossProfit = r.TotalNetSales - r.TotalCOGS
		if r.TotalNetSales > 0 {
			r.GrossProfitMargin = round2((r.TotalGrossProfit / r.TotalNetSales) * 100)
		}
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TotalSales > out[j].TotalSales })
	return out, nil
}

func (s *AnalyticsService) GetSalesByPaymentMethod(ctx context.Context, fromStr, toStr string) ([]domain.PaymentMethodSalesRow, error) {
	_, _, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, "PAID", false, false)
	if err != nil {
		return nil, err
	}

	agg := make(map[string]*domain.PaymentMethodSalesRow)
	for _, o := range orders {
		pm := strings.TrimSpace(o.PaymentMethod)
		if pm == "" {
			pm = "Unknown"
		}
		row, ok := agg[pm]
		if !ok {
			row = &domain.PaymentMethodSalesRow{PaymentMethod: pm}
			agg[pm] = row
		}
		row.TotalAmount += o.Total
		row.TotalOrders++
		row.Transactions++
	}

	out := make([]domain.PaymentMethodSalesRow, 0, len(agg))
	for _, r := range agg {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TotalAmount > out[j].TotalAmount })
	return out, nil
}

func (s *AnalyticsService) GetSalesVsDiscount(ctx context.Context, fromStr, toStr, groupBy string) ([]domain.SalesVsDiscountRow, error) {
	_, _, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	orders, err := s.repo.GetOrdersWithItemsInRange(ctx, startUTC, endUTC, "PAID", false, false)
	if err != nil {
		return nil, err
	}

	agg := make(map[string]*domain.SalesVsDiscountRow)
	for _, o := range orders {
		local := o.CreatedAt.In(slZone)
		period := local.Format("2006-01-02")
		if strings.EqualFold(groupBy, "month") {
			period = local.Format("2006-01")
		}
		row, ok := agg[period]
		if !ok {
			row = &domain.SalesVsDiscountRow{Period: period}
			agg[period] = row
		}
		ec := computeOrderEconomics(o)
		row.TotalOrders++
		row.TotalSales += ec.grossSale
		row.TotalNetSales += ec.netSale
		row.TotalDiscount += ec.discount
		row.TotalTransactionFee += ec.transactionFee
	}

	out := make([]domain.SalesVsDiscountRow, 0, len(agg))
	for _, r := range agg {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Period < out[j].Period })
	return out, nil
}

func (s *AnalyticsService) GetRefundsAndReturns(ctx context.Context, fromStr, toStr string) (*domain.RefundsReturnsReport, error) {
	if fromStr == "" || toStr == "" {
		now := nowSL()
		if fromStr == "" {
			fromStr = now.AddDate(0, 0, -30).Format("2006-01-02")
		}
		if toStr == "" {
			toStr = now.Format("2006-01-02")
		}
	}
	_, _, startUTC, endUTC, err := parseReportRange(fromStr, toStr)
	if err != nil {
		return nil, err
	}
	orders, err := s.repo.GetRefundOrdersInRange(ctx, startUTC, endUTC)
	if err != nil {
		return nil, err
	}

	items := make([]domain.RefundReturnRow, 0, len(orders))
	var totalRefund float64
	var totalRestocked int

	for _, o := range orders {
		totalRefund += o.Total
		if o.Restocked {
			for _, it := range o.Items {
				totalRestocked += it.Quantity
			}
		}
		restockedAt := ""
		if o.RestockedAt.Valid {
			restockedAt = o.RestockedAt.Time.In(slZone).Format("2006-01-02 15:04:05")
		}
		items = append(items, domain.RefundReturnRow{
			OrderID:      o.Ref,
			Status:       o.PaymentStatus,
			RefundAmount: o.Total,
			Restocked:    o.Restocked,
			RestockedAt:  restockedAt,
			CreatedAt:    o.CreatedAt.In(slZone).Format("2006-01-02 15:04:05"),
		})
	}

	return &domain.RefundsReturnsReport{
		TotalOrders:         len(items),
		TotalRefundAmount:   totalRefund,
		TotalRestockedItems: totalRestocked,
		Items:               items,
		Data:                items,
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
	var details []string
	details = append(details, "Product: "+strings.TrimSpace(input.Name))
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

	prompt := fmt.Sprintf(`You are a professional e-commerce copywriter for a Sri Lankan fashion/lifestyle brand called NeverBe.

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

	return s.callGemini(ctx, "gemini-2.5-flash", prompt)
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
