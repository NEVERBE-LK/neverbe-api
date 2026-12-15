package router_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"server/internal/auth"
	"server/internal/domain"
	"server/internal/repository"
)

func TestERPMasterCatalogCRUD(t *testing.T) {
	env := newTestEnv(t)

	for _, ep := range []string{
		"/api/v1/erp/master/brands?page=1&size=10",
		"/api/v1/erp/master/brands/dropdown",
		"/api/v1/erp/master/categories?page=1&size=10",
		"/api/v1/erp/master/categories/dropdown",
		"/api/v1/erp/master/sizes?page=1&size=10",
		"/api/v1/erp/master/sizes/dropdown",
		"/api/v1/erp/master/stocks?page=1&size=10",
		"/api/v1/erp/master/stocks/dropdown",
		"/api/v1/erp/master/products?page=1&size=10",
		"/api/v1/erp/master/products/dropdown",
		"/api/v1/erp/master/products/popular",
	} {
		if w := env.authedGet(ep); w.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", ep, w.Code, w.Body.String())
		}
	}

	// Size Create -> GetSizeByID -> Update -> Delete round-trip
	sCreate := env.authedMultipartData(http.MethodPost, "/api/v1/erp/master/sizes", map[string]any{
		"name":   "TEST-45",
		"status": true,
	})
	if sCreate.Code != http.StatusCreated {
		t.Fatalf("CreateSize failed: %d (%s)", sCreate.Code, sCreate.Body.String())
	}
	var sz map[string]any
	_ = json.Unmarshal(sCreate.Body.Bytes(), &sz)
	szID, _ := sz["id"].(string)
	if len(szID) != auth.StandardRefLength || !strings.HasPrefix(szID, auth.RefPrefixSize) {
		t.Fatalf("expected 8-char %s* ref for size, got %q", auth.RefPrefixSize, szID)
	}
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM sizes WHERE ref = ?`, szID)
	})

	if getW := env.authedGet("/api/v1/erp/master/sizes/" + szID); getW.Code != http.StatusOK {
		t.Fatalf("GET /erp/master/sizes/%s failed: %d (%s)", szID, getW.Code, getW.Body.String())
	}
	if putW := env.authedMultipartData(http.MethodPut, "/api/v1/erp/master/sizes/"+szID, map[string]any{
		"name":   "TEST-45-UPD",
		"status": true,
	}); putW.Code != http.StatusOK {
		t.Fatalf("UpdateSize failed: %d (%s)", putW.Code, putW.Body.String())
	}
	if delW := env.doReq(http.MethodDelete, "/api/v1/erp/master/sizes/"+szID, env.AdminToken, nil, ""); delW.Code != http.StatusOK {
		t.Fatalf("DeleteSize failed: %d (%s)", delW.Code, delW.Body.String())
	}

	// Brand Create -> Get -> Delete round-trip
	bCreate := env.authedMultipartData(http.MethodPost, "/api/v1/erp/master/brands", map[string]any{
		"name":        "TestBrand-" + auth.NewRef("", 4, true),
		"description": "Router integration test brand",
		"status":      true,
	})
	if bCreate.Code != http.StatusCreated {
		t.Fatalf("CreateBrand failed: %d (%s)", bCreate.Code, bCreate.Body.String())
	}
	var br map[string]any
	_ = json.Unmarshal(bCreate.Body.Bytes(), &br)
	brID, _ := br["id"].(string)
	if len(brID) != auth.StandardRefLength || !strings.HasPrefix(brID, auth.RefPrefixBrand) {
		t.Fatalf("expected 8-char %s* ref for brand, got %q", auth.RefPrefixBrand, brID)
	}
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM brands WHERE ref = ?`, brID)
	})

	if getB := env.authedGet("/api/v1/erp/master/brands/" + brID); getB.Code != http.StatusOK {
		t.Fatalf("GetBrand failed: %d (%s)", getB.Code, getB.Body.String())
	}
	if delB := env.doReq(http.MethodDelete, "/api/v1/erp/master/brands/"+brID, env.AdminToken, nil, ""); delB.Code != http.StatusOK {
		t.Fatalf("DeleteBrand failed: %d (%s)", delB.Code, delB.Body.String())
	}

	// Category Create -> Get -> Update -> Delete round-trip
	cCreate := env.authedJSON(http.MethodPost, "/api/v1/erp/master/categories", map[string]any{
		"name":        "TestCat-" + auth.NewRef("", 4, true),
		"description": "Router integration test category",
		"status":      true,
	})
	if cCreate.Code != http.StatusCreated {
		t.Fatalf("CreateCategory failed: %d (%s)", cCreate.Code, cCreate.Body.String())
	}
	var catObj map[string]any
	_ = json.Unmarshal(cCreate.Body.Bytes(), &catObj)
	catID, _ := catObj["id"].(string)
	if len(catID) != auth.StandardRefLength || !strings.HasPrefix(catID, auth.RefPrefixCategory) {
		t.Fatalf("expected 8-char %s* ref for category, got %q", auth.RefPrefixCategory, catID)
	}
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM categories WHERE ref = ?`, catID)
	})
	if getC := env.authedGet("/api/v1/erp/master/categories/" + catID); getC.Code != http.StatusOK {
		t.Fatalf("GetCategory failed: %d (%s)", getC.Code, getC.Body.String())
	}
	if putC := env.authedJSON(http.MethodPut, "/api/v1/erp/master/categories/"+catID, map[string]any{
		"description": "Updated category description",
		"status":      true,
	}); putC.Code != http.StatusOK {
		t.Fatalf("UpdateCategory failed: %d (%s)", putC.Code, putC.Body.String())
	}
	if delC := env.doReq(http.MethodDelete, "/api/v1/erp/master/categories/"+catID, env.AdminToken, nil, ""); delC.Code != http.StatusOK {
		t.Fatalf("DeleteCategory failed: %d (%s)", delC.Code, delC.Body.String())
	}
}

func TestERPInventoryAndProcurementFlows(t *testing.T) {
	env := newTestEnv(t)

	for _, ep := range []string{
		"/api/v1/erp/inventory?page=1&size=5",
		"/api/v1/erp/inventory/grn",
		"/api/v1/erp/inventory/adjustments",
		"/api/v1/erp/procurement/suppliers?dropdown=true",
		"/api/v1/erp/procurement/purchase-orders?pending=true",
		"/api/v1/erp/procurement/shipping-rules",
	} {
		if w := env.authedGet(ep); w.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", ep, w.Code, w.Body.String())
		}
	}

	stockRef, prodRef, _, _, invRef := env.seedStockAndProduct(8, 2500, 4500)

	// Check quantity query
	chkW := env.authedGet("/api/v1/erp/inventory/check-quantity?stockId=" + stockRef + "&productId=" + prodRef + "&variantId=v1&size=42")
	if chkW.Code != http.StatusOK {
		t.Fatalf("check-quantity failed: %d (%s)", chkW.Code, chkW.Body.String())
	}

	// Update inventory quantity
	putW := env.authedMultipartData(http.MethodPut, "/api/v1/erp/inventory/"+invRef, map[string]any{"quantity": 12})
	if putW.Code != http.StatusOK {
		t.Fatalf("PUT inventory failed: %d (%s)", putW.Code, putW.Body.String())
	}
	var updatedQty int
	if err := env.DB.QueryRow(`SELECT quantity FROM stock_inventory WHERE ref = ?`, invRef).Scan(&updatedQty); err != nil || updatedQty != 12 {
		t.Fatalf("expected updated inventory quantity=12, got %d (err=%v)", updatedQty, err)
	}

	// Supplier -> Purchase Order -> GRN -> Inventory Adjustment round-trips with standardized 8-char refs
	supW := env.authedJSON(http.MethodPost, "/api/v1/erp/procurement/suppliers", map[string]any{
		"name":   "RefTest Supplier",
		"status": true,
	})
	if supW.Code != http.StatusCreated {
		t.Fatalf("CreateSupplier failed: %d (%s)", supW.Code, supW.Body.String())
	}
	var supObj map[string]any
	_ = json.Unmarshal(supW.Body.Bytes(), &supObj)
	supID, _ := supObj["id"].(string)
	if len(supID) != auth.StandardRefLength || !strings.HasPrefix(supID, auth.RefPrefixSupplier) {
		t.Fatalf("expected 8-char %s* ref for supplier, got %q", auth.RefPrefixSupplier, supID)
	}
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM suppliers WHERE ref = ?`, supID)
	})

	poW := env.authedJSON(http.MethodPost, "/api/v1/erp/procurement/purchase-orders", map[string]any{
		"supplierId":   supID,
		"supplierName": "RefTest Supplier",
		"stockId":      stockRef,
		"status":       "DRAFT",
		"items": []map[string]any{
			{"productId": prodRef, "productName": "Test Shoe", "variantId": "v1", "size": "42", "quantity": 5, "unitCost": 2000, "totalCost": 10000},
		},
	})
	if poW.Code != http.StatusCreated {
		t.Fatalf("CreatePO failed: %d (%s)", poW.Code, poW.Body.String())
	}
	var poObj map[string]any
	_ = json.Unmarshal(poW.Body.Bytes(), &poObj)
	poID, _ := poObj["id"].(string)
	if len(poID) != auth.StandardRefLength || !strings.HasPrefix(poID, auth.RefPrefixPO) {
		t.Fatalf("expected 8-char %s* ref for PO, got %q", auth.RefPrefixPO, poID)
	}
	if _, hasOld := poObj["poNumber"]; hasOld {
		t.Fatalf("expected poNumber field removed from PO payload, got %v", poObj)
	}
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM purchase_orders WHERE ref = ?`, poID)
	})

	grnW := env.authedMultipartData(http.MethodPost, "/api/v1/erp/inventory/grn", map[string]any{
		"purchaseOrderId": poID,
		"supplierId":      supID,
		"supplierName":    "RefTest Supplier",
		"receivedDate":    "2026-12-05",
		"status":          "DRAFT",
		"items": []map[string]any{
			{"productId": prodRef, "productName": "Test Shoe", "variantId": "v1", "size": "42", "orderedQuantity": 5, "receivedQuantity": 5, "unitCost": 2000, "totalCost": 10000, "stockId": stockRef},
		},
	})
	if grnW.Code != http.StatusCreated {
		t.Fatalf("CreateGRN failed: %d (%s)", grnW.Code, grnW.Body.String())
	}
	var grnObj map[string]any
	_ = json.Unmarshal(grnW.Body.Bytes(), &grnObj)
	grnID, _ := grnObj["id"].(string)
	if len(grnID) != auth.StandardRefLength || !strings.HasPrefix(grnID, auth.RefPrefixGRN) {
		t.Fatalf("expected 8-char %s* ref for GRN, got %q", auth.RefPrefixGRN, grnID)
	}
	if _, hasOld := grnObj["grnNumber"]; hasOld {
		t.Fatalf("expected grnNumber field removed from GRN payload, got %v", grnObj)
	}
	if _, hasOldPO := grnObj["poNumber"]; hasOldPO {
		t.Fatalf("expected poNumber field removed from GRN payload, got %v", grnObj)
	}
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM grns WHERE ref = ?`, grnID)
	})

	adjW := env.authedMultipartData(http.MethodPost, "/api/v1/erp/inventory/adjustments", map[string]any{
		"type":   "add",
		"reason": "RefTest count",
		"status": "DRAFT",
		"items": []map[string]any{
			{"productId": prodRef, "productName": "Test Shoe", "variantId": "v1", "size": "42", "quantity": 1, "stockId": stockRef},
		},
	})
	if adjW.Code != http.StatusCreated {
		t.Fatalf("CreateAdjustment failed: %d (%s)", adjW.Code, adjW.Body.String())
	}
	var adjObj map[string]any
	_ = json.Unmarshal(adjW.Body.Bytes(), &adjObj)
	adjID, _ := adjObj["id"].(string)
	if len(adjID) != auth.StandardRefLength || !strings.HasPrefix(adjID, auth.RefPrefixAdjustment) {
		t.Fatalf("expected 8-char %s* ref for adjustment, got %q", auth.RefPrefixAdjustment, adjID)
	}
	if _, hasOld := adjObj["adjustmentNumber"]; hasOld {
		t.Fatalf("expected adjustmentNumber field removed from adjustment payload, got %v", adjObj)
	}
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM inventory_adjustments WHERE ref = ?`, adjID)
	})

	// Test mixed-type adjustment (multiple items with distinct types in one document)
	mixW := env.authedMultipartData(http.MethodPost, "/api/v1/erp/inventory/adjustments", map[string]any{
		"reason": "Mixed count & damage test",
		"status": "SUBMITTED",
		"items": []map[string]any{
			{"type": "add", "productId": prodRef, "productName": "Test Shoe", "variantId": "v1", "size": "42", "quantity": 4, "stockId": stockRef},
			{"type": "damage", "productId": prodRef, "productName": "Test Shoe", "variantId": "v1", "size": "42", "quantity": 1, "stockId": stockRef},
		},
	})
	if mixW.Code != http.StatusCreated {
		t.Fatalf("CreateAdjustment mixed failed: %d (%s)", mixW.Code, mixW.Body.String())
	}
	var mixObj map[string]any
	_ = json.Unmarshal(mixW.Body.Bytes(), &mixObj)
	mixID, _ := mixObj["id"].(string)
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM inventory_adjustments WHERE ref = ?`, mixID)
	})
	if mixObj["type"] != "mixed" {
		t.Fatalf("expected adjustment type 'mixed', got %v", mixObj["type"])
	}
	appW := env.authedMultipartData(http.MethodPatch, "/api/v1/erp/inventory/adjustments/"+mixID+"/status", map[string]any{
		"status": "APPROVED",
	})
	if appW.Code != http.StatusOK {
		t.Fatalf("Approve mixed adjustment failed: %d (%s)", appW.Code, appW.Body.String())
	}
	mixChkW := env.authedGet("/api/v1/erp/inventory/check-quantity?productId=" + prodRef + "&variantId=v1&size=42&stockId=" + stockRef)
	if mixChkW.Code != http.StatusOK || !strings.Contains(mixChkW.Body.String(), `"quantity":15`) {
		t.Fatalf("expected stock quantity 15 after +4 add and -1 damage, got %d %s", mixChkW.Code, mixChkW.Body.String())
	}
}

