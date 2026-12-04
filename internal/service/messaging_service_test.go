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
