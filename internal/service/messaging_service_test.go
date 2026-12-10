package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"server/internal/auth"
	"server/internal/config"
	"server/internal/domain"
	"server/internal/repository"
)

func TestSendSMSChecksHeadersAndBodyErrors(t *testing.T) {
	t.Run("sends X-API-VERSION v1 and fails on HTTP 200 Err body", func(t *testing.T) {
		var gotVersion, gotAuth, gotAccept string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotVersion = r.Header.Get("X-API-VERSION")
			gotAuth = r.Header.Get("Authorization")
			gotAccept = r.Header.Get("Accept")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("Err:WrongDestinationDN"))
		}))
		defer srv.Close()

		msg := NewMessagingService(config.Config{TextAPIKey: "test-key"}, nil)
		msg.smsEndpoint = srv.URL

		err := msg.SendSMS(context.Background(), "94742733003", "Your verification code is 123456.")
		if err == nil || !strings.Contains(err.Error(), "Err:WrongDestinationDN") {
			t.Fatalf("expected Err:WrongDestinationDN error, got %v", err)
		}
		if gotVersion != "v1" {
			t.Fatalf("expected X-API-VERSION=v1 header, got %q", gotVersion)
		}
		if gotAuth != "Basic test-key" {
			t.Fatalf("expected Basic auth header, got %q", gotAuth)
		}
		if gotAccept != "*/*" {
			t.Fatalf("expected Accept=*/* header, got %q", gotAccept)
		}
	})

	t.Run("accepts HTTP 200 OK body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK:1-MSG_GSM-36 Uploaded_Successfully"))
		}))
		defer srv.Close()

		msg := NewMessagingService(config.Config{TextAPIKey: "test-key"}, nil)
		msg.smsEndpoint = srv.URL

		if err := msg.SendSMS(context.Background(), "94742733003", "Your verification code is 123456."); err != nil {
			t.Fatalf("expected nil error on OK response, got %v", err)
		}
	})
}

