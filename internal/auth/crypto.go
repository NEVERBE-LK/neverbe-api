package auth

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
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
