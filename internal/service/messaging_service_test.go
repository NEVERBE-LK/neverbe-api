package service

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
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
	defer db.Close()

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
		"neverbe<span",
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