func TestIssueOTPAllowsResendAfterCooldownEvenBeforeExpiry(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	phone := "94740009999"
	_, _ = db.Exec(`DELETE FROM otp_verifications WHERE phone = ?`, phone)
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM otp_verifications WHERE phone = ?`, phone)
	})

	repo := repository.NewSettingsRepository(db)
	msg := NewMessagingService(config.Config{}, repo)
	ctx := context.Background()

	code1, err := msg.IssueOTP(ctx, phone, "", "COD", 5*time.Minute)
	if err != nil {
		t.Fatalf("initial IssueOTP failed: %v", err)
	}

	// Resend within 60s must be blocked
	if _, err := msg.IssueOTP(ctx, phone, "", "COD", 5*time.Minute); err == nil {
		t.Fatalf("expected immediate resend within 60s to fail")
	}

	// Simulate 65 seconds elapsed while OTP still has ~4 minutes left before expiry
	if _, err := db.Exec(`UPDATE otp_verifications SET created_at = DATE_SUB(created_at, INTERVAL 65 SECOND) WHERE phone = ?`, phone); err != nil {
		t.Fatalf("backdate created_at failed: %v", err)
	}

	code2, err := msg.IssueOTP(ctx, phone, "", "COD", 5*time.Minute)
	if err != nil {
		t.Fatalf("expected resend after 60s cooldown to succeed even before 5m expiry, got: %v", err)
	}
	if code2 == "" {
		t.Fatalf("expected non-empty resent OTP code")
	}

	// Latest code (code2) must verify cleanly
	if err := msg.VerifyStoredOTP(ctx, phone, code2, false); err != nil {
		t.Fatalf("expected verifying latest resent code (%s, first=%s) to succeed, got %v", code2, code1, err)
	}
}

func assertEnglishOnly(t *testing.T, label, text string) {
	t.Helper()
	if strings.Contains(text, "{{") || strings.Contains(text, "}}") {
		t.Fatalf("%s contains unresolved template placeholder: %s", label, text)
	}
	for _, r := range text {
		if (r >= 0x0D80 && r <= 0x0DFF) || (r >= 0x0B80 && r <= 0x0BFF) {
			t.Fatalf("%s must be English-only, found non-Latin script char %q in: %s", label, r, text)
		}
	}
}

func TestCentralizedEnglishSMSBuilders(t *testing.T) {
	order := domain.Order{
		OrderID:        "261204663854",
		Total:          1175.00,
		Courier:        "Domex",
		TrackingNumber: "DMX998877",
		Customer: &domain.Customer{
			Name:  "Nadun Malwenna",
			Phone: "0771234567",
		},
	}

	confirmSMS := BuildOrderConfirmationSMS(order)
	assertEnglishOnly(t, "confirmSMS", confirmSMS)
	if !strings.Contains(confirmSMS, "Nadun Malwenna") || !strings.Contains(confirmSMS, "#261204663854") || !strings.Contains(confirmSMS, "LKR 1175.00") {
		t.Fatalf("unexpected confirmSMS: %s", confirmSMS)
	}

	cancelSMS := BuildOrderStatusSMS(order, "CANCELLED")
	assertEnglishOnly(t, "cancelSMS", cancelSMS)
	if !strings.Contains(cancelSMS, "Hi Nadun,") || !strings.Contains(cancelSMS, "cancelled") || !strings.Contains(cancelSMS, "#261204663854") {
		t.Fatalf("unexpected cancelSMS: %s", cancelSMS)
	}

	completedSMS := BuildOrderStatusSMS(order, "COMPLETED")
	assertEnglishOnly(t, "completedSMS", completedSMS)
	if !strings.Contains(completedSMS, "Domex Tracking: DMX998877") {
		t.Fatalf("expected courier & tracking in completedSMS, got: %s", completedSMS)
	}

	emptyCustSMS := BuildOrderStatusSMS(domain.Order{OrderID: "123"}, "PROCESSING")
	assertEnglishOnly(t, "emptyCustSMS", emptyCustSMS)
	if !strings.Contains(emptyCustSMS, "Hi Customer,") {
		t.Fatalf("expected Customer fallback when customer is nil, got: %s", emptyCustSMS)
	}

	ebillSMS := BuildEBillSMS(order, "https://neverbe.lk/ebill/261204663854")
	assertEnglishOnly(t, "ebillSMS", ebillSMS)
	if !strings.Contains(ebillSMS, "https://neverbe.lk/ebill/261204663854") {
		t.Fatalf("unexpected ebillSMS: %s", ebillSMS)
	}

	wwwMsg := NewMessagingService(config.Config{WebBaseURL: "https://www.neverbe.lk"}, nil)
	if got := wwwMsg.ebillURL("261208156716"); got != "https://neverbe.lk/ebill/261208156716" {
		t.Fatalf("expected canonical apex ebillURL, got %s", got)
	}
	var nilMsg *MessagingService
	if got := nilMsg.ebillURL("261208156716"); got != "https://neverbe.lk/ebill/261208156716" {
		t.Fatalf("expected nil receiver fallback ebillURL, got %s", got)
	}
}

func TestCentralizedEnglishEmailRenderers(t *testing.T) {
	msg := NewMessagingService(config.Config{WebBaseURL: "https://neverbe.lk"}, nil)

	order := domain.Order{
		OrderID:        "261204663854",
		Total:          1175.00,
		ShippingFee:    425.00,
		Discount:       250.00,
		PaymentMethod:  "Cash on Delivery",
		PaymentStatus:  "Pending",
		Courier:        "Domex",
		TrackingNumber: "DMX123456",
		Customer: &domain.Customer{
			Name:            "Nadun <Test> Malwenna",
			Email:           "test@neverbe.lk",
			ShippingAddress: "330/4/10 New Kandy Road",
			ShippingCity:    "Delgoda",
			ShippingPhone:   "0771234567",
		},
		Items: []domain.OrderItem{
			{
				Name:        "Nike Vomero 18",
				VariantName: "Triple Black",
				Size:        "42",
				Quantity:    1,
				Price:       1000.00,
				Thumbnail:   "https://storage.neverbe.lk/shoe.jpg",
			},
		},
	}

	subj, html, err := msg.RenderOrderConfirmationEmail(order)
	if err != nil {
		t.Fatalf("RenderOrderConfirmationEmail error: %v", err)
	}
	assertEnglishOnly(t, "OrderConfirmationEmail", html)
	for _, want := range []string{
		"Got it. Order #261204663854",
		"Nadun &lt;Test&gt; Malwenna",
		"Nike Vomero 18",
		"Triple Black",
		"Size:</span> 42",
		"Qty:</span> 1",
		"LKR 1000.00",
		"LKR 425.00",
		"-LKR 250.00",
		"LKR 1175.00",
		"330/4/10 New Kandy Road",
		"Delgoda",
		"0771234567",
		"background-color:#0e331c",
		"https://neverbe.lk/mail-logo.png",
		"alt=\"neverbe.\"",
		"https://neverbe.lk/ebill/261204663854",
	} {
		target := html
		if want == subj {
			target = subj
		}
		if !strings.Contains(target, want) {
			t.Fatalf("OrderConfirmationEmail missing %q", want)
		}
	}

	// Cancelled status email: red badge + non-empty message + contact link (never broken /orders/)
	cSubj, cHTML, err := msg.RenderOrderStatusEmail(order, "CANCELLED")
	if err != nil {
		t.Fatalf("RenderOrderStatusEmail CANCELLED error: %v", err)
	}
	assertEnglishOnly(t, "OrderStatusCancelledEmail", cHTML)
	if !strings.Contains(cSubj, "CANCELLED") {
		t.Fatalf("expected CANCELLED in subject, got %q", cSubj)
	}
	if !strings.Contains(cHTML, "#dc2626") || !strings.Contains(cHTML, "has been cancelled") || !strings.Contains(cHTML, "https://neverbe.lk/contact") || strings.Contains(cHTML, "/orders/") {
		t.Fatalf("cancelled email failed status color, message, or CTA checks")
	}

	// Completed status email: green badge + courier tracking + eBill link
	_, compHTML, err := msg.RenderOrderStatusEmail(order, "COMPLETED")
	if err != nil {
		t.Fatalf("RenderOrderStatusEmail COMPLETED error: %v", err)
	}
	assertEnglishOnly(t, "OrderStatusCompletedEmail", compHTML)
	if !strings.Contains(compHTML, "#16a34a") || !strings.Contains(compHTML, "DMX123456") || !strings.Contains(compHTML, "https://neverbe.lk/ebill/261204663854") {
		t.Fatalf("completed email failed status color, tracking, or eBill link checks")
	}

	// Password reset OTP email
	otpSubj, otpHTML, err := msg.RenderPasswordResetOTPEmail("654321")
	if err != nil {
		t.Fatalf("RenderPasswordResetOTPEmail error: %v", err)
	}
	assertEnglishOnly(t, "PasswordResetOTPEmail", otpHTML)
	if !strings.Contains(otpSubj, "Password Recovery") || !strings.Contains(otpHTML, "654321") {
		t.Fatalf("unexpected password reset email")
	}

	// Manual notification email escapes HTML payloads safely
	nSubj, nHTML, err := msg.RenderNotificationEmail("Order Note", "Hello <script>alert(1)</script>\n\nLine two")
	if err != nil {
		t.Fatalf("RenderNotificationEmail error: %v", err)
	}
	assertEnglishOnly(t, "NotificationEmail", nHTML)
	if nSubj != "Order Note" || strings.Contains(nHTML, "<script>") || !strings.Contains(nHTML, "&lt;script&gt;alert(1)&lt;/script&gt;") || !strings.Contains(nHTML, "Line two") {
		t.Fatalf("notification email escaping or formatting failed")
	}
}

func TestNotificationDeduplicationAcrossConcurrentSends(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var smsCalls, emailCalls atomic.Int32
	var smsFail atomic.Bool

	smsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		smsCalls.Add(1)
		if smsFail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("Err:TemporaryFailure"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK:1-MSG_GSM-36 Uploaded_Successfully"))
	}))
	defer smsSrv.Close()

	emailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		emailCalls.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer emailSrv.Close()

	encKey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	orderRef := auth.NewRef("ded", 9, false)
	cleanup := func() {
		_, _ = db.Exec(`DELETE FROM notifications_sent WHERE order_ref = ?`, orderRef)
		_, _ = db.Exec(`DELETE FROM erp_notifications WHERE JSON_UNQUOTE(JSON_EXTRACT(metadata, '$.orderId')) = ?`, orderRef)
		_, _ = db.Exec(`DELETE FROM orders WHERE ref = ?`, orderRef)
	}
	cleanup()
	t.Cleanup(cleanup)

	// Seed with a historical timestamp so parallel router report tests for "today" never see this fixture order.
	_, err = db.Exec(
		`INSERT INTO orders (ref, payment_status, payment_method, payment_method_ref, total, status, source_from, customer_name, customer_email, customer_phone, created_at, updated_at)
		 VALUES (?, 'Pending', 'COD', 'PM-001', 1175.00, 'Processing', 'Website', 'Nadun Test', ?, ?, '2020-01-15 00:00:00.000', '2020-01-15 00:00:00.000')`,
		orderRef,
		auth.EncryptOrderText("dedupe-test@neverbe.lk", encKey, orderRef),
		auth.EncryptOrderText("0771234567", encKey, orderRef),
	)
	if err != nil {
		t.Fatalf("seed test order failed: %v", err)
	}

	orderRepo := repository.NewOrderRepository(db, encKey)
	catalogRepo := repository.NewCatalogRepository(db)
	invRepo := repository.NewInventoryRepository(db)
	settingsRepo := repository.NewSettingsRepository(db)
	notifRepo := repository.NewNotificationRepository(db)
	cfg := config.Config{
		MailtrapAPIKey: "test-mailtrap-key",
		MailFrom:       "no-reply@neverbe.lk",
		MailFromName:   "NEVERBE",
		TextAPIKey:     "test-text-key",
		WebBaseURL:     "https://neverbe.lk",
	}
	msg := NewMessagingService(cfg, settingsRepo)
	msg.smsEndpoint = smsSrv.URL
	msg.emailEndpoint = emailSrv.URL

	checkoutSvc := NewWebCheckoutService(cfg, orderRepo, catalogRepo, settingsRepo, notifRepo, nil, msg, nil)
	orderSvc := NewOrderService(orderRepo, settingsRepo, notifRepo, msg)
	posSvc := NewPOSService(orderRepo, invRepo, catalogRepo, settingsRepo, notifRepo, msg, nil)

	// 1. Concurrent order confirmation calls (e.g. AddWebOrder + TriggerCODNotifications race) -> 1 SMS + 1 Email
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			checkoutSvc.SendOrderConfirmation(orderRef)
		}()
	}
	wg.Wait()
	if smsCalls.Load() != 1 || emailCalls.Load() != 1 {
		t.Fatalf("expected 1 confirmation SMS and 1 email across concurrent callers, got sms=%d email=%d", smsCalls.Load(), emailCalls.Load())
	}

	// Sequential replay via TriggerCODNotifications must also be a no-op
	if _, err := checkoutSvc.TriggerCODNotifications(context.Background(), orderRef, ""); err != nil {
		t.Fatalf("TriggerCODNotifications error: %v", err)
	}
	if smsCalls.Load() != 1 || emailCalls.Load() != 1 {
		t.Fatalf("expected no additional confirmation sends on TriggerCODNotifications replay, got sms=%d email=%d", smsCalls.Load(), emailCalls.Load())
	}

	// 2. Concurrent identical status notifications -> 1 SMS + 1 Email per distinct status/message
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			orderSvc.dispatchOrderStatusNotification(orderRef, "CANCELLED")
		}()
	}
	wg.Wait()
	if smsCalls.Load() != 2 || emailCalls.Load() != 2 {
		t.Fatalf("expected +1 CANCELLED status SMS and +1 email, got total sms=%d email=%d", smsCalls.Load(), emailCalls.Load())
	}

	// Different status message ("COMPLETED") must still send once
	orderSvc.dispatchOrderStatusNotification(orderRef, "COMPLETED")
	if smsCalls.Load() != 3 || emailCalls.Load() != 3 {
		t.Fatalf("expected +1 COMPLETED status SMS and +1 email, got total sms=%d email=%d", smsCalls.Load(), emailCalls.Load())
	}

	// 3. Duplicate IPG webhooks must not duplicate confirmation sends or ERP bell alerts
	for i := 0; i < 3; i++ {
		if err := checkoutSvc.HandlePaymentSuccess(context.Background(), orderRef, "PAY-123", "Paid"); err != nil {
			t.Fatalf("HandlePaymentSuccess attempt %d failed: %v", i, err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	var erpAlertCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM erp_notifications WHERE JSON_UNQUOTE(JSON_EXTRACT(metadata, '$.orderId')) = ?`, orderRef).Scan(&erpAlertCount); err != nil {
		t.Fatalf("count erp_notifications failed: %v", err)
	}
	if erpAlertCount != 1 {
		t.Fatalf("expected exactly 1 ERP notification across repeated IPG webhooks, got %d", erpAlertCount)
	}
	if smsCalls.Load() != 3 || emailCalls.Load() != 3 {
		t.Fatalf("expected IPG confirmation not to duplicate already-confirmed order, got sms=%d email=%d", smsCalls.Load(), emailCalls.Load())
	}

	// 4. Failed send releases dedupe claim so legitimate retry succeeds, then blocks duplicates
	smsFail.Store(true)
	if err := posSvc.SendEBillSMS(context.Background(), orderRef, "0771234567"); err == nil {
		t.Fatalf("expected first SendEBillSMS to fail when gateway returns 500")
	}
	smsFail.Store(false)
	if err := posSvc.SendEBillSMS(context.Background(), orderRef, "0771234567"); err != nil {
		t.Fatalf("expected retry after FAILED claim to succeed, got: %v", err)
	}
	if err := posSvc.SendEBillSMS(context.Background(), orderRef, "0771234567"); err == nil {
		t.Fatalf("expected second successful SendEBillSMS to be blocked as duplicate")
	}
	if smsCalls.Load() != 5 { // 3 prior + 1 failed attempt + 1 successful retry
		t.Fatalf("expected 5 total SMS calls (including 1 failed retryable attempt), got %d", smsCalls.Load())
	}

	// 5. Duplicate manual notifications for same order & content are blocked
	if err := checkoutSvc.SendManualNotification(context.Background(), orderRef, "sms", "Parcel dispatched today", "", ""); err != nil {
		t.Fatalf("initial manual sms failed: %v", err)
	}
	if err := checkoutSvc.SendManualNotification(context.Background(), orderRef, "sms", "Parcel dispatched today", "", ""); err == nil {
		t.Fatalf("expected duplicate manual sms to be rejected")
	}
	if smsCalls.Load() != 6 {
		t.Fatalf("expected 6 total SMS calls, got %d", smsCalls.Load())
	}
}

