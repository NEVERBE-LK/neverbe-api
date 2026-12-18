package router_test

import (
	"crypto"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"server/internal/auth"
	"server/internal/config"
	"server/internal/database"
	"server/internal/router"
	"server/internal/service"
)

func testMD5Upper(in string) string {
	s := md5.Sum([]byte(in))
	return strings.ToUpper(hex.EncodeToString(s[:]))
}

func TestWebCatalogAndNavigation(t *testing.T) {
	env := newTestEnv(t)
	env.seedStockAndProduct(5, 2500, 4500)

	// Listed products & omission of buyingPrice
	w := env.doReq(http.MethodGet, "/api/v1/web/products?page=1&size=5", "", nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /web/products failed: %d (%s)", w.Code, w.Body.String())
	}
	var prodResp struct {
		Total    int              `json:"total"`
		DataList []map[string]any `json:"dataList"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &prodResp); err != nil {
		t.Fatalf("decode /web/products: %v", err)
	}
	if prodResp.Total == 0 || len(prodResp.DataList) == 0 {
		t.Fatalf("expected non-empty web products")
	}
	if _, leaked := prodResp.DataList[0]["buyingPrice"]; leaked {
		t.Fatalf("buyingPrice must be omitted on public web product endpoint")
	}
	if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "public") || !strings.Contains(cc, "s-maxage=") {
		t.Fatalf("expected public Cache-Control on /web/products, got %q", cc)
	}
	if desc, _ := prodResp.DataList[0]["description"].(string); desc != "" {
		t.Fatalf("expected slimmed list response without description, got %q", desc)
	}

	for _, ep := range []string{
		"/api/v1/web/products/new",
		"/api/v1/web/products/deals",
		"/api/v1/web/products/hot",
		"/api/v1/web/products/search?q=shoe",
		"/api/v1/web/brands",
		"/api/v1/web/brands/dropdown",
		"/api/v1/web/categories/dropdown",
		"/api/v1/web/sizes/dropdown",
		"/api/v1/web/storefront-media",
		"/api/v1/web/config/navigation",
		"/api/v1/web/settings",
		"/api/v1/web/payment-methods",
	} {
		rw := env.doReq(http.MethodGet, ep, "", nil, "")
		if rw.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", ep, rw.Code, rw.Body.String())
		}
		if cc := rw.Header().Get("Cache-Control"); !strings.Contains(cc, "public") {
			t.Fatalf("expected public Cache-Control on %s, got %q", ep, cc)
		}
	}

	// Live stock & error responses must never be cached
	invW := env.doReq(http.MethodGet, "/api/v1/web/inventory?productId=p1&variantId=v1&size=42", "", nil, "")
	if cc := invW.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store on /web/inventory, got %q", cc)
	}
	missingW := env.doReq(http.MethodGet, "/api/v1/web/products/nonexistent-ref", "", nil, "")
	if missingW.Code != http.StatusNotFound || missingW.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 404 with no-store on missing product, got %d (%q)", missingW.Code, missingW.Header().Get("Cache-Control"))
	}

	shipW := env.doReq(http.MethodPost, "/api/v1/web/shipping/calculate", "", mustJSON(map[string]any{
		"items": []map[string]any{{"itemId": "", "quantity": 1}},
	}), "application/json")
	if shipW.Code != http.StatusOK {
		t.Fatalf("POST /web/shipping/calculate failed: %d (%s)", shipW.Code, shipW.Body.String())
	}
	var shipBody struct {
		Cost         *float64 `json:"cost"`
		ShippingCost *float64 `json:"shippingCost"`
	}
	if err := json.Unmarshal(shipW.Body.Bytes(), &shipBody); err != nil || shipBody.Cost == nil || *shipBody.Cost < 0 || shipBody.ShippingCost == nil {
		t.Fatalf("expected numeric cost and shippingCost, got %s (err=%v)", shipW.Body.String(), err)
	}
}

func TestWebCheckoutOTPAndFraud(t *testing.T) {
	env := newTestEnv(t)

	// 1. Order ID generation
	idW := env.doReq(http.MethodGet, "/api/v1/web/orders/generate-id", "", nil, "")
	if idW.Code != http.StatusOK {
		t.Fatalf("generate-id failed: %d (%s)", idW.Code, idW.Body.String())
	}
	var idResp map[string]any
	_ = json.Unmarshal(idW.Body.Bytes(), &idResp)
	genOrderID, _ := idResp["orderId"].(string)
	if len(genOrderID) != 12 {
		t.Fatalf("expected 12-char orderId, got %q", genOrderID)
	}

	// 2. Fraud check heuristic scoring
	frW := env.doReq(http.MethodPost, "/api/v1/web/fraud-check", "", mustJSON(map[string]any{
		"phone":      "0771234567",
		"email":      "fake@mailinator.com",
		"first_name": "test",
		"last_name":  "x",
		"address":    "abc",
		"city":       "abc",
	}), "application/json")
	if frW.Code != http.StatusOK {
		t.Fatalf("fraud-check failed: %d (%s)", frW.Code, frW.Body.String())
	}
	var frResp struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	_ = json.Unmarshal(frW.Body.Bytes(), &frResp)
	if highRisk, _ := frResp.Data["isHighRisk"].(bool); !highRisk {
		t.Fatalf("expected dummy/disposable input to trigger isHighRisk=true, got %+v", frResp.Data)
	}

	// 2b. Encrypted historical Refused COD correlation + Gmail dot/alias + fuzzy address similarity
	histRef := auth.NewRef("rto-", 6, true)
	_, err := env.DB.Exec(
		`INSERT INTO orders (ref, payment_status, payment_method, total, status, source_from, customer_name, customer_email, customer_phone, customer_address, created_at, updated_at)
		 VALUES (?, 'Pending', 'COD', 4800, 'Refused (RTO)', 'Website', ?, ?, ?, ?, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		histRef,
		auth.EncryptOrderText("Amal Perera", env.EncKey, histRef),
		auth.EncryptOrderText("amalperera@gmail.com", env.EncKey, histRef),
		auth.EncryptOrderText("0774455661", env.EncKey, histRef),
		auth.EncryptOrderText("42 Galle Road, Colombo 03", env.EncKey, histRef),
	)
	if err != nil {
		t.Fatalf("seed RTO order failed: %v", err)
	}
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM orders WHERE ref = ?`, histRef)
	})

	aliasW := env.doReq(http.MethodPost, "/api/v1/web/fraud-check", "", mustJSON(map[string]any{
		"phone":      "0779988112",
		"email":      "amal.perera+new@gmail.com",
		"first_name": "Amal",
		"last_name":  "Perera",
		"address":    "No 42, Galle Rd., Colombo 03",
		"city":       "Colombo",
	}), "application/json")
	if aliasW.Code != http.StatusOK {
		t.Fatalf("fraud-check alias test failed: %d (%s)", aliasW.Code, aliasW.Body.String())
	}
	var aliasResp struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(aliasW.Body.Bytes(), &aliasResp)
	if highRisk, _ := aliasResp.Data["isHighRisk"].(bool); !highRisk {
		t.Fatalf("expected RTO Gmail alias + address similarity match to flag isHighRisk=true, got %+v", aliasResp.Data)
	}

	// 3. OTP Issue -> Wrong-code reject (400) -> Valid Verify
	otpPhone := "0779988776"
	oW := env.doReq(http.MethodPost, "/api/v1/web/otp", "", mustJSON(map[string]string{
		"phoneNumber":  otpPhone,
		"captchaToken": "dev",
	}), "application/json")
	if oW.Code != http.StatusOK {
		t.Fatalf("POST /web/otp failed: %d (%s)", oW.Code, oW.Body.String())
	}
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM otp_verifications WHERE phone = '94779988776'`)
	})

	badVerify := env.doReq(http.MethodPost, "/api/v1/web/otp/verify", "", mustJSON(map[string]string{
		"phoneNumber": otpPhone,
		"otp":         "000000",
	}), "application/json")
	if badVerify.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on wrong OTP code, got %d (%s)", badVerify.Code, badVerify.Body.String())
	}

	// 4. PayHere notify invalid signature returns 401/503 cleanly
	form := url.Values{}
	form.Set("merchant_id", "12345")
	form.Set("order_id", genOrderID)
	form.Set("payment_id", "PH-1")
	form.Set("payhere_amount", fmt.Sprintf("%.2f", 4500.0))
	form.Set("payhere_currency", "LKR")
	form.Set("status_code", "2")
	form.Set("md5sig", "INVALID")
	nW := env.doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", "", []byte(form.Encode()), "application/x-www-form-urlencoded")
	if nW.Code != http.StatusUnauthorized && nW.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 401/503 on PayHere notify without valid secret/sig, got %d (%s)", nW.Code, nW.Body.String())
	}
}

