package service

import (
	"math"
	"testing"

	"server/internal/domain"
)

func TestValidateComboItemsAndApplyPricing_ProportionalAndTamperProof(t *testing.T) {
	combo := &domain.ComboProduct{
		ID:            "CMB00001",
		Name:          "Shoe + Slide Bundle",
		OriginalPrice: 11000,
		ComboPrice:    8000,
		Items: []domain.ComboItem{
			{ProductID: "ITM001", Quantity: 1, Required: true, VariantMode: "ALL_VARIANTS"},
			{ProductID: "ITM002", Quantity: 1, Required: true, VariantMode: "ALL_VARIANTS"},
		},
	}

	// Unequal prices (9000 + 2000 = 11000 -> bundle 8000, total savings = 3000)
	items := []domain.OrderItem{
		{ItemID: "ITM001", Name: "Shoe", Price: 9000, Quantity: 1},
		{ItemID: "ITM002", Name: "Slide", Price: 2000, Quantity: 1},
	}
	if err := validateComboItemsAndApplyPricing(items, []int{0, 1}, combo); err != nil {
		t.Fatalf("expected valid bundle pricing, got err: %v", err)
	}
	totalDisc := items[0].Discount + items[1].Discount
	if math.Abs(totalDisc-3000) > 0.01 {
		t.Fatalf("expected total combo discount 3000, got %.2f (%v, %v)", totalDisc, items[0].Discount, items[1].Discount)
	}
	if items[0].Discount <= 0 || items[1].Discount <= 0 {
		t.Fatalf("expected both slots to have positive proportional discount, got %v, %v", items[0].Discount, items[1].Discount)
	}

	// Valid x2 bundle (2 pairs of Shoe + 2 pairs of Slide -> net = 16000)
	twoBundles := []domain.OrderItem{
		{ItemID: "ITM001", Name: "Shoe", Price: 9000, Quantity: 2},
		{ItemID: "ITM002", Name: "Slide", Price: 2000, Quantity: 2},
	}
	if err := validateComboItemsAndApplyPricing(twoBundles, []int{0, 1}, combo); err != nil {
		t.Fatalf("expected valid 2x bundle, got err: %v", err)
	}
	if math.Abs((twoBundles[0].Discount+twoBundles[1].Discount)-6000) > 0.01 {
		t.Fatalf("expected 6000 discount for 2x bundle, got %.2f", twoBundles[0].Discount+twoBundles[1].Discount)
	}

	// Tampered extra unpaired unit MUST be rejected
	tampered := []domain.OrderItem{
		{ItemID: "ITM001", Name: "Shoe", Price: 9000, Quantity: 5},
		{ItemID: "ITM002", Name: "Slide", Price: 2000, Quantity: 1},
	}
	if err := validateComboItemsAndApplyPricing(tampered, []int{0, 1}, combo); err == nil {
		t.Fatalf("expected mismatched combo quantities to be rejected")
	}
}

func TestValidateComboItemsAndApplyPricing_SameProductMultiSizeSlot(t *testing.T) {
	bogoCombo := &domain.ComboProduct{
		ID:            "CMB00002",
		Name:          "Pick Any 2 Sizes Pack",
		OriginalPrice: 12000,
		ComboPrice:    9000,
		Items: []domain.ComboItem{
			{ProductID: "ITM010", Quantity: 2, Required: true, VariantMode: "ALL_VARIANTS"},
		},
	}
	items := []domain.OrderItem{
		{ItemID: "ITM010", Size: "40", Price: 6000, Quantity: 1},
		{ItemID: "ITM010", Size: "42", Price: 6000, Quantity: 1},
	}
	if err := validateComboItemsAndApplyPricing(items, []int{0, 1}, bogoCombo); err != nil {
		t.Fatalf("expected same-product multi-size bundle to succeed, got err: %v", err)
	}
	if math.Abs((items[0].Discount+items[1].Discount)-3000) > 0.01 {
		t.Fatalf("expected total discount 3000, got %.2f", items[0].Discount+items[1].Discount)
	}
}

func TestPromotionEligibilityTargetingAndMinQuantity(t *testing.T) {
	promo := domain.Promotion{
		ID:   "PRM00003",
		Type: "PERCENTAGE",
		Conditions: []map[string]any{
			{"type": "SPECIFIC_PRODUCT", "value": "ITM_SLIDE", "variantMode": "ALL_VARIANTS"},
			{"type": "MIN_QUANTITY", "value": 2},
		},
		Actions: []map[string]any{
			{"type": "PERCENTAGE_OFF", "value": 50},
		},
	}

	// 1 Slide + 1 Unrelated Shoe must NOT satisfy MIN_QUANTITY: 2
	mixed := []domain.CartCheckItem{
		{ItemID: "ITM_SLIDE", Price: 3000, Quantity: 1},
		{ItemID: "ITM_SHOE", Price: 8000, Quantity: 1},
	}
	eligibleMixed := eligiblePromotionItems(promo, mixed)
	if len(eligibleMixed) != 1 || eligibleMixed[0].ItemID != "ITM_SLIDE" {
		t.Fatalf("expected only slide to be eligible, got %+v", eligibleMixed)
	}
	if promotionConditionsMet(promo, eligibleMixed, mixed, 11000) {
		t.Fatalf("expected MIN_QUANTITY=2 NOT to trigger with only 1 slide + 1 unrelated shoe")
	}

	// 2 Slides + 1 Shoe -> triggers ONLY for the 2 slides
	qualifying := []domain.CartCheckItem{
		{ItemID: "ITM_SLIDE", Price: 3000, Quantity: 2},
		{ItemID: "ITM_SHOE", Price: 8000, Quantity: 1},
	}
	eligibleQual := eligiblePromotionItems(promo, qualifying)
	if !promotionConditionsMet(promo, eligibleQual, qualifying, 14000) {
		t.Fatalf("expected 2 slides to qualify for slide promotion")
	}
	if gross := sumCartCheckItemsGross(eligibleQual); gross != 6000 {
		t.Fatalf("expected eligibleGross=6000 (excluding unrelated 8000 shoe), got %.2f", gross)
	}
}
