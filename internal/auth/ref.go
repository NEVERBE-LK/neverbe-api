package auth

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

const refAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_-"

// StandardRefLength is the uniform character length of all generated entity reference codes.
const StandardRefLength = 8

// Standard 2- and 3-character entity reference prefixes (producing fixed 8-char codes).
const (
	RefPrefixProduct         = "ITM"
	RefPrefixVariant         = "VA"
	RefPrefixAdjustment      = "ADJ"
	RefPrefixPO              = "PO"
	RefPrefixGRN             = "GRN"
	RefPrefixInventory       = "INV"
	RefPrefixStock           = "STK"
	RefPrefixSupplier        = "SUP"
	RefPrefixBrand           = "BRD"
	RefPrefixCategory        = "CAT"
	RefPrefixSize            = "SIZ"
	RefPrefixCombo           = "CMB"
	RefPrefixPromotion       = "PRM"
	RefPrefixCoupon          = "CPN"
	RefPrefixCouponUsage     = "CPU"
	RefPrefixExchange        = "EXG"
	RefPrefixOrderReturn     = "RET"
	RefPrefixCreditNote      = "CRN"
	RefPrefixBankAccount     = "BNK"
	RefPrefixExpenseCategory = "EXC"
	RefPrefixPaymentMethod   = "PM"
	RefPrefixExpense         = "EXP"
	RefPrefixSupplierInvoice = "SI"
	RefPrefixPaymentRecord   = "PAY"
	RefPrefixReview          = "REV"
	RefPrefixStorefrontMedia = "MED"
	RefPrefixShippingRule    = "SHP"
	RefPrefixSpammer         = "SPM"
	RefPrefixNotification    = "NTF"
	RefPrefixERPNotification = "ERN"
	RefPrefixOTP             = "OTP"
	RefPrefixPOSCart         = "CRT"
	RefPrefixUser            = "USR"
	RefPrefixRole            = "ROL"
)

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

// NewTempRef returns a collision-free temporary placeholder ref used inside a transaction
// prior to assigning the deterministic AUTO_INCREMENT-backed ref via FormatRef.
func NewTempRef() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err == nil {
		return "TMP_" + strings.ToUpper(hex.EncodeToString(b))
	}
	return "TMP_" + strings.ToUpper(NewRef("", 20, false))
}

// FormatRef deterministically encodes a positive monotonic ID into an 8-character
// collision-free reference code (e.g. ITM00001, VA000001, ADJ00001, PO000001, GRN00001).
// When the decimal sequence exceeds all-digit capacity, it transitions seamlessly into
// a disjoint leading-letter ('A'..'Z') base-36 namespace of identical fixed width.
func FormatRef(prefix string, seq uint64) string {
	p := strings.ToUpper(strings.TrimSpace(prefix))
	if seq == 0 {
		seq = 1
	}
	width := StandardRefLength - len(p)
	if width <= 1 {
		width = 5
	}

	var decLimit uint64 = 1
	for i := 0; i < width; i++ {
		decLimit *= 10
	}
	decMax := decLimit - 1

	if seq <= decMax {
		return fmt.Sprintf("%s%0*d", p, width, seq)
	}

	// Disjoint overflow range: first digit in base-36 is 10 ('A')..35 ('Z').
	var pow36Minus1 uint64 = 1
	for i := 0; i < width-1; i++ {
		pow36Minus1 *= 36
	}
	offset := seq - decLimit
	val := 10*pow36Minus1 + offset
	return p + strings.ToUpper(strconv.FormatUint(val, 36))
}
