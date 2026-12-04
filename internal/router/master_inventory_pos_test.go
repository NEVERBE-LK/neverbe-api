package router_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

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
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM brands WHERE ref = ?`, brID)
	})

	if getB := env.authedGet("/api/v1/erp/master/brands/" + brID); getB.Code != http.StatusOK {
		t.Fatalf("GetBrand failed: %d (%s)", getB.Code, getB.Body.String())
	}
	if delB := env.doReq(http.MethodDelete, "/api/v1/erp/master/brands/"+brID, env.AdminToken, nil, ""); delB.Code != http.StatusOK {
		t.Fatalf("DeleteBrand failed: %d (%s)", delB.Code, delB.Body.String())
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
}
