package router_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"server/internal/auth"
)

func seedOrderTestFixtures(t *testing.T, env *testEnv) (stockRef, productRef, variantRef, size string) {
	t.Helper()
	stockRef = auth.NewRef("STK-LC-", 5, true)
	productRef = auth.NewRef("PRD-LC-", 5, true)
	variantRef = auth.NewRef("VAR-LC-", 5, true)
	size = "42"

	res, err := env.DB.Exec(
		`INSERT INTO stocks (ref, name, status, is_deleted) VALUES (?, 'Lifecycle Stock', 1, 0)`,
		stockRef,
	)
	if err != nil {
		t.Fatalf("seed stock: %v", err)
	}
	stockID, _ := res.LastInsertId()

	pRes, err := env.DB.Exec(
		`INSERT INTO products (ref, name, name_lower, buying_price, selling_price, market_price, status, is_deleted)
		 VALUES (?, 'Lifecycle Sneaker', 'lifecycle sneaker', 3000.00, 5000.00, 6000.00, 1, 0)`,
		productRef,
	)
	if err != nil {
		t.Fatalf("seed product: %v", err)
	}
	prodID, _ := pRes.LastInsertId()

	if _, err := env.DB.Exec(
		`INSERT INTO product_variants (product_id, ref, variant_name, sizes, status, is_deleted)
		 VALUES (?, ?, 'Black', '["42","43"]', 1, 0)`,
		prodID, variantRef,
	); err != nil {
		t.Fatalf("seed variant: %v", err)
	}

	if _, err := env.DB.Exec(
		`INSERT INTO stock_inventory (ref, product_id, variant_ref, size, stock_id, quantity)
		 VALUES (?, ?, ?, ?, ?, 10), (?, ?, ?, '43', ?, 10)`,
		auth.NewRef("INV-LC-", 6, true), prodID, variantRef, size, stockID,
		auth.NewRef("INV-LC-", 6, true), prodID, variantRef, stockID,
	); err != nil {
		t.Fatalf("seed inventory: %v", err)
	}

	t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM stock_inventory WHERE stock_id = ?`, stockID)
		_, _ = env.DB.Exec(`DELETE FROM product_variants WHERE ref = ?`, variantRef)
		_, _ = env.DB.Exec(`DELETE FROM products WHERE ref = ?`, productRef)
		_, _ = env.DB.Exec(`DELETE FROM stocks WHERE ref = ?`, stockRef)
	})
	return stockRef, productRef, variantRef, size
}

func getInvQty(t *testing.T, env *testEnv, stockRef, productRef, variantRef, size string) int {
	t.Helper()
	var qty int
	if err := env.DB.QueryRow(
		`SELECT si.quantity
		 FROM stock_inventory si
		 JOIN stocks s ON s.id = si.stock_id
		 JOIN products p ON p.id = si.product_id
		 WHERE s.ref = ? AND p.ref = ? AND si.variant_ref = ? AND si.size = ?`,
		stockRef, productRef, variantRef, size,
	).Scan(&qty); err != nil {
		t.Fatalf("query inventory qty: %v", err)
	}
	return qty
}

func cleanupTestOrder(env *testEnv, orderRef string) {
	_, _ = env.DB.Exec(`DELETE FROM notifications_sent WHERE order_ref = ?`, orderRef)
	_, _ = env.DB.Exec(`DELETE FROM erp_notifications WHERE JSON_UNQUOTE(JSON_EXTRACT(metadata, '$.orderId')) = ?`, orderRef)
	_, _ = env.DB.Exec(`DELETE FROM credit_notes WHERE order_ref = ?`, orderRef)
	_, _ = env.DB.Exec(`DELETE FROM order_returns WHERE order_ref = ?`, orderRef)
	_, _ = env.DB.Exec(`DELETE FROM exchanges WHERE original_order_ref = ?`, orderRef)
	_, _ = env.DB.Exec(`DELETE FROM orders WHERE ref = ?`, orderRef)
}

func TestWebsiteOrderFullLifecycleAndReturns(t *testing.T) {
	env := newTestEnv(t)
	stockRef, productRef, variantRef, size := seedOrderTestFixtures(t, env)
	orderRef := auth.NewRef("WLC-", 6, true)
	t.Cleanup(func() { cleanupTestOrder(env, orderRef) })

	// 1. Create manual Pending COD Website order (qty=2, price=5000, shipping=400 => total=10400)
	createBody, _ := json.Marshal(map[string]any{
		"orderId":       orderRef,
		"from":          "Website",
		"stockId":       stockRef,
		"status":        "Pending",
		"paymentStatus": "Pending",
		"paymentMethod": "COD",
		"shippingFee":   400,
		"total":         10400,
		"customer": map[string]any{
			"name":  "Kasun Perera",
			"email": "kasun@example.com",
			"phone": "0771112223",
		},
		"items": []map[string]any{
			{
				"itemId":      productRef,
				"variantId":   variantRef,
				"name":        "Lifecycle Sneaker",
				"variantName": "Black",
				"size":        size,
				"quantity":    2,
				"price":       5000,
				"buyingPrice": 3000,
			},
		},
	})
	w := env.doReq(http.MethodPost, "/api/v1/erp/orders", env.AdminToken, createBody, "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("create order expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if q := getInvQty(t, env, stockRef, productRef, variantRef, size); q != 8 {
		t.Fatalf("expected stock deducted to 8, got %d", q)
	}

	// 2. Illegal jump Pending -> Shipped must fail (400)
	shipBody, _ := json.Marshal(map[string]any{"courier": "Domex", "trackingNumber": "DMX-999"})
	w = env.doReq(http.MethodPost, "/api/v1/erp/orders/"+orderRef+"/ship", env.AdminToken, shipBody, "application/json")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected Pending -> Shipped rejected with 400, got %d: %s", w.Code, w.Body.String())
	}

	// 3. Edit items pre-ship while unpaid (change qty 2 -> 3 => stock 8 -> 7, total -> 15400)
	editItemsBody, _ := json.Marshal(map[string]any{
		"items": []map[string]any{
			{
				"itemId":      productRef,
				"variantId":   variantRef,
				"name":        "Lifecycle Sneaker",
				"variantName": "Black",
				"size":        size,
				"quantity":    3,
				"price":       5000,
				"buyingPrice": 3000,
			},
		},
		"shippingFee": 400,
	})
	w = env.doReq(http.MethodPatch, "/api/v1/erp/orders/"+orderRef+"/items", env.AdminToken, editItemsBody, "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("edit items expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if q := getInvQty(t, env, stockRef, productRef, variantRef, size); q != 7 {
		t.Fatalf("expected stock delta 8 -> 7, got %d", q)
	}

	// 4. Confirm Pending -> Processing
	w = env.doReq(http.MethodPost, "/api/v1/erp/orders/"+orderRef+"/confirm", env.AdminToken, []byte(`{}`), "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("confirm expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// 5. Ship without tracking must fail, then Ship with courier + tracking succeeds
	w = env.doReq(http.MethodPost, "/api/v1/erp/orders/"+orderRef+"/ship", env.AdminToken, []byte(`{"courier":"Domex"}`), "application/json")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected ship without tracking 400, got %d", w.Code)
	}
	w = env.doReq(http.MethodPost, "/api/v1/erp/orders/"+orderRef+"/ship", env.AdminToken, shipBody, "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("ship expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// 6. Editing items after Shipped MUST fail (invoice locked)
	w = env.doReq(http.MethodPatch, "/api/v1/erp/orders/"+orderRef+"/items", env.AdminToken, editItemsBody, "application/json")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected editing items after Shipped to fail 400, got %d", w.Code)
	}

	// 7. Deliver (Shipped -> Delivered), then try Complete while Unpaid (must fail!)
	w = env.doReq(http.MethodPost, "/api/v1/erp/orders/"+orderRef+"/deliver", env.AdminToken, []byte(`{}`), "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("deliver expected 200, got %d: %s", w.Code, w.Body.String())
	}
	w = env.doReq(http.MethodPost, "/api/v1/erp/orders/"+orderRef+"/complete", env.AdminToken, []byte(`{}`), "application/json")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected complete while unpaid to fail 400, got %d", w.Code)
	}

	// 8. Record COD Payment (15400) -> auto-advances Delivered -> Completed
	payBody, _ := json.Marshal(map[string]any{
		"amount":            15400,
		"paymentMethod":     "COD",
		"paymentType":       "COD_SETTLEMENT",
		"referenceId":       "COD-SETTLE-1",
		"autoAdvanceStatus": true,
	})
	w = env.doReq(http.MethodPost, "/api/v1/erp/orders/"+orderRef+"/payments", env.AdminToken, payBody, "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("record payment expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// 9. Partial Return of 1 unit RESTOCKABLE + 1 unit DAMAGED => stock restores +1 (7 -> 8), CRN generated
	retBody, _ := json.Marshal(map[string]any{
		"returnType":   "CUSTOMER_RETURN",
		"reason":       "Size & defect",
		"refundMethod": "BANK_TRANSFER",
		"referenceNo":  "REF-BNK-1",
		"items": []map[string]any{
			{"itemId": productRef, "variantId": variantRef, "size": size, "quantity": 1, "condition": "RESTOCKABLE"},
			{"itemId": productRef, "variantId": variantRef, "size": size, "quantity": 1, "condition": "DAMAGED"},
		},
	})
	w = env.doReq(http.MethodPost, "/api/v1/erp/orders/"+orderRef+"/returns", env.AdminToken, retBody, "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("partial return expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if q := getInvQty(t, env, stockRef, productRef, variantRef, size); q != 8 {
		t.Fatalf("expected ONLY restockable unit restored (7 -> 8), got %d", q)
	}

	var retResp struct {
		Return     struct{ ID string } `json:"return"`
		CreditNote struct {
			ID     string  `json:"id"`
			Amount float64 `json:"amount"`
		} `json:"creditNote"`
		Order struct {
			Status        string  `json:"status"`
			PaymentStatus string  `json:"paymentStatus"`
			Total         float64 `json:"total"`
			Refunded      float64 `json:"refundedAmount"`
		} `json:"order"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &retResp); err != nil {
		t.Fatalf("unmarshal return resp: %v", err)
	}
	if retResp.Return.ID == "" || retResp.CreditNote.ID == "" {
		t.Fatalf("expected sequential RET and CRN refs, got ret=%q cn=%q", retResp.Return.ID, retResp.CreditNote.ID)
	}
	if retResp.Order.Total != 15400 {
		t.Fatalf("original invoice total must remain immutable (15400), got %.2f", retResp.Order.Total)
	}
	if retResp.Order.PaymentStatus != "Partially Refunded" {
		t.Fatalf("expected Partially Refunded, got %s", retResp.Order.PaymentStatus)
	}

	// 10. Trying to return 2 more units (only 1 remaining!) must fail
	overRetBody, _ := json.Marshal(map[string]any{
		"returnType": "CUSTOMER_RETURN",
		"reason":     "Double return attempt",
		"items": []map[string]any{
			{"itemId": productRef, "variantId": variantRef, "size": size, "quantity": 2, "condition": "RESTOCKABLE"},
		},
	})
	w = env.doReq(http.MethodPost, "/api/v1/erp/orders/"+orderRef+"/returns", env.AdminToken, overRetBody, "application/json")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected over-return rejected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestPOSImmutableExchangeAndSameDayVoid(t *testing.T) {
	env := newTestEnv(t)
	stockRef, productRef, variantRef, size := seedOrderTestFixtures(t, env)

	// 1. Create POS Store Order #1 for Immutable Exchange test (qty=1 size 42 @ 5000)
	// Note: In POS, stock is deducted when added to pos_cart prior to CreatePOSOrder.
	posOrder1 := auth.NewRef("POS-EX-", 5, true)
	t.Cleanup(func() { cleanupTestOrder(env, posOrder1) })
	before42 := getInvQty(t, env, stockRef, productRef, variantRef, "42")

	createPOS, _ := json.Marshal(map[string]any{
		"orderId":       posOrder1,
		"stockId":       stockRef,
		"paymentMethod": "Cash",
		"total":         5000,
		"items": []map[string]any{
			{
				"itemId":      productRef,
				"variantId":   variantRef,
				"name":        "Lifecycle Sneaker",
				"variantName": "Black",
				"size":        size,
				"quantity":    1,
				"price":       5000,
				"buyingPrice": 3000,
			},
		},
	})
	w := env.doReq(http.MethodPost, "/api/v1/pos/orders", env.AdminToken, createPOS, "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("create POS order expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// Exchange size 42 (5000) -> size 43 (4000) => -1000 CASH refund + CRN, original order_items & total untouched!
	exBody, _ := json.Marshal(map[string]any{
		"originalOrderId": posOrder1,
		"stockId":         stockRef,
		"refundMethod":    "CASH",
		"returnedItems": []map[string]any{
			{"itemId": productRef, "variantId": variantRef, "name": "Lifecycle Sneaker", "size": "42", "quantity": 1, "price": 5000, "condition": "RESTOCKABLE"},
		},
		"replacementItems": []map[string]any{
			{"itemId": productRef, "variantId": variantRef, "name": "Lifecycle Sneaker", "size": "43", "quantity": 1, "price": 4000},
		},
		"notes": "Swapped to size 43",
	})
	w = env.doReq(http.MethodPost, "/api/v1/pos/exchange", env.AdminToken, exBody, "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("POS exchange expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var exResp struct {
		Exchange   struct{ ID string } `json:"exchange"`
		CreditNote struct {
			ID           string  `json:"id"`
			Amount       float64 `json:"amount"`
			RefundMethod string  `json:"refundMethod"`
		} `json:"creditNote"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &exResp); err != nil {
		t.Fatalf("unmarshal exchange resp: %v", err)
	}
	if exResp.Exchange.ID == "" || exResp.CreditNote.ID == "" || exResp.CreditNote.Amount != 1000 {
		t.Fatalf("expected EXG + CRN for 1000, got %+v", exResp)
	}
	// Verify original order_items & total were NEVER mutated
	w = env.doReq(http.MethodGet, "/api/v1/erp/orders/"+posOrder1, env.AdminToken, nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("get POS order expected 200, got %d", w.Code)
	}
	var loaded struct {
		Total float64 `json:"total"`
		Items []struct {
			Size     string `json:"size"`
			Quantity int    `json:"quantity"`
		} `json:"items"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &loaded)
	if loaded.Total != 5000 || len(loaded.Items) != 1 || loaded.Items[0].Size != "42" {
		t.Fatalf("original POS order must stay immutable (total=5000, size=42), got %+v", loaded)
	}
	// Verify stock: 42 restored (+1 from before42), 43 deducted (10 - 1 = 9)
	if q42 := getInvQty(t, env, stockRef, productRef, variantRef, "42"); q42 != before42+1 {
		t.Fatalf("expected size 42 stock restored to %d, got %d", before42+1, q42)
	}
	if q43 := getInvQty(t, env, stockRef, productRef, variantRef, "43"); q43 != 9 {
		t.Fatalf("expected size 43 stock deducted to 9, got %d", q43)
	}

	// Attempting to void an order that already has an exchange must fail!
	voidBody, _ := json.Marshal(map[string]any{"reason": "Cashier mistake", "refundMethod": "CASH"})
	w = env.doReq(http.MethodPost, "/api/v1/pos/orders/"+posOrder1+"/void", env.AdminToken, voidBody, "application/json")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected void on exchanged POS order rejected 400, got %d: %s", w.Code, w.Body.String())
	}

	// 2. Create POS Store Order #2 -> Same-Day Manager Void succeeds & restores stock + issues CRN
	posOrder2 := auth.NewRef("POS-VD-", 5, true)
	t.Cleanup(func() { cleanupTestOrder(env, posOrder2) })
	createPOS2, _ := json.Marshal(map[string]any{
		"orderId":       posOrder2,
		"stockId":       stockRef,
		"paymentMethod": "Cash",
		"total":         5000,
		"items": []map[string]any{
			{"itemId": productRef, "variantId": variantRef, "name": "Lifecycle Sneaker", "size": "42", "quantity": 1, "price": 5000, "buyingPrice": 3000},
		},
	})
	w = env.doReq(http.MethodPost, "/api/v1/pos/orders", env.AdminToken, createPOS2, "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("create POS order 2 expected 200, got %d", w.Code)
	}
	beforeVoid42 := getInvQty(t, env, stockRef, productRef, variantRef, "42")
	w = env.doReq(http.MethodPost, "/api/v1/pos/orders/"+posOrder2+"/void", env.AdminToken, voidBody, "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("same-day POS void expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if q42 := getInvQty(t, env, stockRef, productRef, variantRef, "42"); q42 != beforeVoid42+1 {
		t.Fatalf("expected void to restore size 42 stock to %d, got %d", beforeVoid42+1, q42)
	}

	// 3. Prior-day POS Order #3 -> Same-Day Void must be rejected!
	posOrder3 := auth.NewRef("POS-OLD-", 5, true)
	t.Cleanup(func() { cleanupTestOrder(env, posOrder3) })
	createPOS3, _ := json.Marshal(map[string]any{
		"orderId":       posOrder3,
		"stockId":       stockRef,
		"paymentMethod": "Cash",
		"total":         5000,
		"items": []map[string]any{
			{"itemId": productRef, "variantId": variantRef, "name": "Lifecycle Sneaker", "size": "42", "quantity": 1, "price": 5000, "buyingPrice": 3000},
		},
	})
	w = env.doReq(http.MethodPost, "/api/v1/pos/orders", env.AdminToken, createPOS3, "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("create POS order 3 expected 200, got %d", w.Code)
	}
	yesterday := time.Now().UTC().AddDate(0, 0, -2)
	_, _ = env.DB.Exec(`UPDATE orders SET created_at = ? WHERE ref = ?`, yesterday, posOrder3)
	w = env.doReq(http.MethodPost, "/api/v1/pos/orders/"+posOrder3+"/void", env.AdminToken, voidBody, "application/json")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected prior-day POS void rejected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestDeliverOrderMarkPaidAndPrepaidShippingSettlement(t *testing.T) {
	env := newTestEnv(t)
	stockRef, productRef, variantRef, size := seedOrderTestFixtures(t, env)

	shipToDelivered := func(orderRef, paymentMethod string, total, shippingFee float64) {
		t.Helper()
		t.Cleanup(func() { cleanupTestOrder(env, orderRef) })
		createBody, _ := json.Marshal(map[string]any{
			"orderId":       orderRef,
			"from":          "Website",
			"stockId":       stockRef,
			"status":        "Pending",
			"paymentStatus": "Pending",
			"paymentMethod": paymentMethod,
			"shippingFee":   shippingFee,
			"total":         total,
			"customer": map[string]any{
				"name":  "Nimal Silva",
				"email": "nimal@example.com",
				"phone": "0779998887",
			},
			"items": []map[string]any{
				{
					"itemId":      productRef,
					"variantId":   variantRef,
					"name":        "Lifecycle Sneaker",
					"variantName": "Black",
					"size":        size,
					"quantity":    1,
					"price":       total - shippingFee,
					"buyingPrice": 3000,
				},
			},
		})
		if w := env.doReq(http.MethodPost, "/api/v1/erp/orders", env.AdminToken, createBody, "application/json"); w.Code != http.StatusOK {
			t.Fatalf("create %s: %d %s", orderRef, w.Code, w.Body.String())
		}
		if w := env.doReq(http.MethodPost, "/api/v1/erp/orders/"+orderRef+"/confirm", env.AdminToken, []byte(`{}`), "application/json"); w.Code != http.StatusOK {
			t.Fatalf("confirm %s: %d %s", orderRef, w.Code, w.Body.String())
		}
		if w := env.doReq(http.MethodPost, "/api/v1/erp/orders/"+orderRef+"/ship", env.AdminToken, []byte(`{"courier":"Domex","trackingNumber":"DMX-DELIV-1"}`), "application/json"); w.Code != http.StatusOK {
			t.Fatalf("ship %s: %d %s", orderRef, w.Code, w.Body.String())
		}
	}

	// 1. Standard unpaid COD order -> Deliver with markPaid=true & autoCompleteIfPaid=true
	codRef := auth.NewRef("WDP-", 6, true)
	shipToDelivered(codRef, "COD", 10400, 400)

	type deliverPayload struct {
		Order struct {
			Status        string  `json:"status"`
			PaymentStatus string  `json:"paymentStatus"`
			PaidAmount    float64 `json:"paidAmount"`
			BalanceDue    float64 `json:"balanceDue"`
		} `json:"order"`
	}

	w := env.doReq(http.MethodPost, "/api/v1/erp/orders/"+codRef+"/deliver", env.AdminToken, []byte(`{"markPaid":true,"autoCompleteIfPaid":true}`), "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("deliver markPaid expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var codResp deliverPayload
	if err := json.Unmarshal(w.Body.Bytes(), &codResp); err != nil {
		t.Fatalf("unmarshal codResp: %v", err)
	}
	if codResp.Order.Status != "Completed" || codResp.Order.PaymentStatus != "Paid" || codResp.Order.PaidAmount != 10400 || codResp.Order.BalanceDue != 0 {
		t.Fatalf("unexpected COD deliver response: %+v (%s)", codResp.Order, w.Body.String())
	}
	var pCount int
	var pAmount float64
	var pType string
	if err := env.DB.QueryRow(
		`SELECT COUNT(*), COALESCE(SUM(op.amount),0), COALESCE(MAX(op.payment_type),'')
		 FROM order_payments op JOIN orders o ON o.id = op.order_id WHERE o.ref = ?`,
		codRef,
	).Scan(&pCount, &pAmount, &pType); err != nil {
		t.Fatalf("query order_payments: %v", err)
	}
	if pCount != 1 || pAmount != 10400 || pType != "COD_SETTLEMENT" {
		t.Fatalf("expected 1 COD_SETTLEMENT payment of 10400, got count=%d amount=%.2f type=%q", pCount, pAmount, pType)
	}

	// 2. Prepaid delivery fee COD order (delivery_fee_prepaid=1, paid_amount=0) -> settles balance (7990), stays Delivered when autoCompleteIfPaid=false
	prepaidRef := auth.NewRef("WPP-", 6, true)
	shipToDelivered(prepaidRef, "Cash on Delivery", 8440, 450)
	if _, err := env.DB.Exec(`UPDATE orders SET delivery_fee_prepaid = 1 WHERE ref = ?`, prepaidRef); err != nil {
		t.Fatalf("set delivery_fee_prepaid: %v", err)
	}

	w = env.doReq(http.MethodPost, "/api/v1/erp/orders/"+prepaidRef+"/deliver", env.AdminToken, []byte(`{"markPaid":true,"autoCompleteIfPaid":false}`), "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("deliver prepaid markPaid expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var ppResp deliverPayload
	if err := json.Unmarshal(w.Body.Bytes(), &ppResp); err != nil {
		t.Fatalf("unmarshal ppResp: %v", err)
	}
	if ppResp.Order.Status != "Delivered" || ppResp.Order.PaymentStatus != "Paid" || ppResp.Order.PaidAmount != 8440 || ppResp.Order.BalanceDue != 0 {
		t.Fatalf("unexpected prepaid deliver response: %+v (%s)", ppResp.Order, w.Body.String())
	}
	var ppAmount float64
	if err := env.DB.QueryRow(
		`SELECT COALESCE(SUM(op.amount),0) FROM order_payments op JOIN orders o ON o.id = op.order_id WHERE o.ref = ?`,
		prepaidRef,
	).Scan(&ppAmount); err != nil {
		t.Fatalf("query prepaid order_payments: %v", err)
	}
	if ppAmount != 7990 {
		t.Fatalf("expected remaining COD settlement 7990 (excluding prepaid 450 fee), got %.2f", ppAmount)
	}
}
