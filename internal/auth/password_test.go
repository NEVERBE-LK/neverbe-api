package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestHashAndVerifyBcryptPassword(t *testing.T) {
	hash, err := HashPassword("s3cr3t-pass!")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}

	ok, upgrade := VerifyPassword(hash, "s3cr3t-pass!")
	if !ok || upgrade {
		t.Fatalf("expected valid bcrypt match without upgrade, got ok=%v upgrade=%v", ok, upgrade)
	}

	ok, _ = VerifyPassword(hash, "wrong-password")
	if ok {
		t.Fatalf("expected wrong password to fail")
	}
}

func TestVerifyLegacySHA256AndFlagUpgrade(t *testing.T) {
	sum := sha256.Sum256([]byte("legacy-pass"))
	legacyHex := hex.EncodeToString(sum[:])

	ok, upgrade := VerifyPassword(legacyHex, "legacy-pass")
	if !ok || !upgrade {
		t.Fatalf("expected legacy SHA-256 match with needsUpgrade=true, got ok=%v upgrade=%v", ok, upgrade)
	}

	ok, upgrade = VerifyPassword(legacyHex, "wrong-pass")
	if ok || upgrade {
		t.Fatalf("expected wrong password to fail cleanly")
	}
}
