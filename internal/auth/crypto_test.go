package auth

import "testing"

func TestOrderTextRoundTripAndPlaintextPassthrough(t *testing.T) {
	secret := "test-encryption-secret"
	orderRef := "261202177112"
	plain := "+94771234567"

	enc := EncryptOrderText(plain, secret, orderRef)
	if enc == plain || enc == "" {
		t.Fatalf("expected encrypted text, got %q", enc)
	}
	dec := DecryptOrderText(enc, secret, orderRef)
	if dec != plain {
		t.Fatalf("expected %q, got %q", plain, dec)
	}

	// Plaintext fallback returns original string
	if got := DecryptOrderText("0771234567", secret, orderRef); got != "0771234567" {
		t.Fatalf("expected plaintext passthrough, got %q", got)
	}
}

func TestOrderBlindIndexesAndNormalization(t *testing.T) {
	secret := "test-blind-index-secret-32-chars!"

	// Email normalization: Gmail dots, +tag, case, googlemail fold all map identically
	h1 := OrderEmailBlindIndex(" Amal.Perera+promo1@GoogleMail.com ", secret)
	h2 := OrderEmailBlindIndex("amalperera@gmail.com", secret)
	if len(h1) != 64 || h1 != h2 {
		t.Fatalf("expected matching 64-char email blind indexes, got h1=%q h2=%q", h1, h2)
	}

	// Phone normalization: +94 / leading 0 / spaces collapse to identical last-9-digit blind index
	p1 := OrderPhoneBlindIndex("+94 77 123 4567", secret)
	p2 := OrderPhoneBlindIndex("077-123-4567", secret)
	if len(p1) != 64 || p1 != p2 {
		t.Fatalf("expected matching 64-char phone blind indexes, got p1=%q p2=%q", p1, p2)
	}

	// Empty value or missing secret never produces a digest
	if got := OrderEmailBlindIndex("   ", secret); got != "" {
		t.Fatalf("expected empty digest for blank email, got %q", got)
	}
	if got := OrderPhoneBlindIndex("0771234567", ""); got != "" {
		t.Fatalf("expected empty digest when secret missing, got %q", got)
	}

	// Domain separation prevents collision across kinds even on identical normalized string
	if OrderBlindIndex("email", "123456789", secret) == OrderBlindIndex("phone", "123456789", secret) {
		t.Fatalf("expected distinct blind indexes across domains")
	}
}
