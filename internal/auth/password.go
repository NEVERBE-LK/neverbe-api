package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// HashPassword hashes a plaintext password with bcrypt.
func HashPassword(password string) (string, error) {
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hashed), nil
}

// VerifyPassword validates a plaintext password against a stored bcrypt hash or
// a migrated 64-char SHA-256 hex digest. When a legacy SHA-256 digest matches,
// needsUpgrade is returned true so callers can transparently re-hash with bcrypt.
func VerifyPassword(storedHash, password string) (ok bool, needsUpgrade bool) {
	stored := strings.TrimSpace(storedHash)
	if stored == "" || password == "" {
		return false, false
	}

	if strings.HasPrefix(stored, "$2a$") || strings.HasPrefix(stored, "$2b$") || strings.HasPrefix(stored, "$2y$") {
		err := bcrypt.CompareHashAndPassword([]byte(stored), []byte(password))
		return err == nil, false
	}

	if len(stored) == 64 {
		sum := sha256.Sum256([]byte(password))
		digestHex := hex.EncodeToString(sum[:])
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(stored)), []byte(digestHex)) == 1 {
			return true, true
		}
	}

	return false, false
}
