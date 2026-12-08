package auth

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

const openSSLPrefix = "Salted__"

// deriveEVPKey implements OpenSSL's EVP_BytesToKey with MD5 and 1 iteration (matching CryptoJS default).
func deriveEVPKey(passphrase, salt []byte) (key, iv []byte) {
	var total []byte
	var prev []byte
	for len(total) < 48 { // 32 bytes AES-256 key + 16 bytes IV
		h := md5.New()
		h.Write(prev)
		h.Write(passphrase)
		h.Write(salt)
		prev = h.Sum(nil)
		total = append(total, prev...)
	}
	return total[:32], total[32:48]
}

// EncryptOrderText encrypts PII using CryptoJS-compatible AES-256-CBC with OpenSSL Salted__ format.
func EncryptOrderText(plain, secretKey, orderRef string) string {
	if plain == "" || orderRef == "" || secretKey == "" {
		return plain
	}
	salt := make([]byte, 8)
	if _, err := rand.Read(salt); err != nil {
		return plain
	}
	key, iv := deriveEVPKey([]byte(secretKey+"-"+orderRef), salt)

	block, err := aes.NewCipher(key)
	if err != nil {
		return plain
	}

	padded := pkcs7Pad([]byte(plain), aes.BlockSize)
	ciphertext := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, padded)

	combined := make([]byte, 0, len(openSSLPrefix)+8+len(ciphertext))
	combined = append(combined, []byte(openSSLPrefix)...)
	combined = append(combined, salt...)
	combined = append(combined, ciphertext...)
	return base64.StdEncoding.EncodeToString(combined)
}

// DecryptOrderText decrypts CryptoJS AES ciphertext ("U2FsdGVkX1..."), returning input unchanged if plaintext or non-matching.
func DecryptOrderText(ciphertext, secretKey, orderRef string) string {
	if ciphertext == "" || orderRef == "" || secretKey == "" {
		return ciphertext
	}
	if !strings.HasPrefix(ciphertext, "U2FsdGVkX1") {
		return ciphertext
	}

	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(ciphertext))
	if err != nil || len(raw) < 16 || string(raw[:8]) != openSSLPrefix {
		return ciphertext
	}

	salt := raw[8:16]
	data := raw[16:]
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return ciphertext
	}

	key, iv := deriveEVPKey([]byte(secretKey+"-"+orderRef), salt)
	block, err := aes.NewCipher(key)
	if err != nil {
		return ciphertext
	}

	plain := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, data)

	unpadded, ok := pkcs7Unpad(plain, aes.BlockSize)
	if !ok {
		return ciphertext
	}
	return string(unpadded)
}

func pkcs7Pad(data []byte, blockSize int) []byte {
	pad := blockSize - (len(data) % blockSize)
	out := make([]byte, len(data)+pad)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(pad)
	}
	return out
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, bool) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, false
	}
	pad := int(data[len(data)-1])
	if pad <= 0 || pad > blockSize || pad > len(data) {
		return nil, false
	}
	for i := len(data) - pad; i < len(data); i++ {
		if int(data[i]) != pad {
			return nil, false
		}
	}
	return bytes.Clone(data[:len(data)-pad]), true
}

// CanonicalEmail normalizes email addresses (collapses +tag aliases and dots/domain aliases for Gmail).
func CanonicalEmail(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	parts := strings.SplitN(s, "@", 2)
	if len(parts) != 2 {
		return s
	}
	local, dom := parts[0], parts[1]
	if plusIdx := strings.IndexByte(local, '+'); plusIdx >= 0 {
		local = local[:plusIdx]
	}
	if dom == "gmail.com" || dom == "googlemail.com" {
		local = strings.ReplaceAll(local, ".", "")
		dom = "gmail.com"
	}
	return local + "@" + dom
}

// NormalizePhoneLast9 extracts digits and retains the trailing 9 digits for Sri Lankan carrier invariance.
func NormalizePhoneLast9(phone string) string {
	var b strings.Builder
	for _, r := range phone {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	d := b.String()
	if len(d) > 9 {
		return d[len(d)-9:]
	}
	return d
}

// OrderBlindIndex computes a domain-separated 64-char HMAC-SHA256 hex digest for indexed PII lookup.
// Returns "" when normalizedValue or secretKey is empty so callers never index empty values.
func OrderBlindIndex(kind, normalizedValue, secretKey string) string {
	if normalizedValue == "" || strings.TrimSpace(secretKey) == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secretKey))
	mac.Write([]byte(kind))
	mac.Write([]byte(":"))
	mac.Write([]byte(normalizedValue))
	return hex.EncodeToString(mac.Sum(nil))
}

// OrderEmailBlindIndex computes the normalized HMAC-SHA256 blind index for an order email address.
func OrderEmailBlindIndex(email, secretKey string) string {
	return OrderBlindIndex("email", CanonicalEmail(email), secretKey)
}

// OrderPhoneBlindIndex computes the normalized HMAC-SHA256 blind index for an order phone number.
func OrderPhoneBlindIndex(phone, secretKey string) string {
	return OrderBlindIndex("phone", NormalizePhoneLast9(phone), secretKey)
}
