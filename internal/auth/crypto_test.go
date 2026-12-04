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
