package service

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"server/internal/apperror"
	"server/internal/config"
	"server/internal/domain"
	"server/internal/repository"
	"sort"
	"strings"
	"sync"
	"time"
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
		summary  domain.DashboardSummary
		firstErr error
		errMu    sync.Mutex
		wg       sync.WaitGroup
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