func TestLifecycleMessagingBuildersAndRenderers(t *testing.T) {
	msg := NewMessagingService(config.Config{WebBaseURL: "https://neverbe.lk"}, nil)
	order := domain.Order{
		OrderID:        "ORD-1001",
		Courier:        "Domex",
		TrackingNumber: "DMX778899",
		Total:          8500,
		PaidAmount:     8500,
		RefundedAmount: 0,
		CancelReason:   "Customer requested cancellation",
		Customer: &domain.Customer{
			Name:  "Kasun Perera",
			Email: "kasun@example.com",
			Phone: "0771234567",
		},
	}

	statuses := []string{"PROCESSING", "SHIPPED", "DELIVERED", "COMPLETED", "CANCELLED", "REFUSED (RTO)", "RETURNED"}
	for _, st := range statuses {
		sms := BuildOrderStatusSMS(order, st)
		if sms == "" || !strings.Contains(sms, "ORD-1001") {
			t.Fatalf("status %s SMS invalid: %q", st, sms)
		}
		if st == "SHIPPED" && (!strings.Contains(sms, "Domex") || !strings.Contains(sms, "DMX778899")) {
			t.Fatalf("SHIPPED SMS missing courier/tracking: %q", sms)
		}
		if st == "DELIVERED" {
			if !strings.Contains(sms, DefaultReviewURL) || !strings.Contains(sms, "Review us on Google:") {
				t.Fatalf("DELIVERED SMS missing Google review link: %q", sms)
			}
			if len(sms) > 160 {
				t.Fatalf("DELIVERED SMS exceeded 160 chars (%d): %q", len(sms), sms)
			}
		}
		if st == "CANCELLED" && !strings.Contains(sms, "refund") {
			t.Fatalf("paid CANCELLED SMS should mention refund: %q", sms)
		}
		subj, html, err := msg.RenderOrderStatusEmail(order, st)
		if err != nil {
			t.Fatalf("RenderOrderStatusEmail(%s) failed: %v", st, err)
		}
		if subj == "" || !strings.Contains(html, "ORD-1001") {
			t.Fatalf("RenderOrderStatusEmail(%s) missing order ref in html", st)
		}
	}

	// Unpaid cancelled order SMS should not mention refund
	unpaidOrder := order
	unpaidOrder.PaidAmount = 0
	unpaidCancelSMS := BuildOrderStatusSMS(unpaidOrder, "CANCELLED")
	if strings.Contains(unpaidCancelSMS, "refund") {
		t.Fatalf("unpaid CANCELLED SMS should not mention refund: %q", unpaidCancelSMS)
	}

	// Credit Note SMS & Email (BANK_TRANSFER & STORE_CREDIT)
	bankCN := domain.CreditNote{
		ID:           "CRN00001",
		OrderID:      "ORD-1001",
		Amount:       3500,
		RefundMethod: domain.RefundMethodBankTransfer,
		ReferenceNo:  "BNK-99",
		Reason:       "Size mismatch",
	}
	bankSMS := BuildCreditNoteSMS(order, bankCN)
	if !strings.Contains(bankSMS, "CRN00001") || !strings.Contains(bankSMS, "Bank Transfer") {
		t.Fatalf("bank CN SMS invalid: %q", bankSMS)
	}
	cnSubj, cnHTML, err := msg.RenderCreditNoteEmail(order, bankCN)
	if err != nil || !strings.Contains(cnSubj, "CRN00001") || !strings.Contains(cnHTML, "Bank Transfer") {
		t.Fatalf("RenderCreditNoteEmail bank failed: subj=%q err=%v", cnSubj, err)
	}

	storeCN := domain.CreditNote{
		ID:           "CRN00002",
		OrderID:      "ORD-1001",
		Amount:       1500,
		RefundMethod: domain.RefundMethodStoreCredit,
	}
	storeSMS := BuildCreditNoteSMS(order, storeCN)
	if !strings.Contains(storeSMS, "Store Credit CRN00002") {
		t.Fatalf("store credit CN SMS invalid: %q", storeSMS)
	}
	scSubj, scHTML, err := msg.RenderCreditNoteEmail(order, storeCN)
	if err != nil || !strings.Contains(scSubj, "CRN00002") || !strings.Contains(scHTML, "Store Credit") {
		t.Fatalf("RenderCreditNoteEmail store credit failed: subj=%q err=%v", scSubj, err)
	}

	// Exchange SMS & Email (positive top-up and negative credit)
	posEx := domain.ExchangeRecord{
		ID:               "EXG00001",
		OriginalOrderID:  "ORD-1001",
		ReturnTotal:      4000,
		ReplacementTotal: 5500,
		PriceDifference:  1500,
		ReturnedItems:    []domain.ExchangeItem{{Name: "Sneaker A", Size: "42", Quantity: 1}},
		ReplacementItems: []domain.ExchangeItem{{Name: "Sneaker B", Size: "43", Quantity: 1}},
	}
	posSMS := BuildExchangeSMS(order, posEx, nil, "https://neverbe.lk/ebill/ORD-1001")
	if !strings.Contains(posSMS, "EXG00001") || !strings.Contains(posSMS, "Balance paid: LKR 1500.00") {
		t.Fatalf("positive exchange SMS invalid: %q", posSMS)
	}
	exSubj, exHTML, err := msg.RenderExchangeEmail(order, posEx, nil)
	if err != nil || !strings.Contains(exSubj, "EXG00001") || !strings.Contains(exHTML, "Additional Balance Paid") {
		t.Fatalf("RenderExchangeEmail positive failed: subj=%q err=%v", exSubj, err)
	}

	negEx := domain.ExchangeRecord{
		ID:               "EXG00002",
		OriginalOrderID:  "ORD-1001",
		ReturnTotal:      5000,
		ReplacementTotal: 3500,
		PriceDifference:  -1500,
		ReturnedItems:    []domain.ExchangeItem{{Name: "Sneaker B", Size: "43", Quantity: 1}},
		ReplacementItems: []domain.ExchangeItem{{Name: "Sneaker A", Size: "42", Quantity: 1}},
	}
	negSMS := BuildExchangeSMS(order, negEx, &storeCN, "https://neverbe.lk/ebill/ORD-1001")
	if !strings.Contains(negSMS, "EXG00002") || !strings.Contains(negSMS, "CRN00002") {
		t.Fatalf("negative exchange SMS invalid: %q", negSMS)
	}
	negSubj, negHTML, err := msg.RenderExchangeEmail(order, negEx, &storeCN)
	if err != nil || !strings.Contains(negSubj, "EXG00002") || !strings.Contains(negHTML, "CRN00002") {
		t.Fatalf("RenderExchangeEmail negative failed: subj=%q err=%v", negSubj, err)
	}
}

