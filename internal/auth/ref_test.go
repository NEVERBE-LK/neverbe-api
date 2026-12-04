package auth

import "testing"

func TestFormatRefStandardAndDisjoint(t *testing.T) {
	cases := []struct {
		prefix string
		seq    uint64
		want   string
	}{
		{RefPrefixProduct, 1, "ITM00001"},
		{RefPrefixProduct, 42, "ITM00042"},
		{RefPrefixProduct, 99999, "ITM99999"},
		{RefPrefixProduct, 100000, "ITMA0000"},
		{RefPrefixProduct, 100001, "ITMA0001"},
		{RefPrefixVariant, 1, "VA000001"},
		{RefPrefixVariant, 999999, "VA999999"},
		{RefPrefixVariant, 1000000, "VAA00000"},
		{RefPrefixAdjustment, 1, "ADJ00001"},
		{RefPrefixPO, 1, "PO000001"},
		{RefPrefixGRN, 1, "GRN00001"},
		{RefPrefixInventory, 649, "INV00649"},
		{RefPrefixSupplierInvoice, 12, "SI000012"},
		{RefPrefixPaymentMethod, 7, "PM000007"},
	}

	for _, tc := range cases {
		got := FormatRef(tc.prefix, tc.seq)
		if got != tc.want {
			t.Fatalf("FormatRef(%q, %d) = %q, want %q", tc.prefix, tc.seq, got, tc.want)
		}
		if len(got) != StandardRefLength {
			t.Fatalf("FormatRef(%q, %d) length = %d, want %d", tc.prefix, tc.seq, len(got), StandardRefLength)
		}
	}
}

func TestFormatRefCollisionFreeSequential(t *testing.T) {
	seen3 := make(map[string]uint64, 150000)
	for seq := uint64(1); seq <= 150000; seq++ {
		ref := FormatRef(RefPrefixProduct, seq)
		if len(ref) != StandardRefLength {
			t.Fatalf("unexpected ref length for seq %d: %q", seq, ref)
		}
		if prev, exists := seen3[ref]; exists {
			t.Fatalf("collision on 3-char prefix for %d and %d -> %q", prev, seq, ref)
		}
		seen3[ref] = seq
	}

	seen2 := make(map[string]uint64, 50000)
	for seq := uint64(980000); seq <= 1020000; seq++ {
		ref := FormatRef(RefPrefixVariant, seq)
		if len(ref) != StandardRefLength {
			t.Fatalf("unexpected ref length for seq %d: %q", seq, ref)
		}
		if prev, exists := seen2[ref]; exists {
			t.Fatalf("collision on 2-char prefix for %d and %d -> %q", prev, seq, ref)
		}
		seen2[ref] = seq
	}
}

func TestNewTempRefUnique(t *testing.T) {
	a := NewTempRef()
	b := NewTempRef()
	if a == b || len(a) < 12 || len(a) > 64 {
		t.Fatalf("unexpected temp refs: a=%q b=%q", a, b)
	}
}