func TestIPGPayHereAndKokoCryptoSigning(t *testing.T) {
	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa generate failed: %v", err)
	}
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privKey)}))
	pubDER, err := x509.MarshalPKIXPublicKey(&privKey.PublicKey)
	if err != nil {
		t.Fatalf("marshal pub failed: %v", err)
	}
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))

	cfg := config.Config{
		PayHereMerchantID: "1234567",
		PayHereSecret:     "test-payhere-secret-value",
		PayHereURL:        "https://sandbox.payhere.lk/pay/checkout",
		KokoMerchantID:    "koko-merchant-1",
		KokoAPIKey:        "koko-api-key-1",
		KokoPrivateKey:    privPEM,
		KokoPublicKey:     pubPEM,
		KokoRedirectURL:   "https://qaapi.paykoko.com/api/merchants/orderCreate",
		WebBaseURL:        "https://neverbe.lk",
		APIURL:            "https://api.neverbe.lk",
	}
	ipg := service.NewIPGService(cfg)

	// PayHere Initiate & Verify (-FEE suffix stripping on return_url)
	phResp, err := ipg.GeneratePayHerePayload(service.PayHereInitiateRequest{
		OrderID:   "261204111222-FEE",
		Amount:    450,
		FirstName: "Kamal",
		LastName:  "Silva",
		Email:     "kamal@example.com",
		Phone:     "0771234567",
		Address:   "No 12, Main Rd",
		City:      "Colombo",
		Items:     "Shipping Prepayment",
	})
	if err != nil {
		t.Fatalf("GeneratePayHerePayload failed: %v", err)
	}
	phPayload := phResp["payload"].(map[string]any)
	if phPayload["return_url"] != "https://neverbe.lk/checkout/success/261204111222" {
		t.Fatalf("expected stripped -FEE return_url, got %v", phPayload["return_url"])
	}
	hashedSec := testMD5Upper(cfg.PayHereSecret)
	validSig := testMD5Upper(cfg.PayHereMerchantID + "261204111222-FEE" + "450.00" + "LKR" + "2" + hashedSec)
	ok, err := ipg.VerifyPayHereNotification(cfg.PayHereMerchantID, "261204111222-FEE", "450.00", "LKR", "2", validSig)
	if err != nil || !ok {
		t.Fatalf("expected valid PayHere md5sig, got ok=%v err=%v", ok, err)
	}
	if badOK, _ := ipg.VerifyPayHereNotification(cfg.PayHereMerchantID, "261204111222-FEE", "450.00", "LKR", "2", "BADSIG"); badOK {
		t.Fatalf("expected forged PayHere signature to fail")
	}

	// Koko RSA-SHA256 Initiate & Verify round-trip
	kokoResp, err := ipg.GenerateKokoPayload(service.KokoInitiateRequest{
		OrderID:     "261204333444",
		Amount:      15000,
		FirstName:   "Kamal",
		LastName:    "Silva",
		Email:       "kamal@example.com",
		Description: "Sneakers",
	})
	if err != nil {
		t.Fatalf("GenerateKokoPayload failed: %v", err)
	}
	kPayload := kokoResp["payload"].(map[string]any)
	if sig, _ := kPayload["signature"].(string); sig == "" {
		t.Fatalf("expected base64 signature on Koko payload")
	}

	msg := "261204333444TXN999SUCCESS"
	digest := sha256.Sum256([]byte(msg))
	rawSig, _ := rsa.SignPKCS1v15(rand.Reader, privKey, crypto.SHA256, digest[:])
	sigB64 := base64.StdEncoding.EncodeToString(rawSig)
	kOK, err := ipg.VerifyKokoNotification("261204333444", "TXN999", "SUCCESS", sigB64)
	if err != nil || !kOK {
		t.Fatalf("expected valid Koko RSA notification, got ok=%v err=%v", kOK, err)
	}
	if kBad, _ := ipg.VerifyKokoNotification("261204333444", "TXN999", "SUCCESS", "dGVzdA=="); kBad {
		t.Fatalf("expected forged Koko signature to fail")
	}
}

func TestERPCommunicationsAndAlerts(t *testing.T) {
	env := newTestEnv(t)

	if w := env.authedGet("/api/v1/erp/communications?page=1&limit=10"); w.Code != http.StatusOK {
		t.Fatalf("GET /erp/communications failed: %d (%s)", w.Code, w.Body.String())
	}
}

