package router_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"server/internal/auth"
)

func TestDashboardReportsAndAI(t *testing.T) {
	env := newTestEnv(t)
	stockRef, prodRef, stockID, _, _ := env.seedStockAndProduct(3, 3000, 5000)

	orderRef := auth.NewRef("ord7-", 6, true)
	expRef := auth.NewRef("exp7-", 6, true)
	encName := auth.EncryptOrderText("Kamal Silva", env.EncKey, orderRef)
	encEmail := auth.EncryptOrderText("kamal@example.com", env.EncKey, orderRef)
	encPhone := auth.EncryptOrderText("0771234567", env.EncKey, orderRef)

	oRes, err := env.DB.Exec(
		`INSERT INTO orders (ref, payment_status, payment_method, total, discount, shipping_fee, transaction_fee_charge, fee, status, source_from, customer_name, customer_email, customer_phone, stock_id, stock_ref, created_at, updated_at)
		 VALUES (?, 'Paid', 'Cash', 10000, 500, 400, 100, 50, 'Completed', 'Store', ?, ?, ?, ?, ?, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		orderRef, encName, encEmail, encPhone, stockID, stockRef,
	)
	if err != nil {
		t.Fatalf("seed order failed: %v", err)
	}
	oID, _ := oRes.LastInsertId()

	if _, err := env.DB.Exec(
		`INSERT INTO order_items (order_id, item_ref, variant_ref, name, variant_name, size, quantity, price, buying_price, discount, brand, category)
		 VALUES (?, ?, 'v1', 'Test Shoe', 'Black', '42', 2, 5050, 3000, 250, 'Nike', 'Sneakers')`,
		oID, prodRef,
	); err != nil {
		t.Fatalf("seed order_item failed: %v", err)
	}

	if _, err := env.DB.Exec(
		`INSERT INTO expenses (ref, expense_date, amount, category, note, type, status, is_deleted)
		 VALUES (?, UTC_TIMESTAMP(3), 1200, 'Utilities', 'Test Electricity', 'expense', 'APPROVED', 0)`,
		expRef,
	); err != nil {
		t.Fatalf("seed expense failed: %v", err)
	}

	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM order_items WHERE order_id = ?`, oID)
		_, _ = env.DB.Exec(`DELETE FROM orders WHERE id = ?`, oID)
		_, _ = env.DB.Exec(`DELETE FROM expenses WHERE ref = ?`, expRef)
	})

	sl := time.FixedZone("Asia/Colombo", 5*3600+30*60)
	now := time.Now().In(sl)
	today := now.Format("2006-01-02")
	year := now.Format("2006")

	// 1. Dashboard summary & widget endpoints
	sumW := env.authedGet("/api/v1/erp/dashboard/summary?refresh=true")
	if sumW.Code != http.StatusOK {
		t.Fatalf("GET /erp/dashboard/summary failed: %d (%s)", sumW.Code, sumW.Body.String())
	}
	var sumBody map[string]any
	_ = json.Unmarshal(sumW.Body.Bytes(), &sumBody)
	for _, k := range []string{"daily", "monthlyComparison", "yearlyPerformance", "orderStatusDistribution", "profitMargins", "revenueByCategory", "popularItems", "lowStock", "recentOrders"} {
		if _, ok := sumBody[k]; !ok {
			t.Fatalf("dashboard/summary missing key %q", k)
		}
	}

	for _, dp := range []string{
		"/api/v1/erp/dashboard/daily",
		"/api/v1/erp/dashboard/monthly-comparison",
		"/api/v1/erp/dashboard/order-status",
		"/api/v1/erp/dashboard/profit-margins",
		"/api/v1/erp/dashboard/revenue-by-category",
		"/api/v1/erp/dashboard/sales?year=" + year,
		"/api/v1/erp/dashboard/popular-items?size=5&year=" + year,
		"/api/v1/erp/dashboard/low-stock?threshold=5&limit=20",
		"/api/v1/erp/dashboard/recent-orders?limit=6",
	} {
		if dw := env.authedGet(dp); dw.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", dp, dw.Code, dw.Body.String())
		}
	}

	// 2. Reports missing date params -> 400
	if badPNL := env.authedGet("/api/v1/erp/reports/pnl"); badPNL.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when missing from/to on reports/pnl, got %d", badPNL.Code)
	}

	// 3. Essential ERP Report endpoints (P&L Statement + Daily Sales Summary)
	for _, rp := range []string{
		"/api/v1/erp/reports/pnl?from=" + today + "&to=" + today,
		"/api/v1/erp/reports/sales/daily-summary?from=" + today + "&to=" + today + "&status=Paid",
		"/api/v1/erp/reports/sales/daily-summary?from=" + today + "&to=" + today + "&status=Pending",
		"/api/v1/erp/reports/sales/daily-summary?from=" + today + "&to=" + today + "&status=Refunded",
		"/api/v1/erp/reports/sales/daily-summary?from=" + today + "&to=" + today + "&status=all",
		"/api/v1/erp/reports/cashflow?from=" + today + "&to=" + today,
		"/api/v1/erp/reports/item-movement?from=" + today + "&to=" + today,
		"/api/v1/erp/reports/expenses?from=" + today + "&to=" + today,
		"/api/v1/erp/reports/inventory-valuation",
	} {
		if rw := env.authedGet(rp); rw.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", rp, rw.Code, rw.Body.String())
		}
	}

	// Ensure removed reports return 404
	for _, removed := range []string{
		"/api/v1/erp/reports/tax?from=" + today + "&to=" + today,
		"/api/v1/erp/reports/customers?from=" + today + "&to=" + today,
		"/api/v1/erp/reports/cash/cashflow?from=" + today + "&to=" + today,
		"/api/v1/erp/reports/sales-overview",
	} {
		if rw := env.authedGet(removed); rw.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for removed report %s, got %d", removed, rw.Code)
		}
	}

	// Verify P&L and Daily Sales Summary response contents
	pnlW := env.authedGet("/api/v1/erp/reports/pnl?from=" + today + "&to=" + today)
	if !strings.Contains(pnlW.Body.String(), "Utilities") || !strings.Contains(pnlW.Body.String(), "1200") {
		t.Fatalf("expected seeded Utilities expense (1200) in pnl report, got: %s", pnlW.Body.String())
	}
	dailyW := env.authedGet("/api/v1/erp/reports/sales/daily-summary?from=" + today + "&to=" + today + "&status=Paid")
	if !strings.Contains(dailyW.Body.String(), `"totalOrders":1`) {
		t.Fatalf("expected seeded order in daily summary report, got: %s", dailyW.Body.String())
	}

	// 4. AI validation (missing name -> 400)
	for _, aiPath := range []string{"/api/v1/erp/ai/generate-description", "/api/v1/erp/ai/suggest-attributes"} {
		aw := env.authedJSON(http.MethodPost, aiPath, map[string]any{"brand": "Nike"})
		if aw.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for missing name on %s, got %d (%s)", aiPath, aw.Code, aw.Body.String())
		}
	}
}
