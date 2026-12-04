package auth

import (
	"errors"
	"testing"
	"time"
)

func TestSignAndParseToken(t *testing.T) {
	now := time.Unix(1700000000, 0)
	secret := "test-secret"
	tok, err := SignToken(Claims{
		UserID:      7,
		UserRef:     "u-123",
		Email:       "staff@neverbe.lk",
		Username:    "Kasun",
		Role:        "admin",
		Permissions: []string{"access_pos", "view_orders"},
	}, secret, time.Hour, now)
	if err != nil {
		t.Fatalf("SignToken error: %v", err)
	}

	parsed, err := ParseToken(tok, secret, now.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("ParseToken error: %v", err)
	}
	if parsed.UserID != 7 || parsed.UserRef != "u-123" || parsed.SessionID == "" || parsed.Role != "admin" || len(parsed.Permissions) != 2 {
		t.Fatalf("unexpected claims: %+v", parsed)
	}

	if _, err := ParseToken(tok+"x", secret, now.Add(time.Minute)); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for tampered token, got %v", err)
	}

	if _, err := ParseToken(tok, secret, now.Add(2*time.Hour)); !errors.Is(err, ErrExpiredToken) {
		t.Fatalf("expected ErrExpiredToken after expiry, got %v", err)
	}
}
