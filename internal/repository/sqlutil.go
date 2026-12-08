package repository

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"server/internal/auth"
	"server/internal/domain"
)

func formatTime(t sql.NullTime) string {
	if !t.Valid {
		return ""
	}
	return t.Time.UTC().Format(time.RFC3339)
}

func formatRequiredTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func unmarshalJSONSlice(raw []byte, dst any) {
	if len(raw) == 0 || string(raw) == "null" {
		return
	}
	_ = json.Unmarshal(raw, dst)
}

func marshalJSONOrNull(v any) any {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return string(b)
}

func marshalJSONRequired(v any, emptyLiteral string) string {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return emptyLiteral
	}
	return string(b)
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimRight(strings.Repeat("?,", n), ",")
}

func nullStringValue(s sql.NullString) string {
	if !s.Valid {
		return ""
	}
	return s.String
}

func nullableString(s string) any {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return trimmed
}

func boolToTinyInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullFloatPtr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	f := v.Float64
	return &f
}

func nullIntPtr(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int64)
	return &n
}

func floatPtrToAny(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func intPtrToAny(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

func parseNullableTime(raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC()
		}
	}
	return nil
}

func formatDateString(t sql.NullTime) string {
	if !t.Valid {
		return ""
	}
	return t.Time.UTC().Format("2006-01-02")
}

// orderContactBlindHashes returns normalized HMAC-SHA256 digests (or "" for empty fields, nil if key absent).
func orderContactBlindHashes(encryptionKey, email, phone, shipPhone string) (emailHash, phoneHash, shipPhoneHash any) {
	if strings.TrimSpace(encryptionKey) == "" {
		return nil, nil, nil
	}
	return auth.OrderEmailBlindIndex(email, encryptionKey),
		auth.OrderPhoneBlindIndex(phone, encryptionKey),
		auth.OrderPhoneBlindIndex(shipPhone, encryptionKey)
}

// sortOrderItemIndices returns item indices sorted deterministically by (ItemID, VariantID, Size)
// so concurrent transactions always acquire product/inventory row locks in a consistent order.
func sortOrderItemIndices(items []domain.OrderItem) []int {
	indices := make([]int, len(items))
	for i := range items {
		indices[i] = i
	}
	sort.Slice(indices, func(i, j int) bool {
		a, b := items[indices[i]], items[indices[j]]
		if a.ItemID != b.ItemID {
			return a.ItemID < b.ItemID
		}
		if a.VariantID != b.VariantID {
			return a.VariantID < b.VariantID
		}
		return a.Size < b.Size
	})
	return indices
}