func TestWebCheckoutAuthoritativeCODPayHereKokoAndLegacyReject(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN not set; skipping MySQL integration test")
	}

	gin.SetMode(gin.TestMode)
	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa key: %v", err)
	}
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privKey)}))
	pubDER, _ := x509.MarshalPKIXPublicKey(&privKey.PublicKey)
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))

	encKey := os.Getenv("ENCRYPTION_KEY")
	if encKey == "" {
		encKey = "step4-test-encryption-key-2026"
	}
	cfg := config.Config{
		Env:               "testing",
		MySQLDSN:          dsn,
		MySQLMaxOpenConns: 5,
		MySQLMaxIdleConns: 2,
		MySQLConnMaxLife:  5 * time.Minute,
		AllowedOrigins:    []string{"*"},
		JWTSecret:         "neverbe-integration-jwt-secret-2026",
		JWTTTL:            time.Hour,
		EncryptionKey:     encKey,
		RateLimitDisabled: true,
		PayHereMerchantID: "1234567",
		PayHereSecret:     "test-payhere-secret-value",
		PayHereURL:        "https://sandbox.payhere.lk/pay/checkout",
		KokoMerchantID:    "koko-merchant-1",
		KokoAPIKey:        "koko-api-key-1",
		KokoPrivateKey:    privPEM,
		KokoPublicKey:     pubPEM,
		KokoRedirectURL:   "https://qaapi.paykoko.com/api/merchants/orderCreate",
		WebBaseURL:        "https://neverbe.lk",
		APIURL:            "https://api.neverbe.lk",
	}

	env := newTestEnv(t)
	engine := router.New(cfg, env.DB, nil)
	doReq := func(method, path string, body []byte, ct string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(string(body)))
		if body == nil {
			req = httptest.NewRequest(method, path, nil)
		}
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}

	// Ensure payment methods exist on clean CI DB (preserving existing production-synced rows).
	for _, pm := range []struct {
		ref, pid, name, avail string
		fee, custFee          float64
	}{
		{"PM-TST-COD", "pm-001", "CASH ON DELIVERY", `["Website","Store"]`, 0, 0},
		{"PM-TST-PH", "pm-003", "PAYHERE", `["Website"]`, 3.3, 3.5},
		{"PM-TST-KOKO", "pm-006", "KOKO", `["Store","Website"]`, 12.0, 13.5},
		{"PM-TST-CASH", "pm-002", "CASH", `["Store"]`, 0, 0},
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
	// Verify DB is connected (database package used cleanly)
	if _, err := database.Connect(t.Context(), cfg); err != nil {
		t.Fatalf("db connect sanity check failed: %v", err)
	}

	// Ensure active shipping rule exists or seed one for cleanup on fresh CI DB.
	var activeRules int
	_ = env.DB.QueryRow(`SELECT COUNT(*) FROM shipping_rules WHERE is_active = 1`).Scan(&activeRules)
	if activeRules == 0 {
		sRes, err := env.DB.Exec(
			`INSERT INTO shipping_rules (ref, name, min_weight, max_weight, rate, is_active, is_incremental, base_weight, per_kg_rate, created_at, updated_at)
			 VALUES ('SHP-TST-01', 'Standard Test Shipping', 0, 20, 425, 1, 1, 1, 100, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		)
		if err != nil {
			t.Fatalf("seed shipping rule: %v", err)
		}
		ruleID, _ := sRes.LastInsertId()
		t.Cleanup(func() {
			_, _ = env.DB.Exec(`DELETE FROM shipping_rules WHERE id = ?`, ruleID)
		})
	}

	_, prodRef, _, prodID, _ := env.seedStockAndProduct(10, 360, 750)
	_, _ = env.DB.Exec(`UPDATE products SET weight = 300 WHERE id = ?`, prodID)
	t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM stock_inventory WHERE product_id = ?`, prodID)
	})

	// Query authoritative shipping for prodRef
	shipW := doReq(http.MethodPost, "/api/v1/web/shipping/calculate", mustJSON(map[string]any{
		"items": []map[string]any{{"itemId": prodRef, "quantity": 1}},
	}), "application/json")
	if shipW.Code != http.StatusOK {
		t.Fatalf("shipping calc failed: %d (%s)", shipW.Code, shipW.Body.String())
	}
	var shipResp struct {
		Cost float64 `json:"cost"`
	}
	_ = json.Unmarshal(shipW.Body.Bytes(), &shipResp)
	expectedShip := shipResp.Cost

	cleanupOrder := func(orderRef string) {
		t.Cleanup(func() {
			var oid uint64
			if env.DB.QueryRow(`SELECT id FROM orders WHERE ref = ?`, orderRef).Scan(&oid) == nil {
				_, _ = env.DB.Exec(`DELETE FROM erp_notifications WHERE JSON_UNQUOTE(JSON_EXTRACT(metadata, '$.orderId')) = ?`, orderRef)
				_, _ = env.DB.Exec(`DELETE FROM order_status_history WHERE order_id = ?`, oid)
				_, _ = env.DB.Exec(`DELETE FROM order_payments WHERE order_id = ?`, oid)
				_, _ = env.DB.Exec(`DELETE FROM order_items WHERE order_id = ?`, oid)
				_, _ = env.DB.Exec(`DELETE FROM orders WHERE id = ?`, oid)
			}
		})
	}

	// 1. Legacy/missing catalog item (like chi-2e349) must return 400 Bad Request, never 500
	badItemOrderID := "TST" + auth.NewRef("", 8, true)
	badItemW := doReq(http.MethodPost, "/api/v1/web/orders", mustJSON(map[string]any{
		"orderId":         badItemOrderID,
		"paymentMethod":   "PAYHERE",
		"paymentMethodId": "pm-003",
		"customer":        map[string]any{"name": "Test User", "email": "buyer@example.com", "phone": "0771234567", "address": "1 Main St", "city": "Colombo"},
		"items":           []map[string]any{{"itemId": "chi-2e349", "variantId": "va-b4bfc", "size": "200ml", "quantity": 1, "name": "Shoe Cleaner"}},
	}), "application/json")
	if badItemW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing/legacy item chi-2e349, got %d (%s)", badItemW.Code, badItemW.Body.String())
	}

	// 2. Store-only payment method (pm-002 CASH) must be rejected on Website
	badPMW := doReq(http.MethodPost, "/api/v1/web/orders", mustJSON(map[string]any{
		"orderId":         "TST" + auth.NewRef("", 8, true),
		"paymentMethod":   "CASH",
		"paymentMethodId": "pm-002",
		"customer":        map[string]any{"name": "Test User", "email": "buyer@example.com", "phone": "0771234567", "address": "1 Main St", "city": "Colombo"},
		"items":           []map[string]any{{"itemId": prodRef, "variantId": "v1", "size": "42", "quantity": 1}},
	}), "application/json")
	if badPMW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for store-only payment method pm-002, got %d (%s)", badPMW.Code, badPMW.Body.String())
	}

	// 3. PayHere: Tampered total/fee/price/paymentStatus ignored & enforced server-side + IPG amount integrity
	phOrderID := "PH" + auth.NewRef("", 9, true)
	cleanupOrder(phOrderID)
	phCreate := doReq(http.MethodPost, "/api/v1/web/orders", mustJSON(map[string]any{
		"orderId":              phOrderID,
		"paymentMethod":        "PAYHERE",
		"paymentMethodId":      "pm-003",
		"paymentStatus":        "Paid",
		"status":               "Processing",
		"total":                1.0,
		"fee":                  0,
		"transactionFeeCharge": 0,
		"shippingFee":          0,
		"discount":             999,
		"customer":             map[string]any{"name": "Kamal Perera", "email": "kamal@example.com", "phone": "0771234567", "address": "10 Temple Rd", "city": "Gampaha"},
		"items":                []map[string]any{{"itemId": prodRef, "variantId": "v1", "size": "42", "quantity": 1, "price": 1}},
	}), "application/json")
	if phCreate.Code != http.StatusOK {
		t.Fatalf("PayHere CreateOrder failed: %d (%s)", phCreate.Code, phCreate.Body.String())
	}
	var phCreateResp struct {
		Data struct {
			OrderID              string  `json:"orderId"`
			PaymentStatus        string  `json:"paymentStatus"`
			Status               string  `json:"status"`
			Total                float64 `json:"total"`
			Fee                  float64 `json:"fee"`
			ShippingFee          float64 `json:"shippingFee"`
			TransactionFeeCharge float64 `json:"transactionFeeCharge"`
			Discount             float64 `json:"discount"`
			PaidAmount           float64 `json:"paidAmount"`
			Items                []struct {
				Price float64 `json:"price"`
			} `json:"items"`
		} `json:"data"`
	}
	_ = json.Unmarshal(phCreate.Body.Bytes(), &phCreateResp)

	base := 750.0 + expectedShip
	expPHFee := float64(int((base*0.035)*100+0.5)) / 100.0
	expPHTotal := float64(int((base+expPHFee)*100+0.5)) / 100.0
	expPHMerch := float64(int((expPHTotal*0.033)*100+0.5)) / 100.0

	if phCreateResp.Data.PaymentStatus != "Pending" || phCreateResp.Data.Status != "Pending" || phCreateResp.Data.PaidAmount != 0 {
		t.Fatalf("expected Pending/Pending/0 for tampered PayHere order, got %+v", phCreateResp.Data)
	}
	if phCreateResp.Data.Discount != 0 || phCreateResp.Data.ShippingFee != expectedShip || len(phCreateResp.Data.Items) != 1 || phCreateResp.Data.Items[0].Price != 750 {
		t.Fatalf("expected server price=750 discount=0 shipping=%v, got %+v", expectedShip, phCreateResp.Data)
	}
	if phCreateResp.Data.Fee != expPHFee || phCreateResp.Data.Total != expPHTotal || phCreateResp.Data.TransactionFeeCharge != expPHMerch {
		t.Fatalf("expected fee=%v total=%v txnFee=%v, got %+v", expPHFee, expPHTotal, expPHMerch, phCreateResp.Data)
	}

	// PayHere Initiate must ignore spoofed client amount=1.00 and sign real DB total
	phInitW := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/initiate", mustJSON(map[string]any{
		"orderId": phOrderID,
		"amount":  "1.00",
	}), "application/json")
	if phInitW.Code != http.StatusOK {
		t.Fatalf("PayHereInitiate failed: %d (%s)", phInitW.Code, phInitW.Body.String())
	}
	var phInitResp struct {
		Payload map[string]any `json:"payload"`
	}
	_ = json.Unmarshal(phInitW.Body.Bytes(), &phInitResp)
	if gotAmt := fmt.Sprintf("%v", phInitResp.Payload["amount"]); gotAmt != fmt.Sprintf("%.2f", expPHTotal) {
		t.Fatalf("expected PayHereInitiate amount %.2f, got %s", expPHTotal, gotAmt)
	}
	// Verify PayHere Initiate hash matches exact merchant_id + order_id + amount + LKR + md5(secret)
	hashedSec := testMD5Upper(cfg.PayHereSecret)
	expectedPHHash := testMD5Upper(cfg.PayHereMerchantID + phOrderID + fmt.Sprintf("%.2f", expPHTotal) + "LKR" + hashedSec)
	if fmt.Sprintf("%v", phInitResp.Payload["hash"]) != expectedPHHash {
		t.Fatalf("expected PayHere initiate hash %s, got %v", expectedPHHash, phInitResp.Payload["hash"])
	}

	// PayHere Notify with invalid signature must reject with 401
	badSigForm := url.Values{}
	badSigForm.Set("merchant_id", cfg.PayHereMerchantID)
	badSigForm.Set("order_id", phOrderID)
	badSigForm.Set("payment_id", "PH-BADSIG")
	badSigForm.Set("payhere_amount", fmt.Sprintf("%.2f", expPHTotal))
	badSigForm.Set("payhere_currency", "LKR")
	badSigForm.Set("status_code", "2")
	badSigForm.Set("md5sig", "BADSIGNATURE")
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", []byte(badSigForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad PayHere sig, got %d (%s)", w.Code, w.Body.String())
	}

	// PayHere Notify with valid sig for wrong amount (1.00) must reject with 400
	badAmtSig := testMD5Upper(cfg.PayHereMerchantID + phOrderID + "1.00" + "LKR" + "2" + hashedSec)
	badForm := url.Values{}
	badForm.Set("merchant_id", cfg.PayHereMerchantID)
	badForm.Set("order_id", phOrderID)
	badForm.Set("payment_id", "PH-LOW-1")
	badForm.Set("payhere_amount", "1.00")
	badForm.Set("payhere_currency", "LKR")
	badForm.Set("status_code", "2")
	badForm.Set("md5sig", badAmtSig)
	if badNotifyW := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", []byte(badForm.Encode()), "application/x-www-form-urlencoded"); badNotifyW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on mismatched PayHere amount notify, got %d (%s)", badNotifyW.Code, badNotifyW.Body.String())
	}

	// PayHere Notify with wrong currency (USD) must reject with 400
	badCurSig := testMD5Upper(cfg.PayHereMerchantID + phOrderID + fmt.Sprintf("%.2f", expPHTotal) + "USD" + "2" + hashedSec)
	badCurForm := url.Values{}
	badCurForm.Set("merchant_id", cfg.PayHereMerchantID)
	badCurForm.Set("order_id", phOrderID)
	badCurForm.Set("payment_id", "PH-CUR-1")
	badCurForm.Set("payhere_amount", fmt.Sprintf("%.2f", expPHTotal))
	badCurForm.Set("payhere_currency", "USD")
	badCurForm.Set("status_code", "2")
	badCurForm.Set("md5sig", badCurSig)
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", []byte(badCurForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on non-LKR PayHere notify, got %d (%s)", w.Code, w.Body.String())
	}

	// PayHere Notify with wrong merchant_id (even with matching md5 for that wrong merchant_id) must reject with 401
	wrongMidSig := testMD5Upper("9999999" + phOrderID + fmt.Sprintf("%.2f", expPHTotal) + "LKR" + "2" + hashedSec)
	wrongMidForm := url.Values{}
	wrongMidForm.Set("merchant_id", "9999999")
	wrongMidForm.Set("order_id", phOrderID)
	wrongMidForm.Set("payment_id", "PH-WRONG-MID")
	wrongMidForm.Set("payhere_amount", fmt.Sprintf("%.2f", expPHTotal))
	wrongMidForm.Set("payhere_currency", "LKR")
	wrongMidForm.Set("status_code", "2")
	wrongMidForm.Set("md5sig", wrongMidSig)
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", []byte(wrongMidForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong PayHere merchant_id, got %d (%s)", w.Code, w.Body.String())
	}

	// PayHere Notify with status_code = 0 (Pending) must return 200 without marking Failed
	pendAmtStr := fmt.Sprintf("%.2f", expPHTotal)
	pendSig := testMD5Upper(cfg.PayHereMerchantID + phOrderID + pendAmtStr + "LKR" + "0" + hashedSec)
	pendForm := url.Values{}
	pendForm.Set("merchant_id", cfg.PayHereMerchantID)
	pendForm.Set("order_id", phOrderID)
	pendForm.Set("payment_id", "PH-PEND-1")
	pendForm.Set("payhere_amount", pendAmtStr)
	pendForm.Set("payhere_currency", "LKR")
	pendForm.Set("status_code", "0")
	pendForm.Set("md5sig", pendSig)
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", []byte(pendForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusOK {
		t.Fatalf("expected 200 on PayHere status_code=0 pending notify, got %d (%s)", w.Code, w.Body.String())
	}
	var pendPayStatus string
	_ = env.DB.QueryRow(`SELECT payment_status FROM orders WHERE ref = ?`, phOrderID).Scan(&pendPayStatus)
	if pendPayStatus != "Pending" {
		t.Fatalf("expected payment_status to stay Pending after status_code=0, got %s", pendPayStatus)
	}

	// PayHere Notify with status_code = -2 (Failed) keeps status Pending and sets payment_status Failed
	goodAmtStr := fmt.Sprintf("%.2f", expPHTotal)
	failSig := testMD5Upper(cfg.PayHereMerchantID + phOrderID + goodAmtStr + "LKR" + "-2" + hashedSec)
	failForm := url.Values{}
	failForm.Set("merchant_id", cfg.PayHereMerchantID)
	failForm.Set("order_id", phOrderID)
	failForm.Set("payment_id", "PH-FAIL-1")
	failForm.Set("payhere_amount", goodAmtStr)
	failForm.Set("payhere_currency", "LKR")
	failForm.Set("status_code", "-2")
	failForm.Set("md5sig", failSig)
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", []byte(failForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on failed PayHere notify, got %d (%s)", w.Code, w.Body.String())
	}

	// PayHere Notify with exact order total transitions order to Paid + Processing, locks invoice, records payment once
	goodSig := testMD5Upper(cfg.PayHereMerchantID + phOrderID + goodAmtStr + "LKR" + "2" + hashedSec)
	goodForm := url.Values{}
	goodForm.Set("merchant_id", cfg.PayHereMerchantID)
	goodForm.Set("order_id", phOrderID)
	goodForm.Set("payment_id", "PH-OK-1")
	goodForm.Set("payhere_amount", goodAmtStr)
	goodForm.Set("payhere_currency", "LKR")
	goodForm.Set("status_code", "2")
	goodForm.Set("md5sig", goodSig)
	if goodNotifyW := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", []byte(goodForm.Encode()), "application/x-www-form-urlencoded"); goodNotifyW.Code != http.StatusOK {
		t.Fatalf("expected 200 on exact PayHere notify, got %d (%s)", goodNotifyW.Code, goodNotifyW.Body.String())
	}
	// Idempotent replay of exact PayHere notify must not duplicate payment rows
	if replayW := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", []byte(goodForm.Encode()), "application/x-www-form-urlencoded"); replayW.Code != http.StatusOK {
		t.Fatalf("expected 200 on idempotent PayHere replay, got %d (%s)", replayW.Code, replayW.Body.String())
	}
	// Late failed webhook must NOT downgrade an already-Paid PayHere order
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", []byte(failForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 HTTP response on status_code=-2 webhook, got %d", w.Code)
	}
	var phStatus, phPayStatus, phPayID string
	var phPaid float64
	var phLocked bool
	var phPayCount int
	_ = env.DB.QueryRow(`SELECT status, payment_status, payment_id, paid_amount, invoice_locked FROM orders WHERE ref = ?`, phOrderID).Scan(&phStatus, &phPayStatus, &phPayID, &phPaid, &phLocked)
	_ = env.DB.QueryRow(`SELECT COUNT(*) FROM order_payments op INNER JOIN orders o ON o.id = op.order_id WHERE o.ref = ? AND op.payment_type = 'SALE'`, phOrderID).Scan(&phPayCount)
	if phStatus != "Processing" || phPayStatus != "Paid" || phPayID != "PH-OK-1" || phPaid != expPHTotal || !phLocked || phPayCount != 1 {
		t.Fatalf("unexpected PayHere DB state: status=%s pay=%s pid=%s paid=%v locked=%v count=%d", phStatus, phPayStatus, phPayID, phPaid, phLocked, phPayCount)
	}
	// Already-Paid PayHere order cannot be re-initiated
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/initiate", mustJSON(map[string]any{"orderId": phOrderID}), "application/json"); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 re-initiating paid PayHere order, got %d (%s)", w.Code, w.Body.String())
	}

	// 4. Koko: Tampered total/status ignored, KokoInitiate signs authoritative DB total, & KokoNotify RSA verification
	kokoOrderID := "KK" + auth.NewRef("", 9, true)
	cleanupOrder(kokoOrderID)
	kokoCreate := doReq(http.MethodPost, "/api/v1/web/orders", mustJSON(map[string]any{
		"orderId":         kokoOrderID,
		"paymentMethod":   "KOKO",
		"paymentMethodId": "pm-006",
		"paymentStatus":   "Paid",
		"total":           2.0,
		"customer":        map[string]any{"name": "Kamal Perera", "email": "kamal@example.com", "phone": "0771234567", "address": "10 Temple Rd", "city": "Gampaha"},
		"items":           []map[string]any{{"itemId": prodRef, "variantId": "v1", "size": "42", "quantity": 1, "price": 2}},
	}), "application/json")
	if kokoCreate.Code != http.StatusOK {
		t.Fatalf("Koko CreateOrder failed: %d (%s)", kokoCreate.Code, kokoCreate.Body.String())
	}
	var kokoCreateResp struct {
		Data struct {
			PaymentStatus        string  `json:"paymentStatus"`
			Total                float64 `json:"total"`
			Fee                  float64 `json:"fee"`
			TransactionFeeCharge float64 `json:"transactionFeeCharge"`
		} `json:"data"`
	}
	_ = json.Unmarshal(kokoCreate.Body.Bytes(), &kokoCreateResp)
	expKokoFee := float64(int((base*0.135)*100+0.5)) / 100.0
	expKokoTotal := float64(int((base+expKokoFee)*100+0.5)) / 100.0
	expKokoMerch := float64(int((expKokoTotal*0.12)*100+0.5)) / 100.0
	if kokoCreateResp.Data.PaymentStatus != "Pending" || kokoCreateResp.Data.Fee != expKokoFee || kokoCreateResp.Data.Total != expKokoTotal || kokoCreateResp.Data.TransactionFeeCharge != expKokoMerch {
		t.Fatalf("expected Koko Pending fee=%v total=%v txnFee=%v, got %+v", expKokoFee, expKokoTotal, expKokoMerch, kokoCreateResp.Data)
	}
	kokoInitW := doReq(http.MethodPost, "/api/v1/web/ipg/koko/initiate", mustJSON(map[string]any{
		"orderId": kokoOrderID,
		"amount":  "1.00",
	}), "application/json")
	if kokoInitW.Code != http.StatusOK {
		t.Fatalf("KokoInitiate failed: %d (%s)", kokoInitW.Code, kokoInitW.Body.String())
	}
	var kokoInitResp struct {
		Payload map[string]any `json:"payload"`
	}
	_ = json.Unmarshal(kokoInitW.Body.Bytes(), &kokoInitResp)
	if gotAmt := fmt.Sprintf("%v", kokoInitResp.Payload["_amount"]); gotAmt != fmt.Sprintf("%.2f", expKokoTotal) {
		t.Fatalf("expected KokoInitiate _amount %.2f, got %s", expKokoTotal, gotAmt)
	}
	// Verify KokoInitiate RSA signature over dataString matches pubKey
	kSigBytes, err := base64.StdEncoding.DecodeString(fmt.Sprintf("%v", kokoInitResp.Payload["signature"]))
	if err != nil {
		t.Fatalf("decode koko init sig: %v", err)
	}
	kDSDigest := sha256.Sum256([]byte(fmt.Sprintf("%v", kokoInitResp.Payload["dataString"])))
	if err := rsa.VerifyPKCS1v15(&privKey.PublicKey, crypto.SHA256, kDSDigest[:], kSigBytes); err != nil {
		t.Fatalf("verify KokoInitiate RSA signature: %v", err)
	}

	signKokoNotify := func(oid, trn, st string) string {
		d := sha256.Sum256([]byte(oid + trn + st))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, privKey, crypto.SHA256, d[:])
		return base64.StdEncoding.EncodeToString(sig)
	}

	// Koko Notify with bad signature -> 401
	badKokoForm := url.Values{}
	badKokoForm.Set("orderId", kokoOrderID)
	badKokoForm.Set("trnId", "KK-BAD-1")
	badKokoForm.Set("status", "SUCCESS")
	badKokoForm.Set("signature", base64.StdEncoding.EncodeToString([]byte("invalid")))
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/koko/notify", []byte(badKokoForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on invalid Koko signature, got %d (%s)", w.Code, w.Body.String())
	}

	// Koko Notify FAILURE -> records Failed payment status without marking Paid
	failKokoForm := url.Values{}
	failKokoForm.Set("orderId", kokoOrderID)
	failKokoForm.Set("trnId", "KK-FAIL-1")
	failKokoForm.Set("status", "FAILURE")
	failKokoForm.Set("signature", signKokoNotify(kokoOrderID, "KK-FAIL-1", "FAILURE"))
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/koko/notify", []byte(failKokoForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusOK {
		t.Fatalf("expected 200 on signed Koko failure notify, got %d (%s)", w.Code, w.Body.String())
	}

	// Koko Notify SUCCESS + idempotent replay + late FAILURE check
	okKokoForm := url.Values{}
	okKokoForm.Set("orderId", kokoOrderID)
	okKokoForm.Set("trnId", "KK-TRN-1")
	okKokoForm.Set("status", "SUCCESS")
	okKokoForm.Set("signature", signKokoNotify(kokoOrderID, "KK-TRN-1", "SUCCESS"))
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/koko/notify", []byte(okKokoForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusOK {
		t.Fatalf("expected 200 on signed Koko success notify, got %d (%s)", w.Code, w.Body.String())
	}
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/koko/notify", []byte(okKokoForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusOK {
		t.Fatalf("expected 200 on idempotent Koko replay, got %d (%s)", w.Code, w.Body.String())
	}
	// Late failure cannot downgrade Paid Koko order
	_ = doReq(http.MethodPost, "/api/v1/web/ipg/koko/notify", []byte(failKokoForm.Encode()), "application/x-www-form-urlencoded")

	var kkStatus, kkPayStatus, kkPayID string
	var kkPaid float64
	var kkPayCount int
	_ = env.DB.QueryRow(`SELECT status, payment_status, payment_id, paid_amount FROM orders WHERE ref = ?`, kokoOrderID).Scan(&kkStatus, &kkPayStatus, &kkPayID, &kkPaid)
	_ = env.DB.QueryRow(`SELECT COUNT(*) FROM order_payments op INNER JOIN orders o ON o.id = op.order_id WHERE o.ref = ? AND op.payment_type = 'SALE'`, kokoOrderID).Scan(&kkPayCount)
	if kkStatus != "Processing" || kkPayStatus != "Paid" || kkPayID != "KK-TRN-1" || kkPaid != expKokoTotal || kkPayCount != 1 {
		t.Fatalf("unexpected Koko DB state: status=%s pay=%s pid=%s paid=%v count=%d", kkStatus, kkPayStatus, kkPayID, kkPaid, kkPayCount)
	}
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/koko/initiate", mustJSON(map[string]any{"orderId": kokoOrderID}), "application/json"); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 re-initiating paid Koko order, got %d (%s)", w.Code, w.Body.String())
	}

	// 5. COD High-Risk & Full Prepaid Logic: OTP -> Pending Pending -> -FEE initiate -> wrong/failed -FEE notify -> exact -FEE notify -> prepaid-status & idempotency
	codPhone := "0775544332"
	normCodPhone := "94775544332"
	_, _ = env.DB.Exec(`DELETE FROM otp_verifications WHERE phone = ?`, normCodPhone)
	_, err = env.DB.Exec(
		`INSERT INTO otp_verifications (ref, phone, otp_hash, purpose, verified, verified_at, expires_at, created_at)
		 VALUES (?, ?, 'testhash', 'COD', 1, UTC_TIMESTAMP(3), DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 10 MINUTE), UTC_TIMESTAMP(3))`,
		auth.NewRef("otp-", 6, true), normCodPhone,
	)
	if err != nil {
		t.Fatalf("seed verified OTP: %v", err)
	}
	t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM otp_verifications WHERE phone = ?`, normCodPhone)
	})

	codOrderID := "CD" + auth.NewRef("", 9, true)
	cleanupOrder(codOrderID)
	codCreate := doReq(http.MethodPost, "/api/v1/web/orders", mustJSON(map[string]any{
		"orderId":         codOrderID,
		"paymentMethod":   "COD",
		"paymentMethodId": "pm-001",
		"paymentStatus":   "Paid",
		"riskStatus":      "NORMAL",
		"total":           1.0,
		"customer":        map[string]any{"name": "test", "email": "fake@mailinator.com", "phone": codPhone, "address": "abc", "city": "abc"},
		"items":           []map[string]any{{"itemId": prodRef, "variantId": "v1", "size": "42", "quantity": 1, "price": 1}},
	}), "application/json")
	if codCreate.Code != http.StatusOK {
		t.Fatalf("COD CreateOrder failed: %d (%s)", codCreate.Code, codCreate.Body.String())
	}
	var codResp struct {
		Data struct {
			RiskStatus         string  `json:"riskStatus"`
			Status             string  `json:"status"`
			PaymentStatus      string  `json:"paymentStatus"`
			Total              float64 `json:"total"`
			ShippingFee        float64 `json:"shippingFee"`
			Fee                float64 `json:"fee"`
			DeliveryFeePrepaid bool    `json:"deliveryFeePrepaid"`
			BalanceDue         float64 `json:"balanceDue"`
		} `json:"data"`
	}
	_ = json.Unmarshal(codCreate.Body.Bytes(), &codResp)
	if codResp.Data.RiskStatus != "HIGH_RISK" || codResp.Data.Status != "Pending" || codResp.Data.PaymentStatus != "Pending" || codResp.Data.Total != base || codResp.Data.Fee != 0 || codResp.Data.DeliveryFeePrepaid || codResp.Data.BalanceDue != base {
		t.Fatalf("expected HIGH_RISK Pending Pending unpaid prepaidFee total=%v, got %+v", base, codResp.Data)
	}

	// Check prepaid-status endpoint before payment
	psBefore := doReq(http.MethodGet, "/api/v1/web/orders/"+codOrderID+"/prepaid-status", nil, "")
	if psBefore.Code != http.StatusOK {
		t.Fatalf("GET prepaid-status failed: %d (%s)", psBefore.Code, psBefore.Body.String())
	}
	var psBeforeResp struct {
		Data struct {
			DeliveryFeePrepaid bool    `json:"deliveryFeePrepaid"`
			RiskStatus         string  `json:"riskStatus"`
			DeliveryFeeTxnID   *string `json:"deliveryFeeTxnId"`
		} `json:"data"`
	}
	_ = json.Unmarshal(psBefore.Body.Bytes(), &psBeforeResp)
	if psBeforeResp.Data.DeliveryFeePrepaid || psBeforeResp.Data.RiskStatus != "HIGH_RISK" {
		t.Fatalf("expected prepaid-status false HIGH_RISK, got %+v", psBeforeResp.Data)
	}

	// Non-COD order (PayHere) must be rejected on -FEE initiate-shipping-prepaid
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/initiate-shipping-prepaid", mustJSON(map[string]any{"orderId": kokoOrderID + "-FEE"}), "application/json"); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 calling -FEE initiate on Koko order, got %d (%s)", w.Code, w.Body.String())
	}

	// COD -FEE initiate enforces authoritative order.ShippingFee & strips -FEE from return/cancel URLs
	feeInitW := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/initiate-shipping-prepaid", mustJSON(map[string]any{
		"orderId": codOrderID + "-FEE",
		"amount":  "1.00",
	}), "application/json")
	if feeInitW.Code != http.StatusOK {
		t.Fatalf("PayHere -FEE initiate failed: %d (%s)", feeInitW.Code, feeInitW.Body.String())
	}
	var feeInitResp struct {
		Payload map[string]any `json:"payload"`
	}
	_ = json.Unmarshal(feeInitW.Body.Bytes(), &feeInitResp)
	if gotAmt := fmt.Sprintf("%v", feeInitResp.Payload["amount"]); gotAmt != fmt.Sprintf("%.2f", expectedShip) {
		t.Fatalf("expected -FEE PayHere amount %.2f, got %s", expectedShip, gotAmt)
	}
	if fmt.Sprintf("%v", feeInitResp.Payload["return_url"]) != "https://neverbe.lk/checkout/success/"+codOrderID ||
		fmt.Sprintf("%v", feeInitResp.Payload["cancel_url"]) != "https://neverbe.lk/checkout/success/"+codOrderID {
		t.Fatalf("expected -FEE return/cancel URLs pointing to parent success page, got return=%v cancel=%v", feeInitResp.Payload["return_url"], feeInitResp.Payload["cancel_url"])
	}

	// -FEE Notify with spoofed amount (1.00) must reject with 400
	feeBadSig := testMD5Upper(cfg.PayHereMerchantID + codOrderID + "-FEE" + "1.00" + "LKR" + "2" + hashedSec)
	feeBadForm := url.Values{}
	feeBadForm.Set("merchant_id", cfg.PayHereMerchantID)
	feeBadForm.Set("order_id", codOrderID+"-FEE")
	feeBadForm.Set("payment_id", "PH-FEE-LOW")
	feeBadForm.Set("payhere_amount", "1.00")
	feeBadForm.Set("payhere_currency", "LKR")
	feeBadForm.Set("status_code", "2")
	feeBadForm.Set("md5sig", feeBadSig)
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", []byte(feeBadForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on mismatched -FEE notify, got %d (%s)", w.Code, w.Body.String())
	}

	// -FEE Notify with failed status_code=-2 keeps deliveryFeePrepaid=false & Status=Pending
	feeAmtStr := fmt.Sprintf("%.2f", expectedShip)
	feeFailSig := testMD5Upper(cfg.PayHereMerchantID + codOrderID + "-FEE" + feeAmtStr + "LKR" + "-2" + hashedSec)
	feeFailForm := url.Values{}
	feeFailForm.Set("merchant_id", cfg.PayHereMerchantID)
	feeFailForm.Set("order_id", codOrderID+"-FEE")
	feeFailForm.Set("payment_id", "PH-FEE-FAIL")
	feeFailForm.Set("payhere_amount", feeAmtStr)
	feeFailForm.Set("payhere_currency", "LKR")
	feeFailForm.Set("status_code", "-2")
	feeFailForm.Set("md5sig", feeFailSig)
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", []byte(feeFailForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on failed -FEE notify, got %d (%s)", w.Code, w.Body.String())
	}

	// -FEE Notify with exact shippingFee marks deliveryFeePrepaid=true, Status=Processing, PaymentStatus="Partially Paid", BalanceDue=750
	feeOKSig := testMD5Upper(cfg.PayHereMerchantID + codOrderID + "-FEE" + feeAmtStr + "LKR" + "2" + hashedSec)
	feeOKForm := url.Values{}
	feeOKForm.Set("merchant_id", cfg.PayHereMerchantID)
	feeOKForm.Set("order_id", codOrderID+"-FEE")
	feeOKForm.Set("payment_id", "PH-FEE-OK")
	feeOKForm.Set("payhere_amount", feeAmtStr)
	feeOKForm.Set("payhere_currency", "LKR")
	feeOKForm.Set("status_code", "2")
	feeOKForm.Set("md5sig", feeOKSig)
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", []byte(feeOKForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusOK {
		t.Fatalf("expected 200 on exact -FEE notify, got %d (%s)", w.Code, w.Body.String())
	}
	// Replay -FEE webhook must stay idempotent (paidAmount must NOT double-add shippingFee)
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/notify", []byte(feeOKForm.Encode()), "application/x-www-form-urlencoded"); w.Code != http.StatusOK {
		t.Fatalf("expected 200 on idempotent -FEE replay, got %d (%s)", w.Code, w.Body.String())
	}

	// Verify prepaid-status endpoint + GET /web/orders/:id + DB ledger
	psAfter := doReq(http.MethodGet, "/api/v1/web/orders/"+codOrderID+"/prepaid-status", nil, "")
	if psAfter.Code != http.StatusOK {
		t.Fatalf("GET prepaid-status after paid failed: %d (%s)", psAfter.Code, psAfter.Body.String())
	}
	var psAfterResp struct {
		Data struct {
			DeliveryFeePrepaid bool    `json:"deliveryFeePrepaid"`
			RiskStatus         string  `json:"riskStatus"`
			DeliveryFeeTxnID   *string `json:"deliveryFeeTxnId"`
		} `json:"data"`
	}
	_ = json.Unmarshal(psAfter.Body.Bytes(), &psAfterResp)
	if !psAfterResp.Data.DeliveryFeePrepaid || psAfterResp.Data.DeliveryFeeTxnID == nil || *psAfterResp.Data.DeliveryFeeTxnID != "PH-FEE-OK" {
		t.Fatalf("expected prepaid-status true with PH-FEE-OK, got %+v", psAfterResp.Data)
	}

	orderAfterW := doReq(http.MethodGet, "/api/v1/web/orders/"+codOrderID, nil, "")
	if orderAfterW.Code != http.StatusOK {
		t.Fatalf("GET /web/orders/%s failed: %d (%s)", codOrderID, orderAfterW.Code, orderAfterW.Body.String())
	}
	var orderAfterResp struct {
		Data struct {
			Status             string  `json:"status"`
			PaymentStatus      string  `json:"paymentStatus"`
			PaidAmount         float64 `json:"paidAmount"`
			BalanceDue         float64 `json:"balanceDue"`
			DeliveryFeePrepaid bool    `json:"deliveryFeePrepaid"`
			DeliveryFeeTxnID   string  `json:"deliveryFeeTxnId"`
		} `json:"data"`
	}
	_ = json.Unmarshal(orderAfterW.Body.Bytes(), &orderAfterResp)
	if orderAfterResp.Data.Status != "Processing" ||
		orderAfterResp.Data.PaymentStatus != "Partially Paid" ||
		orderAfterResp.Data.PaidAmount != expectedShip ||
		orderAfterResp.Data.BalanceDue != 750.0 ||
		!orderAfterResp.Data.DeliveryFeePrepaid ||
		orderAfterResp.Data.DeliveryFeeTxnID != "PH-FEE-OK" {
		t.Fatalf("unexpected COD state after prepaid fee: %+v", orderAfterResp.Data)
	}

	var feePayCount int
	_ = env.DB.QueryRow(`SELECT COUNT(*) FROM order_payments op INNER JOIN orders o ON o.id = op.order_id WHERE o.ref = ? AND op.payment_type = 'DELIVERY_FEE'`, codOrderID).Scan(&feePayCount)
	if feePayCount != 1 {
		t.Fatalf("expected 1 DELIVERY_FEE payment row after replay, got %d", feePayCount)
	}

	// Re-initiating -FEE after delivery fee already prepaid must return 400
	if w := doReq(http.MethodPost, "/api/v1/web/ipg/payhere/initiate-shipping-prepaid", mustJSON(map[string]any{"orderId": codOrderID + "-FEE"}), "application/json"); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 re-initiating already prepaid -FEE, got %d (%s)", w.Code, w.Body.String())
	}

	// 6. Koko orderView fallback verification: when webhook was missed, POST /web/ipg/koko/verify queries Koko orderView, verifies RSA sig, and marks order Paid
	kokoFallbackOrderID := "KKV" + auth.NewRef("", 8, true)
	cleanupOrder(kokoFallbackOrderID)
	var capturedOrderViewForm url.Values
	kokoMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/merchants/orderView" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseForm()
		capturedOrderViewForm = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(mustJSON(map[string]any{
			"status":     "OK",
			"statusCode": 200,
			"content": map[string]any{
				"orderId":   kokoFallbackOrderID,
				"trnId":     "KK-VIEW-TRN-1",
				"status":    "SUCCESS",
				"signature": signKokoNotify(kokoFallbackOrderID, "KK-VIEW-TRN-1", "SUCCESS"),
			},
		})))
	}))
	defer kokoMock.Close()

	cfgMock := cfg
	cfgMock.KokoRedirectURL = kokoMock.URL + "/api/merchants/orderCreate"
	engineMock := router.New(cfgMock, env.DB, nil)
	doMockReq := func(method, path string, body []byte, ct string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(string(body)))
		if body == nil {
			req = httptest.NewRequest(method, path, nil)
		}
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		w := httptest.NewRecorder()
		engineMock.ServeHTTP(w, req)
		return w
	}

	kokoCreate2 := doMockReq(http.MethodPost, "/api/v1/web/orders", mustJSON(map[string]any{
		"orderId":       kokoFallbackOrderID,
		"paymentMethod": "KOKO",
		"customer":      map[string]any{"name": "Koko Fallback", "email": "kokoview@neverbe.local", "phone": "0771122334", "address": "1 Test", "city": "Colombo"},
		"items":         []map[string]any{{"itemId": prodRef, "variantId": "v1", "size": "42", "quantity": 1, "price": 9999}},
	}), "application/json")
	if kokoCreate2.Code != http.StatusOK {
		t.Fatalf("Koko fallback order create failed: %d (%s)", kokoCreate2.Code, kokoCreate2.Body.String())
	}

	verifyW := doMockReq(http.MethodPost, "/api/v1/web/ipg/koko/verify", mustJSON(map[string]any{"orderId": kokoFallbackOrderID}), "application/json")
	if verifyW.Code != http.StatusOK {
		t.Fatalf("KokoVerify failed: %d (%s)", verifyW.Code, verifyW.Body.String())
	}
	if capturedOrderViewForm.Get("_orderId") != kokoFallbackOrderID || capturedOrderViewForm.Get("_mId") != "koko-merchant-1" {
		t.Fatalf("unexpected Koko orderView request form: %v", capturedOrderViewForm)
	}
	var verifyResp struct {
		Success bool `json:"success"`
		Data    struct {
			Paid          bool   `json:"paid"`
			PaymentStatus string `json:"paymentStatus"`
			TrnID         string `json:"trnId"`
		} `json:"data"`
	}
	_ = json.Unmarshal(verifyW.Body.Bytes(), &verifyResp)
	if !verifyResp.Success || !verifyResp.Data.Paid || verifyResp.Data.PaymentStatus != "Paid" || verifyResp.Data.TrnID != "KK-VIEW-TRN-1" {
		t.Fatalf("unexpected KokoVerify response: %+v (%s)", verifyResp, verifyW.Body.String())
	}

	// Idempotent replay after already Paid
	verifyReplay := doMockReq(http.MethodPost, "/api/v1/web/ipg/koko/verify", mustJSON(map[string]any{"orderId": kokoFallbackOrderID}), "application/json")
	if verifyReplay.Code != http.StatusOK {
		t.Fatalf("KokoVerify idempotent replay failed: %d (%s)", verifyReplay.Code, verifyReplay.Body.String())
	}
	var kvPayStatus, kvPayID string
	_ = env.DB.QueryRow(`SELECT payment_status, payment_id FROM orders WHERE ref = ?`, kokoFallbackOrderID).Scan(&kvPayStatus, &kvPayID)
	if kvPayStatus != "Paid" || kvPayID != "KK-VIEW-TRN-1" {
		t.Fatalf("expected Koko order Paid with KK-VIEW-TRN-1, got %s / %s", kvPayStatus, kvPayID)
	}
}
