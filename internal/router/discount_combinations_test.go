package router_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"server/internal/auth"
	"server/internal/config"
	"server/internal/router"
)

func round2Test(v float64) float64 {
	return math.Round(v*100) / 100
}

type webOrderResp struct {
	Data struct {
		OrderID              string  `json:"orderId"`
		Total                float64 `json:"total"`
		Fee                  float64 `json:"fee"`
		ShippingFee          float64 `json:"shippingFee"`
		Discount             float64 `json:"discount"`
		CouponDiscount       float64 `json:"couponDiscount"`
		PromotionDiscount    float64 `json:"promotionDiscount"`
		TransactionFeeCharge float64 `json:"transactionFeeCharge"`
	} `json:"data"`
}

func TestDiscountIndividualAndAllCombinations(t *testing.T) {
	env := newTestEnv(t)

	// 1. Snapshot and temporarily disable any pre-seeded active promotions so
	//    pre-existing DB rows (e.g. Dec/Jan promos in neverbe_testing) don't interfere.
	type promoState struct {
		id       uint64
		isActive bool
	}
	var savedPromos []promoState
	rows, err := env.DB.Query(`SELECT id, is_active FROM promotions WHERE ref NOT LIKE 'TPRM%'`)
	if err != nil {
		t.Fatalf("snapshot promotions: %v", err)
	}
	for rows.Next() {
		var ps promoState
		if err := rows.Scan(&ps.id, &ps.isActive); err == nil {
			savedPromos = append(savedPromos, ps)
		}
	}
	rows.Close()
	if _, err := env.DB.Exec(`UPDATE promotions SET is_active = 0 WHERE ref NOT LIKE 'TPRM%'`); err != nil {
		t.Fatalf("disable pre-seeded promotions: %v", err)
	}
	t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM promotions WHERE ref LIKE 'TPRM%'`)
		for _, ps := range savedPromos {
			_, _ = env.DB.Exec(`UPDATE promotions SET is_active = ? WHERE id = ?`, ps.isActive, ps.id)
		}
	})

	// 2. Ensure payment methods exist on clean CI DB (preserving existing rows).
	for _, pm := range []struct {
		ref, pid, name, avail string
		fee, custFee          float64
	}{
		{"PM-TST-COD", "pm-001", "CASH ON DELIVERY", `["Website","Store"]`, 0, 0},
		{"PM-TST-PH", "pm-003", "PAYHERE", `["Website"]`, 3.3, 3.5},
		{"PM-TST-KOKO", "pm-006", "KOKO", `["Store","Website"]`, 12.0, 13.5},
	} {
		res, err := env.DB.Exec(
			`INSERT INTO payment_methods (ref, payment_id, name, fee, customer_fee, available, status, is_deleted, created_at, updated_at)
			 SELECT ?, ?, ?, ?, ?, ?, 1, 0, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3)
			 FROM DUAL WHERE NOT EXISTS (SELECT 1 FROM payment_methods WHERE LOWER(payment_id) = LOWER(?) AND is_deleted = 0)`,
			pm.ref, pm.pid, pm.name, pm.fee, pm.custFee, pm.avail, pm.pid,
		)
		if err == nil {
			if aff, _ := res.RowsAffected(); aff > 0 {
				ref := pm.ref
				t.Cleanup(func() {
					_, _ = env.DB.Exec(`DELETE FROM payment_methods WHERE ref = ?`, ref)
				})
			}
		}
	}

	// 3. Ensure active shipping rule exists on clean CI DB.
	var activeRules int
	_ = env.DB.QueryRow(`SELECT COUNT(*) FROM shipping_rules WHERE is_active = 1`).Scan(&activeRules)
	if activeRules == 0 {
		sRes, err := env.DB.Exec(
			`INSERT INTO shipping_rules (ref, name, min_weight, max_weight, rate, is_active, is_incremental, base_weight, per_kg_rate, created_at, updated_at)
			 VALUES ('SHP-TST-DISC', 'Standard Test Shipping', 0, 20, 425, 1, 1, 1, 100, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		)
		if err != nil {
			t.Fatalf("seed shipping rule: %v", err)
		}
		ruleID, _ := sRes.LastInsertId()
		t.Cleanup(func() {
			_, _ = env.DB.Exec(`DELETE FROM shipping_rules WHERE id = ?`, ruleID)
		})
	}

	// 3b. Query actual KOKO fee percentages (handles both synced neverbe_testing and clean CI DB).
	var kokoFeePct, kokoCustFeePct float64
	if err := env.DB.QueryRow(
		`SELECT fee, customer_fee FROM payment_methods WHERE LOWER(payment_id) = 'pm-006' AND is_deleted = 0 LIMIT 1`,
	).Scan(&kokoFeePct, &kokoCustFeePct); err != nil {
		t.Fatalf("query pm-006 fees: %v", err)
	}

	var codPhoneSeq atomic.Int64
	codPhoneSeq.Store(100)
	t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM otp_verifications WHERE phone LIKE '9477810%'`)
	})
	seedVerifiedCODOTP := func(t *testing.T, phone string) {
		t.Helper()
		suffix := strings.TrimPrefix(phone, "0")
		norm := "94" + suffix
		_, _ = env.DB.Exec(`DELETE FROM otp_verifications WHERE phone = ?`, norm)
		if _, err := env.DB.Exec(
			`INSERT INTO otp_verifications (ref, phone, otp_hash, purpose, verified, verified_at, expires_at, created_at)
			 VALUES (?, ?, 'testhash', 'COD', 1, UTC_TIMESTAMP(3), DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 10 MINUTE), UTC_TIMESTAMP(3))`,
			auth.NewRef("otp-", 6, true), norm,
		); err != nil {
			t.Fatalf("seed verified OTP: %v", err)
		}
	}
	nextCleanCustomer := func() map[string]any {
		seq := codPhoneSeq.Add(1)
		phone := fmt.Sprintf("077810%04d", seq)
		return map[string]any{
			"name":    fmt.Sprintf("Nimal Perera %d", seq),
			"email":   fmt.Sprintf("nimal.perera.%d@gmail.com", seq),
			"phone":   phone,
			"address": fmt.Sprintf("No %d Galle Road, Colombo 03", seq),
			"city":    "Colombo",
			"zip":     "00300",
		}
	}

	// Helper to seed a product with specific price, discount%, category, brand.
	seedProd := func(price, discPct float64, category, brand string) (string, int64) {
		_, prodRef, _, prodID, _ := env.seedStockAndProduct(50, price*0.5, price)
		if _, err := env.DB.Exec(
			`UPDATE products SET discount = ?, category = ?, brand = ?, weight = 300 WHERE id = ?`,
			discPct, category, brand, prodID,
		); err != nil {
			t.Fatalf("update seeded product %s: %v", prodRef, err)
		}
		t.Cleanup(func() {
			_, _ = env.DB.Exec(`DELETE FROM stock_inventory WHERE product_id = ?`, prodID)
		})
		return prodRef, prodID
	}

	// Helper to clean up created orders.
	cleanupOrder := func(orderRef string) {
		t.Cleanup(func() {
			var oid uint64
			if env.DB.QueryRow(`SELECT id FROM orders WHERE ref = ?`, orderRef).Scan(&oid) == nil {
				_, _ = env.DB.Exec(`DELETE FROM coupon_usage WHERE order_id = ?`, oid)
				_, _ = env.DB.Exec(`DELETE FROM erp_notifications WHERE JSON_UNQUOTE(JSON_EXTRACT(metadata, '$.orderId')) = ?`, orderRef)
				_, _ = env.DB.Exec(`DELETE FROM order_status_history WHERE order_id = ?`, oid)
				_, _ = env.DB.Exec(`DELETE FROM order_payments WHERE order_id = ?`, oid)
				_, _ = env.DB.Exec(`DELETE FROM order_items WHERE order_id = ?`, oid)
				_, _ = env.DB.Exec(`DELETE FROM orders WHERE id = ?`, oid)
			}
		})
	}

	// Helper to insert a test promotion and auto-delete in cleanup (and deactivate right after subtest).
	seedPromo := func(ref, name, pType, condJSON, actJSON string, stackable bool, priority int) func() {
		_, _ = env.DB.Exec(`DELETE FROM promotions WHERE ref = ?`, ref)
		res, err := env.DB.Exec(
			`INSERT INTO promotions (ref, name, type, status, conditions, actions, stackable, priority, is_active, is_deleted, created_at, updated_at)
			 VALUES (?, ?, ?, 'ACTIVE', ?, ?, ?, ?, 1, 0, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
			ref, name, pType, condJSON, actJSON, stackable, priority,
		)
		if err != nil {
			t.Fatalf("seed promo %s: %v", ref, err)
		}
		pid, _ := res.LastInsertId()
		deactivate := func() {
			_, _ = env.DB.Exec(`DELETE FROM promotions WHERE id = ?`, pid)
		}
		t.Cleanup(deactivate)
		return deactivate
	}

	// Helper to insert a test coupon and auto-delete in cleanup.
	seedCoupon := func(ref, code, dType string, dVal float64, maxDisc, minOrder *float64, minQty *int, excludedJSON, endDateSQL string) {
		_, _ = env.DB.Exec(`DELETE FROM coupon_usage WHERE coupon_id IN (SELECT id FROM coupons WHERE ref = ? OR code = ?)`, ref, code)
		_, _ = env.DB.Exec(`DELETE FROM coupons WHERE ref = ? OR code = ?`, ref, code)
		_, err := env.DB.Exec(
			fmt.Sprintf(`INSERT INTO coupons (ref, code, name, discount_type, discount_value, max_discount, min_order_amount, min_quantity, excluded_products, end_date, status, is_active, is_deleted, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, %s, 'ACTIVE', 1, 0, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`, endDateSQL),
			ref, code, "Test "+code, dType, dVal, maxDisc, minOrder, minQty, excludedJSON,
		)
		if err != nil {
			t.Fatalf("seed coupon %s: %v", code, err)
		}
		t.Cleanup(func() {
			_, _ = env.DB.Exec(`DELETE FROM coupon_usage WHERE coupon_id IN (SELECT id FROM coupons WHERE ref = ?)`, ref)
			_, _ = env.DB.Exec(`DELETE FROM coupons WHERE ref = ?`, ref)
		})
	}

	mustJSON := func(v any) []byte {
		b, _ := json.Marshal(v)
		return b
	}

	var orderReqSeq atomic.Int64
	orderReqSeq.Store(1)
	doOrderReq := func(payload map[string]any) *httptest.ResponseRecorder {
		seq := orderReqSeq.Add(1)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/web/orders", bytes.NewReader(mustJSON(payload)))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = fmt.Sprintf("10.0.%d.%d:12345", (seq/250)+1, (seq%250)+1)
		w := httptest.NewRecorder()
		env.Engine.ServeHTTP(w, req)
		return w
	}

	placeOrder := func(t *testing.T, payload map[string]any) webOrderResp {
		t.Helper()
		if payload["paymentMethod"] == "COD" {
			// Assign an isolated clean COD buyer unless test explicitly verifies specific customer fraud state
			cust, _ := payload["customer"].(map[string]any)
			phone, _ := cust["phone"].(string)
			seedVerifiedCODOTP(t, phone)
		}
		w := doOrderReq(payload)
		if w.Code != http.StatusOK {
			t.Fatalf("POST /api/v1/web/orders failed: %d (%s)", w.Code, w.Body.String())
		}
		var out webOrderResp
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode order response: %v (%s)", err, w.Body.String())
		}
		return out
	}

	queryShipping := func(t *testing.T, items []map[string]any) float64 {
		t.Helper()
		w := env.doReq(http.MethodPost, "/api/v1/web/shipping/calculate", "", mustJSON(map[string]any{"items": items}), "application/json")
		if w.Code != http.StatusOK {
			t.Fatalf("POST /api/v1/web/shipping/calculate failed: %d (%s)", w.Code, w.Body.String())
		}
		var resp struct {
			Cost float64 `json:"cost"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		return resp.Cost
	}

	// Seed shared regular products
	prod8k, _ := seedProd(8000, 0, "Sneakers", "Nike")
	prod10kDisc10, _ := seedProd(10000, 10, "Sneakers", "Nike") // 10% -> 1000 off per item
	prod12kDisc10, _ := seedProd(12000, 10, "Sneakers", "Nike") // 10% -> 1200 off per item
	prod4k, _ := seedProd(4000, 0, "Slides", "Adidas")
	prod3k, _ := seedProd(3000, 0, "Slides", "Adidas")
	prod2k, _ := seedProd(2000, 0, "Accessories", "Nike")

	ship1 := queryShipping(t, []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}})
	ship3 := queryShipping(t, []map[string]any{
		{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1},
		{"itemId": prod4k, "variantId": "v1", "size": "42", "quantity": 1},
		{"itemId": prod3k, "variantId": "v1", "size": "42", "quantity": 1},
	})

	// 1. Baseline (no discounts)
	t.Run("1_Baseline_NoDiscounts", func(t *testing.T) {
		oid := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid)
		resp := placeOrder(t, map[string]any{
			"orderId": oid, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		if resp.Data.Discount != 0 || resp.Data.ShippingFee != ship1 || resp.Data.Total != 8000+ship1 {
			t.Fatalf("baseline mismatch: %+v (ship1=%.2f)", resp.Data, ship1)
		}
	})

	// 2. Item discount only
	t.Run("2_ItemDiscountOnly", func(t *testing.T) {
		oid := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid)
		resp := placeOrder(t, map[string]any{
			"orderId": oid, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"items": []map[string]any{{"itemId": prod10kDisc10, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		if resp.Data.Discount != 1000 || resp.Data.Total != 9000+ship1 {
			t.Fatalf("item discount only mismatch: %+v", resp.Data)
		}
	})

	// 3. Promotions only (FIXED_OFF, PERCENTAGE_OFF capped, BOGO, FREE_SHIPPING)
	t.Run("3_PromotionsOnly", func(t *testing.T) {
		rmFix := seedPromo("TPRM_FIX", "Fixed 1500", "FIXED_OFF", `[]`, `[{"type":"FIXED_OFF","value":1500}]`, false, 10)
		oid1 := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid1)
		r1 := placeOrder(t, map[string]any{
			"orderId": oid1, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		rmFix()
		if r1.Data.Discount != 1500 || r1.Data.Total != 6500+ship1 {
			t.Fatalf("FIXED_OFF promo mismatch: %+v", r1.Data)
		}

		rmPct := seedPromo("TPRM_PCT", "50% Max 2000", "PERCENTAGE_OFF", `[]`, `[{"type":"PERCENTAGE_OFF","value":50,"maxDiscount":2000}]`, false, 10)
		oid2 := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid2)
		r2 := placeOrder(t, map[string]any{
			"orderId": oid2, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		rmPct()
		if r2.Data.Discount != 2000 || r2.Data.Total != 6000+ship1 {
			t.Fatalf("PERCENTAGE_OFF capped promo mismatch: %+v", r2.Data)
		}

		rmBogo := seedPromo("TPRM_BOGO", "BOGO", "BOGO", `[]`, `[{"type":"BOGO"}]`, false, 10)
		oid3 := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid3)
		r3 := placeOrder(t, map[string]any{
			"orderId": oid3, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"items": []map[string]any{
				{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1},
				{"itemId": prod4k, "variantId": "v1", "size": "42", "quantity": 1},
				{"itemId": prod3k, "variantId": "v1", "size": "42", "quantity": 1},
			},
		})
		rmBogo()
		if r3.Data.Discount != 3000 || r3.Data.Total != 12000+ship3 {
			t.Fatalf("BOGO promo mismatch: %+v (ship3=%.2f)", r3.Data, ship3)
		}

		rmFS := seedPromo("TPRM_FS", "Free Ship >= 5000", "FREE_SHIPPING", `[{"type":"MIN_AMOUNT","value":5000}]`, `[{"type":"FREE_SHIPPING"}]`, true, 10)
		oid4 := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid4)
		r4 := placeOrder(t, map[string]any{
			"orderId": oid4, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		rmFS()
		if r4.Data.ShippingFee != 0 || r4.Data.Total != 8000 {
			t.Fatalf("FREE_SHIPPING promo mismatch: %+v", r4.Data)
		}
	})

	// 4. Coupon only + validation rejections
	t.Run("4_CouponOnly_And_Rejections", func(t *testing.T) {
		max1500 := 1500.0
		min5000 := 5000.0
		minQ2 := 2
		seedCoupon("TCPN_PCT", "TPCT10", "PERCENTAGE", 10, &max1500, &min5000, nil, `[]`, "DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 7 DAY)")
		seedCoupon("TCPN_FIX", "TFIX1200", "FIXED", 1200, nil, nil, nil, `[]`, "DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 7 DAY)")
		seedCoupon("TCPN_FS", "TFREESHIP", "FREE_SHIPPING", 0, nil, nil, nil, `[]`, "DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 7 DAY)")
		seedCoupon("TCPN_EXP", "TEXPIRED", "FIXED", 500, nil, nil, nil, `[]`, "DATE_SUB(UTC_TIMESTAMP(3), INTERVAL 1 DAY)")
		seedCoupon("TCPN_Q2", "TMINQ2", "FIXED", 500, nil, nil, &minQ2, `[]`, "DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 7 DAY)")
		seedCoupon("TCPN_EXCL", "TEXCLUDE", "FIXED", 500, nil, nil, nil, fmt.Sprintf(`[%q]`, prod8k), "DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 7 DAY)")

		// Valid PERCENTAGE coupon on 8000 -> 800
		valW := env.doReq(http.MethodPost, "/api/v1/web/coupons/validate", "", mustJSON(map[string]any{
			"code": "TPCT10", "cartTotal": 8000,
			"cartItems": []map[string]any{{"itemId": prod8k, "productId": prod8k, "quantity": 1, "price": 8000}},
		}), "application/json")
		if valW.Code != http.StatusOK {
			t.Fatalf("validate TPCT10 failed: %d (%s)", valW.Code, valW.Body.String())
		}
		var vResp struct {
			Valid    bool    `json:"valid"`
			Discount float64 `json:"discount"`
		}
		_ = json.Unmarshal(valW.Body.Bytes(), &vResp)
		if !vResp.Valid || vResp.Discount != 800 {
			t.Fatalf("expected valid TPCT10 discount=800, got %+v", vResp)
		}

		// Rejections: expired, min amount, min qty, excluded product
		for _, tc := range []struct {
			code  string
			total float64
		}{
			{"TEXPIRED", 8000},
			{"TPCT10", 2000},
			{"TMINQ2", 8000},
			{"TEXCLUDE", 8000},
		} {
			rw := env.doReq(http.MethodPost, "/api/v1/web/coupons/validate", "", mustJSON(map[string]any{
				"code": tc.code, "cartTotal": tc.total,
				"cartItems": []map[string]any{{"itemId": prod8k, "productId": prod8k, "quantity": 1, "price": tc.total}},
			}), "application/json")
			var r struct {
				Valid bool `json:"valid"`
			}
			_ = json.Unmarshal(rw.Body.Bytes(), &r)
			if r.Valid {
				t.Fatalf("expected coupon %s (total %.0f) to be invalid", tc.code, tc.total)
			}
		}

		// Order with FREE_SHIPPING coupon
		oid := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid)
		rFS := placeOrder(t, map[string]any{
			"orderId": oid, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"couponCode": "TFREESHIP",
			"items":      []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		if rFS.Data.ShippingFee != 0 || rFS.Data.Total != 8000 {
			t.Fatalf("FREE_SHIPPING coupon order mismatch: %+v", rFS.Data)
		}
	})

	// Seed a Combo product (8000 + 4000 = 12000 original -> 9000 comboPrice, 3000 savings)
	_, prod8kID := seedProd(8000, 0, "Sneakers", "Nike")
	_, prod4kID := seedProd(4000, 0, "Slides", "Adidas")
	var p8Ref, p4Ref string
	_ = env.DB.QueryRow(`SELECT ref FROM products WHERE id = ?`, prod8kID).Scan(&p8Ref)
	_ = env.DB.QueryRow(`SELECT ref FROM products WHERE id = ?`, prod4kID).Scan(&p4Ref)
	comboRef := "TCMB" + auth.NewRef("", 6, true)
	cRes, err := env.DB.Exec(
		`INSERT INTO combo_products (ref, name, original_price, combo_price, savings, type, status, is_deleted, created_at, updated_at)
		 VALUES (?, 'Test Duo', 12000, 9000, 3000, 'BUNDLE', 'ACTIVE', 0, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		comboRef,
	)
	if err != nil {
		t.Fatalf("seed combo: %v", err)
	}
	comboID, _ := cRes.LastInsertId()
	if _, err := env.DB.Exec(
		`INSERT INTO combo_items (combo_id, product_id, variant_mode, variant_refs, quantity, required) VALUES (?, ?, 'ALL', '[]', 1, 1), (?, ?, 'ALL', '[]', 1, 1)`,
		comboID, prod8kID, comboID, prod4kID,
	); err != nil {
		t.Fatalf("seed combo_items: %v", err)
	}
	t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM combo_products WHERE id = ?`, comboID)
	})
	comboShip := queryShipping(t, []map[string]any{
		{"itemId": p8Ref, "variantId": "v1", "size": "42", "quantity": 1, "isComboItem": true, "comboId": comboRef},
		{"itemId": p4Ref, "variantId": "v1", "size": "42", "quantity": 1, "isComboItem": true, "comboId": comboRef},
	})

	// 5. Combo only
	t.Run("5_ComboOnly", func(t *testing.T) {
		oid := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid)
		resp := placeOrder(t, map[string]any{
			"orderId": oid, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"items": []map[string]any{
				{"itemId": p8Ref, "variantId": "v1", "size": "42", "quantity": 1, "isComboItem": true, "comboId": comboRef},
				{"itemId": p4Ref, "variantId": "v1", "size": "42", "quantity": 1, "isComboItem": true, "comboId": comboRef},
			},
		})
		if resp.Data.Total != 9000+comboShip {
			t.Fatalf("combo only mismatch: total=%.2f expected=%.2f (ship=%.2f)", resp.Data.Total, 9000+comboShip, comboShip)
		}
	})

	// 6. Item discount + Promotion (anti-double-dipping)
	t.Run("6_ItemDiscountPlusPromotion", func(t *testing.T) {
		rm := seedPromo("TPRM_DIP", "Fixed 2500", "FIXED_OFF", `[]`, `[{"type":"FIXED_OFF","value":2500}]`, false, 10)
		oid := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid)
		resp := placeOrder(t, map[string]any{
			"orderId": oid, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"items": []map[string]any{{"itemId": prod10kDisc10, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		rm()
		// 1000 item discount + 1500 incremental promo = 2500 total discount
		if resp.Data.PromotionDiscount != 1500 || resp.Data.CouponDiscount != 0 || resp.Data.Discount != 2500 || resp.Data.Total != 7500+ship1 {
			t.Fatalf("item+promo mismatch: %+v", resp.Data)
		}
	})

	// 7. Item discount + Coupon
	t.Run("7_ItemDiscountPlusCoupon", func(t *testing.T) {
		oid := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid)
		resp := placeOrder(t, map[string]any{
			"orderId": oid, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"couponCode": "TPCT10",
			"items":      []map[string]any{{"itemId": prod10kDisc10, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		// 1000 item discount -> net 9000 -> TPCT10 (10%) = 900 -> total discount 1900
		if resp.Data.CouponDiscount != 900 || resp.Data.PromotionDiscount != 0 || resp.Data.Discount != 1900 || resp.Data.Total != 8100+ship1 {
			t.Fatalf("item+coupon mismatch: %+v", resp.Data)
		}
	})

	// 8. Promotion + Coupon
	t.Run("8_PromotionPlusCoupon", func(t *testing.T) {
		rm := seedPromo("TPRM_PC", "Fixed 2000", "FIXED_OFF", `[]`, `[{"type":"FIXED_OFF","value":2000}]`, false, 10)
		oid := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid)
		resp := placeOrder(t, map[string]any{
			"orderId": oid, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"couponCode": "TFIX1200",
			"items":      []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		rm()
		if resp.Data.PromotionDiscount != 2000 || resp.Data.CouponDiscount != 1200 || resp.Data.Discount != 3200 || resp.Data.Total != 4800+ship1 {
			t.Fatalf("promo+coupon mismatch: %+v", resp.Data)
		}
	})

	// 9. Item discount + Promotion + Coupon (ALL 3 TOGETHER) + KOKO fees
	t.Run("9_AllThreeDiscountsPlusKokoFees", func(t *testing.T) {
		rmFS := seedPromo("TPRM_ALL_FS", "Free Ship", "FREE_SHIPPING", `[{"type":"MIN_AMOUNT","value":5000}]`, `[{"type":"FREE_SHIPPING"}]`, true, 100)
		rmFix := seedPromo("TPRM_ALL_FIX", "Fixed 2500", "FIXED_OFF", `[]`, `[{"type":"FIXED_OFF","value":2500}]`, false, 50)
		oid := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid)
		resp := placeOrder(t, map[string]any{
			"orderId": oid, "paymentMethod": "KOKO", "paymentMethodId": "pm-006", "customer": nextCleanCustomer(),
			"couponCode": "TFIX1200",
			"items":      []map[string]any{{"itemId": prod12kDisc10, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		rmFS()
		rmFix()

		// 12000 price: itemDisc=1200 (net=10800), promo=2500-1200=1300, coupon=1200 => totalDisc=3700, netItems=8300, ship=0
		expFee := round2Test(8300 * (kokoCustFeePct / 100.0))
		expTotal := round2Test(8300 + expFee)
		expTxFee := round2Test(expTotal * (kokoFeePct / 100.0))
		if resp.Data.PromotionDiscount != 1300 || resp.Data.CouponDiscount != 1200 || resp.Data.Discount != 3700 ||
			resp.Data.ShippingFee != 0 || resp.Data.Fee != expFee || resp.Data.Total != expTotal || resp.Data.TransactionFeeCharge != expTxFee {
			t.Fatalf("all-3+koko mismatch: got %+v (expFee=%.2f expTotal=%.2f expTxFee=%.2f)", resp.Data, expFee, expTotal, expTxFee)
		}
	})

	// 10. Over-discount clamping
	t.Run("10_OverDiscountClamping", func(t *testing.T) {
		rm := seedPromo("TPRM_OVER", "Fixed 1500", "FIXED_OFF", `[]`, `[{"type":"FIXED_OFF","value":1500}]`, false, 10)
		oid := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid)
		resp := placeOrder(t, map[string]any{
			"orderId": oid, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"couponCode": "TFIX1200",
			"items":      []map[string]any{{"itemId": prod2k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		rm()
		// Cart total=2000; coupon=1200; promo clamped to remaining 800 => discount=2000, netItems=0, total=ship1
		if resp.Data.CouponDiscount != 1200 || resp.Data.PromotionDiscount != 800 || resp.Data.Discount != 2000 || resp.Data.Total != ship1 {
			t.Fatalf("over-discount clamping mismatch: %+v (ship1=%.2f)", resp.Data, ship1)
		}
	})

	// 11. Dec/Jan stacking regression (FREE_SHIPPING priority=100 stackable + 2500 priority=50 non-stackable + 1000 priority=10 stackable)
	t.Run("11_DecJanStackingRegression", func(t *testing.T) {
		rmFS := seedPromo("TPRM_REG_FS", "FS High", "FREE_SHIPPING", `[{"type":"MIN_AMOUNT","value":5000}]`, `[{"type":"FREE_SHIPPING"}]`, true, 100)
		rm2500 := seedPromo("TPRM_REG_2500", "2500 NonStack", "FIXED_OFF", `[]`, `[{"type":"FIXED_OFF","value":2500}]`, false, 50)
		rm1000 := seedPromo("TPRM_REG_1000", "1000 Stack", "FIXED_OFF", `[]`, `[{"type":"FIXED_OFF","value":1000}]`, true, 10)
		oid := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid)
		resp := placeOrder(t, map[string]any{
			"orderId": oid, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		rmFS()
		rm2500()
		rm1000()
		if resp.Data.ShippingFee != 0 || resp.Data.PromotionDiscount != 2500 || resp.Data.Discount != 2500 || resp.Data.Total != 5500 {
			t.Fatalf("Dec/Jan stacking regression mismatch: %+v", resp.Data)
		}
	})

	// 12. Combo + Coupon 400 & Mixed Combo + Regular promo suppression
	t.Run("12_ComboCouponRejectionAndPromoSuppression", func(t *testing.T) {
		badCust := nextCleanCustomer()
		seedVerifiedCODOTP(t, badCust["phone"].(string))
		badW := doOrderReq(map[string]any{
			"orderId": "TST" + auth.NewRef("", 9, true), "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": badCust,
			"couponCode": "TFIX1200",
			"items": []map[string]any{
				{"itemId": p8Ref, "variantId": "v1", "size": "42", "quantity": 1, "isComboItem": true, "comboId": comboRef},
				{"itemId": p4Ref, "variantId": "v1", "size": "42", "quantity": 1, "isComboItem": true, "comboId": comboRef},
			},
		})
		if badW.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for combo + coupon, got %d (%s)", badW.Code, badW.Body.String())
		}

		// Mixed cart: combo (9000) + regular 8000 -> active promotion must be suppressed
		rm := seedPromo("TPRM_MIX_SUPP", "Fixed 1500", "FIXED_OFF", `[]`, `[{"type":"FIXED_OFF","value":1500}]`, false, 10)
		oid := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid)
		mixedShip := queryShipping(t, []map[string]any{
			{"itemId": p8Ref, "variantId": "v1", "size": "42", "quantity": 1, "isComboItem": true, "comboId": comboRef},
			{"itemId": p4Ref, "variantId": "v1", "size": "42", "quantity": 1, "isComboItem": true, "comboId": comboRef},
			{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1},
		})
		resp := placeOrder(t, map[string]any{
			"orderId": oid, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"items": []map[string]any{
				{"itemId": p8Ref, "variantId": "v1", "size": "42", "quantity": 1, "isComboItem": true, "comboId": comboRef},
				{"itemId": p4Ref, "variantId": "v1", "size": "42", "quantity": 1, "isComboItem": true, "comboId": comboRef},
				{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1},
			},
		})
		rm()
		// No promo applied -> total = 9000 (combo) + 8000 (regular) + mixedShip = 17000 + mixedShip
		if resp.Data.Total != 17000+mixedShip {
			t.Fatalf("expected mixed combo+regular promo suppression total=%.2f, got %.2f (discount=%.2f)", 17000+mixedShip, resp.Data.Total, resp.Data.Discount)
		}
	})

	// 13. Combined bundle + individual item of SAME SKU + another discounted individual item (2x quantity + combined order)
	t.Run("13_CombinedComboAndSameSKUIndividualItems", func(t *testing.T) {
		var beforeQty int
		if err := env.DB.QueryRow(`SELECT quantity FROM stock_inventory WHERE product_id = ? AND variant_ref = 'v1' AND size = '42' LIMIT 1`, prod8kID).Scan(&beforeQty); err != nil {
			t.Fatalf("query before stock: %v", err)
		}

		oid := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid)
		items := []map[string]any{
			{"itemId": p8Ref, "variantId": "v1", "size": "42", "quantity": 1, "isComboItem": true, "comboId": comboRef},
			{"itemId": p4Ref, "variantId": "v1", "size": "42", "quantity": 1, "isComboItem": true, "comboId": comboRef},
			// Exact same SKU/variant/size (p8Ref v1 42) purchased as a standalone regular item alongside the combo
			{"itemId": p8Ref, "variantId": "v1", "size": "42", "quantity": 1},
			// Plus a discounted standalone regular item (10000 - 10% = 9000)
			{"itemId": prod10kDisc10, "variantId": "v1", "size": "42", "quantity": 1},
		}
		combShip := queryShipping(t, items)
		resp := placeOrder(t, map[string]any{
			"orderId": oid, "paymentMethod": "COD", "paymentMethodId": "pm-001", "customer": nextCleanCustomer(),
			"items": items,
		})

		// Expected: 9000 (combo) + 8000 (standalone p8Ref) + 9000 (discounted prod10kDisc10) + combShip = 26000 + combShip
		// Discount: 3000 (combo savings) + 1000 (item discount) = 4000
		if resp.Data.Discount != 4000 || resp.Data.Total != 26000+combShip {
			t.Fatalf("combined combo+same-SKU+individual mismatch: got %+v (expected discount=4000 total=%.2f)", resp.Data, 26000+combShip)
		}

		var afterQty int
		if err := env.DB.QueryRow(`SELECT quantity FROM stock_inventory WHERE product_id = ? AND variant_ref = 'v1' AND size = '42' LIMIT 1`, prod8kID).Scan(&afterQty); err != nil {
			t.Fatalf("query after stock: %v", err)
		}
		if beforeQty-afterQty != 2 {
			t.Fatalf("expected p8Ref stock deduction of 2 (1 combo + 1 standalone), got %d -> %d", beforeQty, afterQty)
		}
	})

	// 14. PerUserLimit blocks incognito / guest userId rotation using same email or phone
	t.Run("14_PerUserLimitBlocksGuestRotation", func(t *testing.T) {
		_, _ = env.DB.Exec(`DELETE FROM coupon_usage WHERE coupon_id IN (SELECT id FROM coupons WHERE ref = 'TCPN_PER1' OR code = 'TONCEPERUSER')`)
		_, _ = env.DB.Exec(`DELETE FROM coupons WHERE ref = 'TCPN_PER1' OR code = 'TONCEPERUSER'`)
		if _, err := env.DB.Exec(
			`INSERT INTO coupons (ref, code, name, discount_type, discount_value, per_user_limit, status, is_active, is_deleted, created_at, updated_at)
			 VALUES ('TCPN_PER1', 'TONCEPERUSER', 'Once Per Customer', 'FIXED', 500, 1, 'ACTIVE', 1, 0, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		); err != nil {
			t.Fatalf("seed TCPN_PER1: %v", err)
		}
		t.Cleanup(func() {
			_, _ = env.DB.Exec(`DELETE FROM coupon_usage WHERE coupon_id IN (SELECT id FROM coupons WHERE ref = 'TCPN_PER1')`)
			_, _ = env.DB.Exec(`DELETE FROM coupons WHERE ref = 'TCPN_PER1'`)
		})

		oid1 := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(oid1)
		_ = placeOrder(t, map[string]any{
			"orderId":         oid1,
			"userId":          "guest-alpha-001",
			"paymentMethod":   "PAYHERE",
			"paymentMethodId": "pm-003",
			"couponCode":      "TONCEPERUSER",
			"customer": map[string]any{
				"name": "Abuse Tester", "email": "reuse@example.com", "phone": "0771112223", "address": "1 Main St", "city": "Colombo",
			},
			"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})

		// Attempt 2: rotate userId + change email, keep phone -> must fail 400
		badPhoneW := doOrderReq(map[string]any{
			"orderId":         "TST" + auth.NewRef("", 9, true),
			"userId":          "guest-beta-002",
			"paymentMethod":   "PAYHERE",
			"paymentMethodId": "pm-003",
			"couponCode":      "TONCEPERUSER",
			"customer": map[string]any{
				"name": "Abuse Tester", "email": "different@example.com", "phone": "+94771112223", "address": "1 Main St", "city": "Colombo",
			},
			"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		if badPhoneW.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 when reusing per_user_limit coupon via new guest userId + same phone, got %d (%s)", badPhoneW.Code, badPhoneW.Body.String())
		}

		// Attempt 3: rotate userId + change phone, keep email -> must fail 400
		badEmailW := doOrderReq(map[string]any{
			"orderId":         "TST" + auth.NewRef("", 9, true),
			"userId":          "guest-gamma-003",
			"paymentMethod":   "PAYHERE",
			"paymentMethodId": "pm-003",
			"couponCode":      "TONCEPERUSER",
			"customer": map[string]any{
				"name": "Abuse Tester", "email": "REUSE@example.com", "phone": "0779990001", "address": "1 Main St", "city": "Colombo",
			},
			"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		if badEmailW.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 when reusing per_user_limit coupon via new guest userId + same email, got %d (%s)", badEmailW.Code, badEmailW.Body.String())
		}
	})

	// 15. Atomic usage_limit blocks concurrent race abuse on coupons & flash promotions
	t.Run("15_AtomicUsageLimitBlocksConcurrentRace", func(t *testing.T) {
		// 15a. Flash coupon with usage_limit = 1
		_, _ = env.DB.Exec(`DELETE FROM coupon_usage WHERE coupon_id IN (SELECT id FROM coupons WHERE ref = 'TCPN_RACE1' OR code = 'TRACE1')`)
		_, _ = env.DB.Exec(`DELETE FROM coupons WHERE ref = 'TCPN_RACE1' OR code = 'TRACE1'`)
		if _, err := env.DB.Exec(
			`INSERT INTO coupons (ref, code, name, discount_type, discount_value, usage_limit, usage_count, status, is_active, is_deleted, created_at, updated_at)
			 VALUES ('TCPN_RACE1', 'TRACE1', 'Single Use Flash', 'FIXED', 500, 1, 0, 'ACTIVE', 1, 0, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		); err != nil {
			t.Fatalf("seed TCPN_RACE1: %v", err)
		}
		t.Cleanup(func() {
			_, _ = env.DB.Exec(`DELETE FROM coupon_usage WHERE coupon_id IN (SELECT id FROM coupons WHERE ref = 'TCPN_RACE1')`)
			_, _ = env.DB.Exec(`DELETE FROM coupons WHERE ref = 'TCPN_RACE1'`)
		})

		const workers = 5
		raceOrderIDs := make([]string, workers)
		for i := 0; i < workers; i++ {
			oid := "TST" + auth.NewRef("", 9, true)
			raceOrderIDs[i] = oid
			cleanupOrder(oid)
		}

		var wg sync.WaitGroup
		codes := make([]int, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				w := doOrderReq(map[string]any{
					"orderId":         raceOrderIDs[idx],
					"paymentMethod":   "PAYHERE",
					"paymentMethodId": "pm-003",
					"couponCode":      "TRACE1",
					"customer": map[string]any{
						"name":    fmt.Sprintf("Racer %d", idx),
						"email":   fmt.Sprintf("racer%d@example.com", idx),
						"phone":   fmt.Sprintf("077444000%d", idx),
						"address": "1 Race Rd",
						"city":    "Colombo",
					},
					"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
				})
				codes[idx] = w.Code
			}(i)
		}
		wg.Wait()

		okCount, rejCount := 0, 0
		for _, c := range codes {
			if c == http.StatusOK {
				okCount++
			} else if c == http.StatusBadRequest {
				rejCount++
			}
		}
		var finalUsage int
		_ = env.DB.QueryRow(`SELECT usage_count FROM coupons WHERE ref = 'TCPN_RACE1'`).Scan(&finalUsage)
		if okCount != 1 || okCount+rejCount != workers || finalUsage != 1 {
			t.Fatalf("concurrent coupon usage_limit race failed: ok=%d rej=%d usage_count=%d codes=%v", okCount, rejCount, finalUsage, codes)
		}

		// 15b. Flash promotion with usage_limit = 1
		_, _ = env.DB.Exec(`DELETE FROM promotions WHERE ref = 'TPRM_RACE1'`)
		if _, err := env.DB.Exec(
			`INSERT INTO promotions (ref, name, type, status, conditions, actions, usage_limit, usage_count, stackable, priority, is_active, is_deleted, created_at, updated_at)
			 VALUES ('TPRM_RACE1', 'Flash Promo Limit 1', 'FIXED_OFF', 'ACTIVE', '[]', '[{"type":"FIXED_OFF","value":1000}]', 1, 0, 0, 50, 1, 0, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		); err != nil {
			t.Fatalf("seed TPRM_RACE1: %v", err)
		}
		t.Cleanup(func() {
			_, _ = env.DB.Exec(`DELETE FROM promotions WHERE ref = 'TPRM_RACE1'`)
		})

		promoRaceIDs := make([]string, workers)
		for i := 0; i < workers; i++ {
			oid := "TST" + auth.NewRef("", 9, true)
			promoRaceIDs[i] = oid
			cleanupOrder(oid)
		}
		pCodes := make([]int, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				w := doOrderReq(map[string]any{
					"orderId":         promoRaceIDs[idx],
					"paymentMethod":   "PAYHERE",
					"paymentMethodId": "pm-003",
					"customer": map[string]any{
						"name":    fmt.Sprintf("PRacer %d", idx),
						"email":   fmt.Sprintf("pracer%d@example.com", idx),
						"phone":   fmt.Sprintf("077555000%d", idx),
						"address": "1 Promo Rd",
						"city":    "Colombo",
					},
					"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
				})
				pCodes[idx] = w.Code
			}(i)
		}
		wg.Wait()
		var promoUsage, awardedOrders int
		_ = env.DB.QueryRow(`SELECT usage_count FROM promotions WHERE ref = 'TPRM_RACE1'`).Scan(&promoUsage)
		_ = env.DB.QueryRow(
			`SELECT COUNT(*) FROM orders WHERE ref IN (?, ?, ?, ?, ?) AND COALESCE(CAST(applied_promotion_refs AS CHAR), '') LIKE '%TPRM_RACE1%'`,
			promoRaceIDs[0], promoRaceIDs[1], promoRaceIDs[2], promoRaceIDs[3], promoRaceIDs[4],
		).Scan(&awardedOrders)
		_, _ = env.DB.Exec(`DELETE FROM promotions WHERE ref = 'TPRM_RACE1'`)

		for _, c := range pCodes {
			if c != http.StatusOK && c != http.StatusConflict {
				t.Fatalf("unexpected non-200/409 status during concurrent promo race: codes=%v", pCodes)
			}
		}
		if promoUsage != 1 || awardedOrders != 1 {
			t.Fatalf("concurrent promo usage_limit race failed: usage_count=%d awardedOrders=%d codes=%v", promoUsage, awardedOrders, pCodes)
		}
	})

	// 16. FirstOrderOnly blocks returning customer even when rotating guest userId
	t.Run("16_FirstOrderOnlyBlocksReturningCustomer", func(t *testing.T) {
		_, _ = env.DB.Exec(`DELETE FROM coupon_usage WHERE coupon_id IN (SELECT id FROM coupons WHERE ref = 'TCPN_FIRST' OR code = 'TNEWBIE10')`)
		_, _ = env.DB.Exec(`DELETE FROM coupons WHERE ref = 'TCPN_FIRST' OR code = 'TNEWBIE10'`)
		if _, err := env.DB.Exec(
			`INSERT INTO coupons (ref, code, name, discount_type, discount_value, first_order_only, status, is_active, is_deleted, created_at, updated_at)
			 VALUES ('TCPN_FIRST', 'TNEWBIE10', 'First Order Only', 'PERCENTAGE', 10, 1, 'ACTIVE', 1, 0, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		); err != nil {
			t.Fatalf("seed TCPN_FIRST: %v", err)
		}
		t.Cleanup(func() {
			_, _ = env.DB.Exec(`DELETE FROM coupon_usage WHERE coupon_id IN (SELECT id FROM coupons WHERE ref = 'TCPN_FIRST')`)
			_, _ = env.DB.Exec(`DELETE FROM coupons WHERE ref = 'TCPN_FIRST'`)
		})

		firstOID := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(firstOID)
		_ = placeOrder(t, map[string]any{
			"orderId": firstOID, "userId": "guest-old-001",
			"paymentMethod": "PAYHERE", "paymentMethodId": "pm-003",
			"customer": map[string]any{
				"name": "Prior Buyer", "email": "priorbuyer@gmail.com", "phone": "0778889990", "shippingPhone": "0714445556", "address": "5 Old Rd", "city": "Galle",
			},
			"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})

		// Verify blind-index columns populated deterministically in MySQL
		var dbEmailHash, dbPhoneHash, dbShipHash string
		if err := env.DB.QueryRow(
			`SELECT COALESCE(customer_email_hash,''), COALESCE(customer_phone_hash,''), COALESCE(shipping_phone_hash,'') FROM orders WHERE ref = ?`,
			firstOID,
		).Scan(&dbEmailHash, &dbPhoneHash, &dbShipHash); err != nil {
			t.Fatalf("query order blind hashes: %v", err)
		}
		if dbEmailHash != auth.OrderEmailBlindIndex("priorbuyer@gmail.com", env.EncKey) ||
			dbPhoneHash != auth.OrderPhoneBlindIndex("0778889990", env.EncKey) ||
			dbShipHash != auth.OrderPhoneBlindIndex("0714445556", env.EncKey) {
			t.Fatalf("blind-index mismatch: email=%q phone=%q ship=%q", dbEmailHash, dbPhoneHash, dbShipHash)
		}

		retryW := doOrderReq(map[string]any{
			"orderId": "TST" + auth.NewRef("", 9, true), "userId": "guest-brand-new-999",
			"paymentMethod": "PAYHERE", "paymentMethodId": "pm-003",
			"couponCode": "TNEWBIE10",
			"customer": map[string]any{
				"name": "Prior Buyer", "email": "alt@example.com", "phone": "+94 77 888 9990", "address": "5 Old Rd", "city": "Galle",
			},
			"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		if retryW.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for first_order_only coupon with returning phone + new guest userId, got %d (%s)", retryW.Code, retryW.Body.String())
		}

		// Also verify Gmail alias / dot variation is blocked via email blind index even with a brand-new phone
		emailAliasW := doOrderReq(map[string]any{
			"orderId": "TST" + auth.NewRef("", 9, true), "userId": "guest-brand-new-888",
			"paymentMethod": "PAYHERE", "paymentMethodId": "pm-003",
			"couponCode": "TNEWBIE10",
			"customer": map[string]any{
				"name": "Prior Buyer", "email": "Prior.Buyer+promo@googlemail.com", "phone": "0761112223", "address": "5 Old Rd", "city": "Galle",
			},
			"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		if emailAliasW.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for first_order_only coupon via Gmail blind-index alias, got %d (%s)", emailAliasW.Code, emailAliasW.Body.String())
		}
	})

	// 17. Variant/Size tampering & Rs. 0 IPG order guard
	t.Run("17_VariantSizeTamperingAndZeroIPGGuard", func(t *testing.T) {
		// Missing variantId when product has active variants -> 400
		noVarW := doOrderReq(map[string]any{
			"orderId": "TST" + auth.NewRef("", 9, true), "paymentMethod": "PAYHERE", "paymentMethodId": "pm-003", "customer": nextCleanCustomer(),
			"items": []map[string]any{{"itemId": prod8k, "variantId": "", "size": "42", "quantity": 1}},
		})
		if noVarW.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for blank variantId on product with variants, got %d (%s)", noVarW.Code, noVarW.Body.String())
		}

		// Invalid size not offered on variant -> 400
		badSizeW := doOrderReq(map[string]any{
			"orderId": "TST" + auth.NewRef("", 9, true), "paymentMethod": "PAYHERE", "paymentMethodId": "pm-003", "customer": nextCleanCustomer(),
			"items": []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "99", "quantity": 1}},
		})
		if badSizeW.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid size '99', got %d (%s)", badSizeW.Code, badSizeW.Body.String())
		}

		// Rs. 0 total order via PayHere must reject cleanly BEFORE burning coupon usage_count
		_, _ = env.DB.Exec(`DELETE FROM coupon_usage WHERE coupon_id IN (SELECT id FROM coupons WHERE ref = 'TCPN_FREEALL' OR code = 'TFREE2K')`)
		_, _ = env.DB.Exec(`DELETE FROM coupons WHERE ref = 'TCPN_FREEALL' OR code = 'TFREE2K'`)
		if _, err := env.DB.Exec(
			`INSERT INTO coupons (ref, code, name, discount_type, discount_value, usage_limit, usage_count, status, is_active, is_deleted, created_at, updated_at)
			 VALUES ('TCPN_FREEALL', 'TFREE2K', '2000 Off', 'FIXED', 2000, 1, 0, 'ACTIVE', 1, 0, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		); err != nil {
			t.Fatalf("seed TCPN_FREEALL: %v", err)
		}
		t.Cleanup(func() {
			_, _ = env.DB.Exec(`DELETE FROM coupon_usage WHERE coupon_id IN (SELECT id FROM coupons WHERE ref = 'TCPN_FREEALL')`)
			_, _ = env.DB.Exec(`DELETE FROM coupons WHERE ref = 'TCPN_FREEALL'`)
		})
		rmFS := seedPromo("TPRM_FREEALL_FS", "FS Always", "FREE_SHIPPING", `[]`, `[{"type":"FREE_SHIPPING"}]`, true, 100)
		zeroPayW := doOrderReq(map[string]any{
			"orderId": "TST" + auth.NewRef("", 9, true), "paymentMethod": "PAYHERE", "paymentMethodId": "pm-003", "customer": nextCleanCustomer(),
			"couponCode": "TFREE2K",
			"items":      []map[string]any{{"itemId": prod2k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		rmFS()
		var cpnUsage int
		_ = env.DB.QueryRow(`SELECT usage_count FROM coupons WHERE ref = 'TCPN_FREEALL'`).Scan(&cpnUsage)
		if zeroPayW.Code != http.StatusBadRequest || cpnUsage != 0 {
			t.Fatalf("expected 400 and unburned usage_count=0 for Rs. 0 IPG order, got %d usage=%d (%s)", zeroPayW.Code, cpnUsage, zeroPayW.Body.String())
		}
	})

	// 18. Spammer blacklist overrides trustBonus, historic RTO without LIMIT 500, and High-Risk COD prepaid / free-shipping guard
	t.Run("18_SpammerBlacklistTrustBonusOverrideAndPrepaidCODGuard", func(t *testing.T) {
		spamPhone := "0776611223"
		spamEmail := "trusted.gone.rogue@example.com"
		spamName := "Saman Jayasinghe"
		spamAddr := "No 88 Kandy Road, Kadawatha"

		for i := 1; i <= 2; i++ {
			ordRef := "TDEL" + auth.NewRef("", 6, true)
			if _, err := env.DB.Exec(
				`INSERT INTO orders (ref, payment_status, payment_method, total, status, source_from, customer_name, customer_email, customer_phone, customer_address, created_at, updated_at)
				 VALUES (?, 'Paid', 'COD', 6000, 'Delivered', 'Website', ?, ?, ?, ?, DATE_SUB(UTC_TIMESTAMP(3), INTERVAL ? DAY), UTC_TIMESTAMP(3))`,
				ordRef,
				auth.EncryptOrderText(spamName, env.EncKey, ordRef),
				auth.EncryptOrderText(spamEmail, env.EncKey, ordRef),
				auth.EncryptOrderText(spamPhone, env.EncKey, ordRef),
				auth.EncryptOrderText(spamAddr, env.EncKey, ordRef),
				i*10,
			); err != nil {
				t.Fatalf("seed delivered order: %v", err)
			}
			t.Cleanup(func() {
				_, _ = env.DB.Exec(`DELETE FROM orders WHERE ref = ?`, ordRef)
			})
		}

		spRef := "TSPM-" + auth.NewRef("", 5, true)
		if _, err := env.DB.Exec(
			`INSERT INTO spammers (ref, name, phone, email, address, city, reason, severity, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, 'Kadawatha', 'Repeated fake COD parcel refusal', 'HIGH', UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
			spRef, spamName, spamPhone, spamEmail, spamAddr,
		); err != nil {
			t.Fatalf("seed spammer: %v", err)
		}
		t.Cleanup(func() {
			_, _ = env.DB.Exec(`DELETE FROM spammers WHERE ref = ?`, spRef)
		})

		// 18a. Blacklisted spammer with 2 prior Delivered orders must STILL flag isHighRisk=true & isSpammer=true
		frW := env.doReq(http.MethodPost, "/api/v1/web/fraud-check", "", mustJSON(map[string]any{
			"phone":      spamPhone,
			"email":      spamEmail,
			"first_name": "Saman",
			"last_name":  "Jayasinghe",
			"address":    spamAddr,
			"city":       "Kadawatha",
			"zip":        "11850",
		}), "application/json")
		if frW.Code != http.StatusOK {
			t.Fatalf("POST /web/fraud-check failed: %d (%s)", frW.Code, frW.Body.String())
		}
		var frResp struct {
			Data map[string]any `json:"data"`
		}
		_ = json.Unmarshal(frW.Body.Bytes(), &frResp)
		if hr, _ := frResp.Data["isHighRisk"].(bool); !hr {
			t.Fatalf("expected blacklisted spammer with prior delivered orders to stay isHighRisk=true, got %+v", frResp.Data)
		}
		if sp, _ := frResp.Data["isSpammer"].(bool); !sp || frResp.Data["riskLevel"] != "CRITICAL" {
			t.Fatalf("expected isSpammer=true & CRITICAL riskLevel, got %+v", frResp.Data)
		}

		// 18b. High-risk blacklisted customer placing COD with Free Shipping (shippingFee == 0) rejects cleanly 400
		seedVerifiedCODOTP(t, spamPhone)
		rmFS := seedPromo("TPRM_SPAM_FS", "Free Ship High", "FREE_SHIPPING", `[]`, `[{"type":"FREE_SHIPPING"}]`, true, 100)
		fsBlockedW := doOrderReq(map[string]any{
			"orderId": "TST" + auth.NewRef("", 9, true), "paymentMethod": "COD", "paymentMethodId": "pm-001",
			"customer": map[string]any{"name": spamName, "email": spamEmail, "phone": spamPhone, "address": spamAddr, "city": "Kadawatha", "zip": "11850"},
			"items":    []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		rmFS()
		if fsBlockedW.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 rejecting High-Risk COD with free shipping, got %d (%s)", fsBlockedW.Code, fsBlockedW.Body.String())
		}

		// 18c. High-risk blacklisted customer placing COD with paid delivery (shippingFee > 0) creates Pending awaiting prepaid delivery fee
		seedVerifiedCODOTP(t, spamPhone)
		hrOrderID := "TST" + auth.NewRef("", 9, true)
		cleanupOrder(hrOrderID)
		hrCreateW := doOrderReq(map[string]any{
			"orderId": hrOrderID, "paymentMethod": "COD", "paymentMethodId": "pm-001",
			"customer": map[string]any{"name": spamName, "email": spamEmail, "phone": spamPhone, "address": spamAddr, "city": "Kadawatha", "zip": "11850"},
			"items":    []map[string]any{{"itemId": prod8k, "variantId": "v1", "size": "42", "quantity": 1}},
		})
		if hrCreateW.Code != http.StatusOK {
			t.Fatalf("expected High-Risk COD with shippingFee > 0 to create Pending order, got %d (%s)", hrCreateW.Code, hrCreateW.Body.String())
		}
		var hrResp struct {
			Data struct {
				Status             string  `json:"status"`
				RiskStatus         string  `json:"riskStatus"`
				ShippingFee        float64 `json:"shippingFee"`
				DeliveryFeePrepaid bool    `json:"deliveryFeePrepaid"`
			} `json:"data"`
		}
		_ = json.Unmarshal(hrCreateW.Body.Bytes(), &hrResp)
		if hrResp.Data.Status != "Pending" || hrResp.Data.RiskStatus != "HIGH_RISK" || hrResp.Data.ShippingFee <= 0 || hrResp.Data.DeliveryFeePrepaid {
			t.Fatalf("unexpected High-Risk COD state: %+v", hrResp.Data)
		}

		// Verify /prepaid-status reports HIGH_RISK & not prepaid yet
		psW := env.doReq(http.MethodGet, "/api/v1/web/orders/"+hrOrderID+"/prepaid-status", "", nil, "")
		if psW.Code != http.StatusOK {
			t.Fatalf("GET prepaid-status failed: %d (%s)", psW.Code, psW.Body.String())
		}
		var psResp struct {
			Data struct {
				RiskStatus         string `json:"riskStatus"`
				DeliveryFeePrepaid bool   `json:"deliveryFeePrepaid"`
			} `json:"data"`
		}
		_ = json.Unmarshal(psW.Body.Bytes(), &psResp)
		if psResp.Data.RiskStatus != "HIGH_RISK" || psResp.Data.DeliveryFeePrepaid {
			t.Fatalf("unexpected prepaid-status response: %+v", psResp.Data)
		}

		// Verify PayHere -FEE initiation succeeds cleanly with exact shippingFee
		phEngine := router.New(config.Config{
			Env:               "testing",
			AllowedOrigins:    []string{"*"},
			JWTSecret:         env.JWTSecret,
			EncryptionKey:     env.EncKey,
			PayHereMerchantID: "1234567",
			PayHereSecret:     "test-payhere-secret-value",
			PayHereURL:        "https://sandbox.payhere.lk/pay/checkout",
			WebBaseURL:        "https://neverbe.lk",
			APIURL:            "https://api.neverbe.lk",
		}, env.DB, nil)
		phReq := httptest.NewRequest(http.MethodPost, "/api/v1/web/ipg/payhere/initiate-shipping-prepaid", bytes.NewReader(mustJSON(map[string]any{"orderId": hrOrderID + "-FEE"})))
		phReq.Header.Set("Content-Type", "application/json")
		phW := httptest.NewRecorder()
		phEngine.ServeHTTP(phW, phReq)
		if phW.Code != http.StatusOK {
			t.Fatalf("POST /web/ipg/payhere/initiate-shipping-prepaid failed: %d (%s)", phW.Code, phW.Body.String())
		}
		var phInit struct {
			Payload struct {
				OrderID   string `json:"order_id"`
				Amount    string `json:"amount"`
				ReturnURL string `json:"return_url"`
			} `json:"payload"`
		}
		_ = json.Unmarshal(phW.Body.Bytes(), &phInit)
		wantFeeAmt := fmt.Sprintf("%.2f", hrResp.Data.ShippingFee)
		if phInit.Payload.OrderID != hrOrderID+"-FEE" || phInit.Payload.Amount != wantFeeAmt || phInit.Payload.ReturnURL != "https://neverbe.lk/checkout/success/"+hrOrderID {
			t.Fatalf("unexpected -FEE PayHere payload: got order_id=%q amount=%q return_url=%q, want order_id=%q amount=%q", phInit.Payload.OrderID, phInit.Payload.Amount, phInit.Payload.ReturnURL, hrOrderID+"-FEE", wantFeeAmt)
		}
	})
}