func TestDeliverOrderAutoCompleteDispatchesDeliveredReviewSMS(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var mu sync.Mutex
	var capturedTexts []string
	smsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(raw, &payload)
		mu.Lock()
		capturedTexts = append(capturedTexts, payload.Text)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK:1-MSG_GSM-36 Uploaded_Successfully"))
	}))
	defer smsSrv.Close()

	emailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer emailSrv.Close()

	encKey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	orderRef := auth.NewRef("rev", 9, false)
	cleanup := func() {
		_, _ = db.Exec(`DELETE FROM notifications_sent WHERE order_ref = ?`, orderRef)
		_, _ = db.Exec(`DELETE FROM order_payments WHERE order_id IN (SELECT id FROM orders WHERE ref = ?)`, orderRef)
		_, _ = db.Exec(`DELETE FROM orders WHERE ref = ?`, orderRef)
	}
	cleanup()
	t.Cleanup(cleanup)

	_, err = db.Exec(
		`INSERT INTO orders (ref, payment_status, payment_method, payment_method_ref, total, status, source_from, courier, tracking_number, customer_name, customer_email, customer_phone, created_at, updated_at)
		 VALUES (?, 'Pending', 'COD', 'PM-REV', 8500.00, 'Shipped', 'Website', 'Domex', 'DMX-REV-1', 'Saman Perera', ?, ?, '2020-01-15 00:00:00.000', '2020-01-15 00:00:00.000')`,
		orderRef,
		auth.EncryptOrderText("saman@example.com", encKey, orderRef),
		auth.EncryptOrderText("0771234567", encKey, orderRef),
	)
	if err != nil {
		t.Fatalf("seed shipped order failed: %v", err)
	}

	orderRepo := repository.NewOrderRepository(db, encKey)
	settingsRepo := repository.NewSettingsRepository(db)
	notifRepo := repository.NewNotificationRepository(db)
	cfg := config.Config{
		MailtrapAPIKey: "test-mailtrap-key",
		MailFrom:       "no-reply@neverbe.lk",
		MailFromName:   "NEVERBE",
		TextAPIKey:     "test-text-key",
		WebBaseURL:     "https://neverbe.lk",
	}
	msg := NewMessagingService(cfg, settingsRepo)
	msg.smsEndpoint = smsSrv.URL
	msg.emailEndpoint = emailSrv.URL
	orderSvc := NewOrderService(orderRepo, settingsRepo, notifRepo, msg)

	updated, err := orderSvc.DeliverOrder(context.Background(), orderRef, DeliverOrderInput{
		MarkPaid:           true,
		AutoCompleteIfPaid: true,
		SendNotification:   true,
	}, domain.OrderActor{UserID: 1, Ref: "admin-1", Name: "Admin", Role: "admin"})
	if err != nil {
		t.Fatalf("DeliverOrder failed: %v", err)
	}
	if updated.Status != domain.OrderStatusCompleted {
		t.Fatalf("expected Completed status with AutoCompleteIfPaid=true, got %s", updated.Status)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(capturedTexts)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(capturedTexts) != 1 {
		t.Fatalf("expected 1 review SMS dispatched on DeliverOrder, got %d (%v)", len(capturedTexts), capturedTexts)
	}
	if !strings.Contains(capturedTexts[0], DefaultReviewURL) || !strings.Contains(capturedTexts[0], "has been delivered! Loved your order?") {
		t.Fatalf("expected DELIVERED Google review SMS, got %q", capturedTexts[0])
	}
}
