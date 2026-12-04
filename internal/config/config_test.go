package config

import (
	"slices"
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
