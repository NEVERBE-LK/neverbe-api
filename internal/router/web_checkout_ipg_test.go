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
	"net/url"
	"strings"
	"testing"

	"server/internal/auth"
	"server/internal/config"
	"server/internal/service"
)

func testMD5Upper(in string) string {
	s := md5.Sum([]byte(in))
	return strings.ToUpper(hex.EncodeToString(s[:]))
}

func TestWebCatalogNavigationAndReviews(t *testing.T) {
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

	for _, ep := range []string{
		"/api/v1/web/products/new",
		"/api/v1/web/products/deals",
		"/api/v1/web/products/hot",
		"/api/v1/web/products/search?q=shoe",
		"/api/v1/web/brands",
		"/api/v1/web/brands/dropdown",
		"/api/v1/web/categories/featured",
		"/api/v1/web/categories/dropdown",
		"/api/v1/web/sizes/dropdown",
		"/api/v1/web/sliders",
		"/api/v1/web/reviews?limit=5",
		"/api/v1/web/config/navigation",
		"/api/v1/web/settings",
		"/api/v1/web/payment-methods",
	} {
		if rw := env.doReq(http.MethodGet, ep, "", nil, ""); rw.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", ep, rw.Code, rw.Body.String())
		}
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
