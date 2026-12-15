package config

import (
	"slices"
	"strings"
	"testing"
)

func TestLoadProductionAllowedOrigins(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("ALLOWED_ORIGINS", "")

	cfg := Load()
	want := []string{
		"https://neverbe.lk",
		"https://www.neverbe.lk",
		"https://erp.neverbe.lk",
		"https://www.erp.neverbe.lk",
		"https://pos.neverbe.lk",
		"https://www.pos.neverbe.lk",
		"tauri://localhost",
		"http://tauri.localhost",
		"https://tauri.localhost",
	}
	if !slices.Equal(cfg.AllowedOrigins, want) {
		t.Fatalf("expected production origins %v, got %v", want, cfg.AllowedOrigins)
	}
}

func TestLoadTestingAllowedOriginsDefault(t *testing.T) {
	t.Setenv("APP_ENV", "testing")
	t.Setenv("ALLOWED_ORIGINS", "")

	cfg := Load()
	if !slices.Equal(cfg.AllowedOrigins, []string{"*"}) {
		t.Fatalf("expected wildcard in non-production, got %v", cfg.AllowedOrigins)
	}
}

func TestValidateProductionSecretsFailFast(t *testing.T) {
	validJWT := strings.Repeat("a", MinProductionSecretLength)
	validEnc := strings.Repeat("b", MinProductionSecretLength)
	validDSN := "user:pass@tcp(127.0.0.1:3306)/neverbe"

	cases := []struct {
		name      string
		cfg       Config
		wantError bool
		wantSub   string
	}{
		{
			name:      "non-production allows empty secrets",
			cfg:       Config{Env: "testing"},
			wantError: false,
		},
		{
			name:      "production rejects missing secrets and dsn",
			cfg:       Config{Env: "production"},
			wantError: true,
			wantSub:   "JWT_SECRET",
		},
		{
			name:      "production rejects short jwt secret",
			cfg:       Config{Env: "production", MySQLDSN: validDSN, JWTSecret: "too-short", EncryptionKey: validEnc},
			wantError: true,
			wantSub:   "JWT_SECRET must be at least",
		},
		{
			name:      "production rejects placeholder jwt secret",
			cfg:       Config{Env: "production", MySQLDSN: validDSN, JWTSecret: "CHANGE_THIS_JWT_SECRET_IN_PRODUCTION", EncryptionKey: validEnc},
			wantError: true,
			wantSub:   "placeholder",
		},
		{
			name:      "production rejects missing or short encryption key",
			cfg:       Config{Env: "production", MySQLDSN: validDSN, JWTSecret: validJWT, EncryptionKey: "short-enc"},
			wantError: true,
			wantSub:   "ENCRYPTION_KEY must be at least",
		},
		{
			name:      "production accepts strong secrets and dsn",
			cfg:       Config{Env: "production", MySQLDSN: validDSN, JWTSecret: validJWT, EncryptionKey: validEnc},
			wantError: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if tc.wantError {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if tc.wantSub != "" && !strings.Contains(err.Error(), tc.wantSub) {
					t.Fatalf("expected error containing %q, got %v", tc.wantSub, err)
				}
			} else if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

func TestNormalizeWebBaseURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "", want: "https://neverbe.lk"},
		{in: "https://neverbe.lk/", want: "https://neverbe.lk"},
		{in: "https://www.neverbe.lk", want: "https://neverbe.lk"},
		{in: "https://WWW.NEVERBE.LK/", want: "https://neverbe.lk"},
		{in: "neverbe.lk", want: "https://neverbe.lk"},
		{in: "https://neverbe.lk/neverbe.lk", want: "https://neverbe.lk"},
		{in: "http://localhost:3000/", want: "http://localhost:3000"},
	}
	for _, tc := range cases {
		if got := NormalizeWebBaseURL(tc.in); got != tc.want {
			t.Fatalf("NormalizeWebBaseURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
