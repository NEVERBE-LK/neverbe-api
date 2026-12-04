package router_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"server/internal/auth"
)

func TestERPOrdersAndCustomerRiskHistory(t *testing.T) {
	env := newTestEnv(t)

	for _, ep := range []string{
		"/api/v1/erp/orders?page=1&size=5",
		"/api/v1/erp/orders/customer-risk-history?phone=0771234567",
	} {
		if w := env.authedGet(ep); w.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", ep, w.Code, w.Body.String())
		}
	}

	postRisk := env.authedJSON(http.MethodPost, "/api/v1/erp/orders/customer-risk-history", map[string]any{
		"phone":   "0771234567",
		"email":   "test@example.com",
		"address": "Colombo 03",
	})
	if postRisk.Code != http.StatusOK {
		t.Fatalf("POST customer-risk-history failed: %d (%s)", postRisk.Code, postRisk.Body.String())
	}
}

func TestMarketingCombosCouponsAndPromotions(t *testing.T) {
	env := newTestEnv(t)

	// ERP & Web reads
	for _, ep := range []string{
		"/api/v1/erp/master/combos?page=1&size=10",
		"/api/v1/erp/master/coupons?page=1&size=10",
		"/api/v1/erp/master/promotions?page=1&size=10",
		"/api/v1/erp/settings/ecom-web/promotions",
	} {
		if w := env.authedGet(ep); w.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", ep, w.Code, w.Body.String())
		}
	}
	for _, pubEp := range []string{"/api/v1/web/combos", "/api/v1/web/coupons", "/api/v1/web/promotions"} {
		if w := env.doReq(http.MethodGet, pubEp, "", nil, ""); w.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", pubEp, w.Code, w.Body.String())
		}
	}

	// Create Coupon -> GET /:id -> Validate (valid & minOrderAmount error) -> Delete
	code := "TST" + auth.NewRef("", 6, true)
	cCreate := env.authedMultipartData(http.MethodPost, "/api/v1/erp/master/coupons", map[string]any{
		"code":          code,
		"name":          "Test Discount",
		"discountType":  "PERCENTAGE",
		"discountValue": 10,
		"status":        "ACTIVE",
		"isActive":      true,
	})
	if cCreate.Code != http.StatusCreated {
		t.Fatalf("CreateCoupon failed: %d (%s)", cCreate.Code, cCreate.Body.String())
	}
	var created map[string]any
	_ = json.Unmarshal(cCreate.Body.Bytes(), &created)
	couponID, _ := created["id"].(string)
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM coupons WHERE ref = ?`, couponID)
	})

	if getW := env.authedGet("/api/v1/erp/master/coupons/" + couponID); getW.Code != http.StatusOK {
		t.Fatalf("GET /erp/master/coupons/%s failed: %d (%s)", couponID, getW.Code, getW.Body.String())
	}

	valOK := env.doReq(http.MethodPost, "/api/v1/web/coupons/validate", "", mustJSON(map[string]any{
		"code":      code,
		"cartTotal": 5000,
		"cartItems": []any{},
	}), "application/json")
	if valOK.Code != http.StatusOK {
		t.Fatalf("POST /web/coupons/validate failed: %d (%s)", valOK.Code, valOK.Body.String())
	}
	var valResp struct {
		Valid    bool    `json:"valid"`
		Discount float64 `json:"discount"`
	}
	_ = json.Unmarshal(valOK.Body.Bytes(), &valResp)
	if !valResp.Valid || valResp.Discount != 500 {
		t.Fatalf("expected valid=true discount=500, got %s", valOK.Body.String())
	}

	valBad := env.doReq(http.MethodPost, "/api/v1/web/coupons/validate", "", mustJSON(map[string]any{
		"code":      "NONEXISTENT-CODE-999",
		"cartTotal": 5000,
		"cartItems": []any{},
	}), "application/json")
	if valBad.Code != http.StatusOK {
		t.Fatalf("POST /web/coupons/validate bad code status=%d body=%s", valBad.Code, valBad.Body.String())
	}
	var badResp map[string]any
	_ = json.Unmarshal(valBad.Body.Bytes(), &badResp)
	if valid, _ := badResp["valid"].(bool); valid {
		t.Fatalf("expected valid=false for nonexistent coupon")
	}

	if delW := env.doReq(http.MethodDelete, "/api/v1/erp/master/coupons/"+couponID, env.AdminToken, nil, ""); delW.Code != http.StatusOK {
		t.Fatalf("DeleteCoupon failed: %d (%s)", delW.Code, delW.Body.String())
	}
}

func TestFinanceLedgersAndInvoicePaymentTx(t *testing.T) {
	env := newTestEnv(t)

	for _, ep := range []string{
		"/api/v1/erp/finance/dashboard",
		"/api/v1/erp/finance/bank-accounts",
		"/api/v1/erp/finance/bank-accounts?summary=true",
		"/api/v1/erp/finance/bank-accounts?dropdown=true",
		"/api/v1/erp/finance/expense-categories?dropdown=true",
		"/api/v1/erp/finance/payment-methods",
		"/api/v1/erp/finance/petty-cash?page=1&size=5",
		"/api/v1/erp/finance/supplier-invoices",
		"/api/v1/erp/finance/supplier-invoices?summary=true",
	} {
		if w := env.authedGet(ep); w.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", ep, w.Code, w.Body.String())
		}
	}

	// Create Bank Account + Supplier Invoice + Partial Payment -> Verify atomic balance deduction
	baW := env.authedJSON(http.MethodPost, "/api/v1/erp/finance/bank-accounts", map[string]any{
		"accountName":    "Router Test Bank",
		"bankName":       "Sampath Bank",
		"accountNumber":  "1000999888",
		"accountType":    "checking",
		"currentBalance": 50000,
		"currency":       "LKR",
		"status":         true,
	})
	if baW.Code != http.StatusCreated {
		t.Fatalf("CreateBankAccount failed: %d (%s)", baW.Code, baW.Body.String())
	}
	var createdBA map[string]any
	_ = json.Unmarshal(baW.Body.Bytes(), &createdBA)
	baID, _ := createdBA["id"].(string)
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM payment_records WHERE bank_account_ref = ?`, baID)
		_, _ = env.DB.Exec(`DELETE FROM bank_accounts WHERE ref = ?`, baID)
	})

	invW := env.authedJSON(http.MethodPost, "/api/v1/erp/finance/supplier-invoices", map[string]any{
		"invoiceNumber": "INV-" + auth.NewRef("", 6, true),
		"supplierId":    "sup-test",
		"supplierName":  "Test Supplier",
		"amount":        12000,
		"paidAmount":    0,
		"currency":      "LKR",
	})
	if invW.Code != http.StatusCreated {
		t.Fatalf("CreateSupplierInvoice failed: %d (%s)", invW.Code, invW.Body.String())
	}
	var createdInv map[string]any
	_ = json.Unmarshal(invW.Body.Bytes(), &createdInv)
	invID, _ := createdInv["id"].(string)
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM supplier_invoices WHERE ref = ?`, invID)
	})

	payW := env.authedJSON(http.MethodPost, "/api/v1/erp/finance/supplier-invoices/"+invID+"/payment", map[string]any{
		"amount":        4000,
		"bankAccountId": baID,
		"notes":         "Partial payment integration test",
	})
	if payW.Code != http.StatusOK {
		t.Fatalf("RecordInvoicePayment failed: %d (%s)", payW.Code, payW.Body.String())
	}

	var updatedBal float64
	if err := env.DB.QueryRow(`SELECT current_balance FROM bank_accounts WHERE ref = ?`, baID).Scan(&updatedBal); err != nil || updatedBal != 46000 {
		t.Fatalf("expected bank balance 46000 after 4000 payment, got %v (err=%v)", updatedBal, err)
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
