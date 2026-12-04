package auth

import (
	"crypto/rand"
	"strings"
)

const refAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_-"

// NewRef generates a compact URL-safe random reference string with an optional prefix (e.g. "p-a1b2c3d4").
func NewRef(prefix string, length int, lower bool) string {
	if length <= 0 {
		length = 8
	}
	b := make([]byte, length)
	if _, err := rand.Read(b); err != nil {
		// Fallback to SessionID hex bytes if rand.Read ever failed
		id, _ := NewSessionID()
		if len(id) > length {
			id = id[:length]
		}
		if lower {
			id = strings.ToLower(id)
		}
		return prefix + id
	}
	out := make([]byte, length)
	for i, v := range b {
		out[i] = refAlphabet[int(v)%len(refAlphabet)]
	}
	s := string(out)
	if lower {
		s = strings.ToLower(s)
	}
	return prefix + s
}
