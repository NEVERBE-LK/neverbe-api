package service

import (
	"context"
	"server/internal/domain"
	"server/internal/repository"
	"sort"
	"strings"
	"time"
)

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