func TestPOSCartOrdersExchangesAndPettyCash(t *testing.T) {
	env := newTestEnv(t)
	stockRef, prodRef, _, _, _ := env.seedStockAndProduct(10, 2800, 4800)

	for _, ep := range []string{
		"/api/v1/pos/stocks",
		"/api/v1/pos/payment-methods",
		"/api/v1/pos/petty-cash/categories?type=expense",
		"/api/v1/pos/petty-cash?stockId=" + stockRef,
		"/api/v1/pos/exchange?list=true",
		"/api/v1/pos/products?stockId=" + stockRef + "&page=1&size=10",
		"/api/v1/pos/orders/today-count?stockId=" + stockRef,
		"/api/v1/pos/orders/processing-count",
	} {
		if w := env.authedGet(ep); w.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", ep, w.Code, w.Body.String())
		}
	}

	// Verify /pos/orders/processing-count strictly increments only for current Asia/Colombo month Processing website orders.
	baseW := env.authedGet("/api/v1/pos/orders/processing-count")
	if baseW.Code != http.StatusOK {
		t.Fatalf("baseline GET /pos/orders/processing-count failed: %d (%s)", baseW.Code, baseW.Body.String())
	}
	var baseResp struct {
		Count int `json:"count"`
	}
	_ = json.Unmarshal(baseW.Body.Bytes(), &baseResp)

	curProcRef := auth.NewRef("PPROC-CUR-", 5, true)
	oldProcRef := auth.NewRef("PPROC-OLD-", 5, true)
	t.Cleanup(func() {
		cleanupTestOrder(env, curProcRef)
		cleanupTestOrder(env, oldProcRef)
	})
	colombo := time.FixedZone("Asia/Colombo", 5*3600+30*60)
	nowCol := time.Now().In(colombo)
	curCreated := time.Date(nowCol.Year(), nowCol.Month(), nowCol.Day(), 10, 0, 0, 0, colombo).UTC()
	prevMonthLastDay := time.Date(nowCol.Year(), nowCol.Month(), 1, 0, 0, 0, 0, colombo).Add(-2 * time.Hour).UTC()
	for _, row := range []struct {
		ref string
		ts  time.Time
	}{
		{curProcRef, curCreated},
		{oldProcRef, prevMonthLastDay},
	} {
		if _, err := env.DB.Exec(
			`INSERT INTO orders (ref, source_from, status, payment_status, total, paid_amount, refunded_amount, net_total, created_at, updated_at)
			 VALUES (?, 'Website', 'Processing', 'Pending', 5000, 0, 0, 5000, ?, ?)`,
			row.ref, row.ts, row.ts,
		); err != nil {
			t.Fatalf("seed processing order %s: %v", row.ref, err)
		}
	}
	procW := env.authedGet("/api/v1/pos/orders/processing-count")
	if procW.Code != http.StatusOK {
		t.Fatalf("GET /pos/orders/processing-count failed: %d (%s)", procW.Code, procW.Body.String())
	}
	var procResp struct {
		Count int `json:"count"`
	}
	_ = json.Unmarshal(procW.Body.Bytes(), &procResp)
	if procResp.Count != baseResp.Count+1 {
		t.Fatalf("expected processing-count %d (baseline %d + 1 current-month, excluding previous month), got %d (%s)", baseResp.Count+1, baseResp.Count, procResp.Count, procW.Body.String())
	}

	// 1. POS Cart Add -> Update -> ClearAll restocks inventory atomically
	addCart := env.authedJSON(http.MethodPost, "/api/v1/pos/cart", domain.POSCartItem{
		ItemID:      prodRef,
		VariantID:   "v1",
		Name:        "Shoe",
		VariantName: "Black",
		Size:        "42",
		Quantity:    2,
		Price:       4800,
		BuyingPrice: 2800,
		StockID:     stockRef,
	})
	if addCart.Code != http.StatusOK {
		t.Fatalf("POST /pos/cart failed: %d (%s)", addCart.Code, addCart.Body.String())
	}
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM pos_cart WHERE stock_ref = ?`, stockRef)
	})

	var qtyAfterAdd int
	_ = env.DB.QueryRow(`SELECT quantity FROM stock_inventory WHERE product_id = (SELECT id FROM products WHERE ref = ?) AND size = '42'`, prodRef).Scan(&qtyAfterAdd)
	if qtyAfterAdd != 8 {
		t.Fatalf("expected inventory deducted to 8 after adding 2 to cart, got %d", qtyAfterAdd)
	}

	if cartW := env.authedGet("/api/v1/pos/cart?stockId=" + stockRef); cartW.Code != http.StatusOK {
		t.Fatalf("GET /pos/cart failed: %d (%s)", cartW.Code, cartW.Body.String())
	}

	clearW := env.authedJSON(http.MethodDelete, "/api/v1/pos/cart", map[string]any{
		"clearAll": true,
		"stockId":  stockRef,
	})
	if clearW.Code != http.StatusOK {
		t.Fatalf("DELETE /pos/cart clearAll failed: %d (%s)", clearW.Code, clearW.Body.String())
	}
	var qtyAfterClear int
	_ = env.DB.QueryRow(`SELECT quantity FROM stock_inventory WHERE product_id = (SELECT id FROM products WHERE ref = ?) AND size = '42'`, prodRef).Scan(&qtyAfterClear)
	if qtyAfterClear != 10 {
		t.Fatalf("expected inventory restocked to 10 after clearing cart, got %d", qtyAfterClear)
	}

	// 2. OrderRepository CryptoJS encryption + POS exchange eligibility
	orderRef := auth.NewRef("TSTORD-", 8, true)
	orderRepo := repository.NewOrderRepository(env.DB, env.EncKey)
	uRef := "test-cashier"
	created, err := orderRepo.CreatePOSOrder(context.Background(), domain.Order{
		OrderID:       orderRef,
		UserID:        &uRef,
		PaymentStatus: "Paid",
		PaymentMethod: "Cash",
		Total:         4500,
		Status:        "Completed",
		StockID:       stockRef,
		Customer: &domain.Customer{
			Name:    "Kasun Perera",
			Email:   "kasun@example.com",
			Phone:   "0771234567",
			Address: "123 Galle Road, Colombo 03",
		},
		Items: []domain.OrderItem{
			{ItemID: prodRef, VariantID: "v1", Size: "42", Name: "Test Runner", Quantity: 1, Price: 4500},
		},
	}, 0)
	if err != nil {
		t.Fatalf("CreatePOSOrder failed: %v", err)
	}
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM orders WHERE ref = ?`, orderRef)
	})
	if created.Customer == nil || created.Customer.Phone != "0771234567" || created.Customer.Email != "kasun@example.com" {
		t.Fatalf("expected decrypted customer fields, got %+v", created.Customer)
	}

	var rawPhone string
	if err := env.DB.QueryRow(`SELECT COALESCE(customer_phone,'') FROM orders WHERE ref = ?`, orderRef).Scan(&rawPhone); err != nil {
		t.Fatalf("read encrypted phone failed: %v", err)
	}
	if rawPhone == "0771234567" || len(rawPhone) < 12 {
		t.Fatalf("expected encrypted phone in DB, got %q", rawPhone)
	}

	// Verify GET /api/v1/pos/orders returns today's recent POS orders capped at limit
	listW := env.authedGet("/api/v1/pos/orders?stockId=" + stockRef + "&limit=10")
	if listW.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/pos/orders failed: %d (%s)", listW.Code, listW.Body.String())
	}
	var listedOrders []domain.Order
	if err := json.Unmarshal(listW.Body.Bytes(), &listedOrders); err != nil {
		t.Fatalf("unmarshal GET /api/v1/pos/orders failed: %v (%s)", err, listW.Body.String())
	}
	foundOrder := false
	for _, lo := range listedOrders {
		if lo.OrderID == orderRef {
			foundOrder = true
			break
		}
	}
	if !foundOrder || len(listedOrders) > 10 {
		t.Fatalf("expected %q in today's recent <=10 POS orders, got len=%d (%s)", orderRef, len(listedOrders), listW.Body.String())
	}

	exW := env.authedGet("/api/v1/pos/exchange?orderId=" + orderRef)
	if exW.Code != http.StatusOK {
		t.Fatalf("GET exchange eligibility failed: %d (%s)", exW.Code, exW.Body.String())
	}
	var exResp map[string]any
	_ = json.Unmarshal(exW.Body.Bytes(), &exResp)
	if elig, _ := exResp["eligible"].(bool); !elig {
		t.Fatalf("expected fresh POS order to be exchange-eligible, got: %s", exW.Body.String())
	}

	// 3. eBill missing phone validation
	ebW := env.authedJSON(http.MethodPost, "/api/v1/pos/ebill", map[string]string{"orderId": orderRef})
	if ebW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when phone is omitted on ebill, got %d (%s)", ebW.Code, ebW.Body.String())
	}

	// 4. eBill SMS sends canonical apex URL without www/duplicated domain
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM notifications_sent WHERE order_ref = ?`, orderRef)
	})
	ebOK := env.authedJSON(http.MethodPost, "/api/v1/pos/ebill", map[string]string{
		"orderId": orderRef,
		"phone":   "0771234567",
	})
	if ebOK.Code != http.StatusOK {
		t.Fatalf("expected 200 on POS ebill send, got %d (%s)", ebOK.Code, ebOK.Body.String())
	}
	var smsContent string
	if err := env.DB.QueryRow(`SELECT content FROM notifications_sent WHERE order_ref = ? AND type = 'EBILL_SMS' LIMIT 1`, orderRef).Scan(&smsContent); err != nil {
		t.Fatalf("read EBILL_SMS notification failed: %v", err)
	}
	wantURL := "https://neverbe.lk/ebill/" + orderRef
	if !strings.Contains(smsContent, wantURL) || strings.Contains(smsContent, "www.neverbe.lk") || strings.Contains(smsContent, "neverbe.lk/neverbe.lk") {
		t.Fatalf("unexpected eBill SMS content %q (expected canonical %q)", smsContent, wantURL)
	}
}

func TestMixedNegativeAndPositiveSizeStockIsInStock(t *testing.T) {
	env := newTestEnv(t)

	stockRef, prodRef, stockID, prodID, invRef := env.seedStockAndProduct(1, 2000, 5000)

	// Add size 41 on the same variant with negative stock (-2) while size 40/42 stays positive (+1)
	negRef := "inv-neg-" + strings.ToLower(auth.NewRef("", 6, true))
	if _, err := env.DB.Exec(
		`INSERT INTO stock_inventory (ref, product_id, variant_ref, size, stock_id, quantity) VALUES (?, ?, 'v1', '41', ?, -2)`,
		negRef, prodID, stockID,
	); err != nil {
		t.Fatalf("insert negative stock row: %v", err)
	}
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM stock_inventory WHERE ref = ?`, negRef)
	})
	if _, err := env.DB.Exec(`UPDATE product_variants SET sizes = '["41","42"]' WHERE product_id = ? AND ref = 'v1'`, prodID); err != nil {
		t.Fatalf("update variant sizes: %v", err)
	}

	// Trigger RecalculateProductStockTx via inventory update on the positive row
	putW := env.authedMultipartData(http.MethodPut, "/api/v1/erp/inventory/"+invRef, map[string]any{"quantity": 1})
	if putW.Code != http.StatusOK {
		t.Fatalf("PUT inventory failed: %d (%s)", putW.Code, putW.Body.String())
	}

	var inStock bool
	var totalStock int
	if err := env.DB.QueryRow(`SELECT in_stock, total_stock FROM products WHERE id = ?`, prodID).Scan(&inStock, &totalStock); err != nil {
		t.Fatalf("query product stock: %v", err)
	}
	if !inStock || totalStock != 1 {
		t.Fatalf("expected inStock=true and totalStock=1 despite negative size -2, got inStock=%v totalStock=%d", inStock, totalStock)
	}

	// Confirm web product endpoint reflects inStock=true and totalStock=1 (if onlineStock matches seeded stockRef or via DB)
	catRepo := repository.NewCatalogRepository(env.DB)
	if onlineRef := catRepo.GetOnlineStockRef(context.Background()); onlineRef == stockRef {
		batchW := env.doReq(http.MethodGet, "/api/v1/web/inventory/batch?productId="+prodRef+"&variantId=v1&sizes=41,42", "", nil, "")
		if batchW.Code != http.StatusOK {
			t.Fatalf("GET web batch stock failed: %d (%s)", batchW.Code, batchW.Body.String())
		}
		var batchResp struct {
			Stock map[string]int `json:"stock"`
		}
		_ = json.Unmarshal(batchW.Body.Bytes(), &batchResp)
		if batchResp.Stock["41"] != 0 || batchResp.Stock["42"] != 1 {
			t.Fatalf("expected clamped web batch stock {41:0, 42:1}, got %+v", batchResp.Stock)
		}
	}

	webProdW := env.doReq(http.MethodGet, "/api/v1/web/products/"+prodRef, "", nil, "")
	if webProdW.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/web/products/%s failed: %d (%s)", prodRef, webProdW.Code, webProdW.Body.String())
	}
	var prodResp struct {
		InStock    bool `json:"inStock"`
		TotalStock int  `json:"totalStock"`
	}
	_ = json.Unmarshal(webProdW.Body.Bytes(), &prodResp)
	if !prodResp.InStock || prodResp.TotalStock != 1 {
		t.Fatalf("expected web product inStock=true totalStock=1, got %+v", prodResp)
	}
}

func makeTestShoePNG(bg, upper, sole color.RGBA, flip bool) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 96, 96))
	for y := 0; y < 96; y++ {
		for x := 0; x < 96; x++ {
			img.SetRGBA(x, y, bg)
		}
	}
	for y := 30; y < 60; y++ {
		for x := 16; x < 76; x++ {
			px := x
			if flip {
				px = 95 - x
			}
			img.SetRGBA(px, y, upper)
		}
	}
	for y := 60; y < 70; y++ {
		for x := 14; x < 80; x++ {
			px := x
			if flip {
				px = 95 - x
			}
			img.SetRGBA(px, y, sole)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestPOSImageSearch(t *testing.T) {
	env := newTestEnv(t)

	redPNG := makeTestShoePNG(
		color.RGBA{255, 255, 255, 255},
		color.RGBA{210, 30, 30, 255},
		color.RGBA{30, 30, 30, 255},
		false,
	)
	bluePNG := makeTestShoePNG(
		color.RGBA{255, 255, 255, 255},
		color.RGBA{25, 90, 215, 255},
		color.RGBA{240, 240, 240, 255},
		false,
	)

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		if strings.Contains(r.URL.Path, "blue") {
			_, _ = w.Write(bluePNG)
			return
		}
		_, _ = w.Write(redPNG)
	}))
	defer imgSrv.Close()

	// Seed two products in the same POS stock so POS endpoint scores against both.
	stockRef, redRef, stockID, redID, _ := env.seedStockAndProduct(5, 3000, 5500)
	blueSuffix := strings.ToLower(auth.NewRef("sb-", 5, true))
	blueRef := "pr-" + blueSuffix
	blueInvRef := "iv-" + blueSuffix
	blueRes, err := env.DB.Exec(
		`INSERT INTO products (ref, name, name_lower, category, brand, buying_price, selling_price, market_price, discount, listing, status, is_deleted, total_stock, in_stock, thumbnail_url)
		 VALUES (?, ?, ?, 'Sneakers', 'Adidas', 3000, 5500, 6000, 0, 1, 1, 0, 5, 1, ?)`,
		blueRef, "Blue Shoe "+blueSuffix, "blue shoe "+blueSuffix, imgSrv.URL+"/blue.png",
	)
	if err != nil {
		t.Fatalf("seed blue product: %v", err)
	}
	blueID, _ := blueRes.LastInsertId()
	t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM stock_inventory WHERE ref = ?`, blueInvRef)
		_, _ = env.DB.Exec(`DELETE FROM product_variants WHERE product_id = ?`, blueID)
		_, _ = env.DB.Exec(`DELETE FROM products WHERE id = ?`, blueID)
	})
	if _, err := env.DB.Exec(`INSERT INTO product_variants (ref, product_id, variant_name, sizes, status, is_deleted) VALUES ('v1', ?, 'Blue', '["42"]', 1, 0)`, blueID); err != nil {
		t.Fatalf("seed blue variant: %v", err)
	}
	if _, err := env.DB.Exec(`INSERT INTO stock_inventory (ref, product_id, variant_ref, size, stock_id, quantity) VALUES (?, ?, 'v1', '42', ?, 5)`, blueInvRef, blueID, stockID); err != nil {
		t.Fatalf("seed blue inventory: %v", err)
	}
	if _, err := env.DB.Exec(`UPDATE products SET thumbnail_url = ? WHERE id = ?`, imgSrv.URL+"/red.png", redID); err != nil {
		t.Fatalf("set red thumbnail: %v", err)
	}

	mirroredRedQuery := makeTestShoePNG(
		color.RGBA{255, 255, 255, 255},
		color.RGBA{210, 30, 30, 255},
		color.RGBA{30, 30, 30, 255},
		true,
	)

	// 1. POS multipart image search matches the red shoe first even when query is mirrored.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("stockId", stockRef)
	_ = mw.WriteField("limit", "10")
	fw, _ := mw.CreateFormFile("image", "query.png")
	_, _ = fw.Write(mirroredRedQuery)
	_ = mw.Close()

	posW := env.doReq(http.MethodPost, "/api/v1/pos/products/image-search", env.AdminToken, body.Bytes(), mw.FormDataContentType())
	if posW.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/pos/products/image-search multipart failed: %d (%s)", posW.Code, posW.Body.String())
	}
	var posHits []domain.Product
	if err := json.Unmarshal(posW.Body.Bytes(), &posHits); err != nil {
		t.Fatalf("decode pos hits: %v", err)
	}
	if len(posHits) == 0 || posHits[0].ID != redRef {
		t.Fatalf("expected POS top hit %s, got %+v", redRef, posHits)
	}

	// 2. POS JSON base64 payload matches the blue shoe first.
	jsonW := env.authedJSON(http.MethodPost, "/api/v1/pos/products/image-search", map[string]any{
		"stockId":     stockRef,
		"limit":       5,
		"imageBase64": "data:image/png;base64," + base64.StdEncoding.EncodeToString(bluePNG),
	})
	if jsonW.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/pos/products/image-search json failed: %d (%s)", jsonW.Code, jsonW.Body.String())
	}
	var jsonHits []domain.Product
	_ = json.Unmarshal(jsonW.Body.Bytes(), &jsonHits)
	if len(jsonHits) == 0 || jsonHits[0].ID != blueRef {
		t.Fatalf("expected POS JSON top hit %s, got %+v", blueRef, jsonHits)
	}
}

func TestPOSPromotionsAndCartDiscountScaling(t *testing.T) {
	env := newTestEnv(t)
	stockRef, prodRef, _, _, _ := env.seedStockAndProduct(10, 3000, 6000)

	promoRef := auth.NewRef("TPOSPRM-", 5, true)
	resPromo, err := env.DB.Exec(
		`INSERT INTO promotions (ref, name, description, type, status, conditions, actions, usage_limit, usage_count, stackable, priority, is_active, is_deleted, created_at, updated_at)
		 VALUES (?, 'POS 2-Pair Deal', 'Save 1500 on 2 items', 'FIXED', 'ACTIVE', '[{"type":"MIN_QUANTITY","value":2}]', '[{"type":"FIXED_OFF","value":1500}]', 5, 0, 0, 100, 1, 0, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		promoRef,
	)
	if err != nil {
		t.Fatalf("seed POS promotion: %v", err)
	}
	promoID, _ := resPromo.LastInsertId()
	t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM promotions WHERE id = ?`, promoID)
		_, _ = env.DB.Exec(`DELETE FROM pos_cart WHERE stock_ref = ?`, stockRef)
	})

	// 1. GET /api/v1/pos/promotions returns seeded active promo.
	promoW := env.authedGet("/api/v1/pos/promotions")
	if promoW.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/pos/promotions failed: %d (%s)", promoW.Code, promoW.Body.String())
	}
	if !strings.Contains(promoW.Body.String(), promoRef) {
		t.Fatalf("expected %s in GET /api/v1/pos/promotions, got %s", promoRef, promoW.Body.String())
	}

	// 2. Adding the same discounted line item twice accumulates line discount alongside quantity.
	for i := 0; i < 2; i++ {
		wCart := env.authedMultipartData(http.MethodPost, "/api/v1/pos/cart", domain.POSCartItem{
			ItemID:      prodRef,
			VariantID:   "v1",
			Name:        "Shoe",
			VariantName: "Black",
			Size:        "42",
			Quantity:    1,
			Price:       6000,
			Discount:    500,
			StockID:     stockRef,
		})
		if wCart.Code != http.StatusOK {
			t.Fatalf("POST /api/v1/pos/cart #%d failed: %d (%s)", i+1, wCart.Code, wCart.Body.String())
		}
	}
	cartW := env.authedGet("/api/v1/pos/cart?stockId=" + stockRef)
	var cartList []domain.POSCartItem
	if err := json.Unmarshal(cartW.Body.Bytes(), &cartList); err != nil {
		t.Fatalf("decode pos cart: %v", err)
	}
	if len(cartList) != 1 || cartList[0].Quantity != 2 || cartList[0].Discount != 1000 {
		t.Fatalf("expected quantity=2 and scaled discount=1000, got %+v", cartList)
	}

	// 3. POST /api/v1/pos/orders computes incremental promotion discount (1500 - 1000 = 500) & tracks promo usage.
	orderRef := auth.NewRef("TPOSORD-", 5, true)
	t.Cleanup(func() {
		cleanupTestOrder(env, orderRef)
	})
	ordW := env.authedJSON(http.MethodPost, "/api/v1/pos/orders", domain.Order{
		OrderID:             orderRef,
		StockID:             stockRef,
		From:                "Store",
		PaymentMethod:       "CASH",
		PaymentStatus:       "Paid",
		Status:              "Completed",
		Total:               10500,
		Discount:            1500,
		PromotionDiscount:   500,
		AppliedPromotionID:  promoRef,
		AppliedPromotionIDs: []string{promoRef},
		Items: []domain.OrderItem{
			{
				ItemID:      prodRef,
				VariantID:   "v1",
				Name:        "Shoe",
				VariantName: "Black",
				Size:        "42",
				Quantity:    2,
				Price:       6000,
				Discount:    1000,
			},
		},
		PaymentReceived: []domain.OrderPayment{
			{ID: "p1", PaymentMethod: "cash", Amount: 10500},
		},
	})
	if ordW.Code != http.StatusCreated && ordW.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/pos/orders with promo failed: %d (%s)", ordW.Code, ordW.Body.String())
	}
	var envelope struct {
		Order domain.Order `json:"order"`
	}
	if err := json.Unmarshal(ordW.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode pos order envelope: %v", err)
	}
	created := envelope.Order
	if created.PromotionDiscount != 500 || created.AppliedPromotionID != promoRef || created.Discount != 1500 {
		t.Fatalf("expected promoDiscount=500 appliedPromotionId=%s totalDiscount=1500, got %+v", promoRef, created)
	}

	var usageCount int
	_ = env.DB.QueryRow(`SELECT usage_count FROM promotions WHERE id = ?`, promoID).Scan(&usageCount)
	if usageCount != 1 {
		t.Fatalf("expected promotion usage_count=1 after POS order, got %d", usageCount)
	}
}
