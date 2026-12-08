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

func TestEvaluatePromotions_AllIndividualAndStackedCombinations(t *testing.T) {
	t.Run("FIXED_OFF single and MIN_QUANTITY multiplier", func(t *testing.T) {
		singlePromo := domain.Promotion{
			ID:        "P_FIX_SINGLE",
			Priority:  10,
			Stackable: false,
			Actions:   []map[string]any{{"type": "FIXED_OFF", "value": 1500}},
		}
		items := []domain.CartCheckItem{{ItemID: "I1", Price: 8000, Quantity: 2}}
		disc, freeShip, ids := evaluatePromotions([]domain.Promotion{singlePromo}, items, 16000)
		if disc != 1500 || freeShip || len(ids) != 1 || ids[0] != "P_FIX_SINGLE" {
			t.Fatalf("single FIXED_OFF: got disc=%.2f freeShip=%v ids=%v", disc, freeShip, ids)
		}

		multPromo := domain.Promotion{
			ID:         "P_FIX_MULT",
			Priority:   10,
			Stackable:  false,
			Conditions: []map[string]any{{"type": "MIN_QUANTITY", "value": 2}},
			Actions:    []map[string]any{{"type": "FIXED_OFF", "value": 1000}},
		}
		// 5 items with MIN_QUANTITY=2 -> multiplier = 2 -> 2000 off
		items5 := []domain.CartCheckItem{{ItemID: "I1", Price: 3000, Quantity: 5}}
		disc, freeShip, ids = evaluatePromotions([]domain.Promotion{multPromo}, items5, 15000)
		if disc != 2000 || freeShip || len(ids) != 1 || ids[0] != "P_FIX_MULT" {
			t.Fatalf("MIN_QUANTITY multiplier FIXED_OFF: got disc=%.2f freeShip=%v ids=%v", disc, freeShip, ids)
		}
	})

	t.Run("PERCENTAGE_OFF uncapped and capped", func(t *testing.T) {
		uncapped := domain.Promotion{
			ID:       "P_PCT_UNCAP",
			Priority: 10,
			Actions:  []map[string]any{{"type": "PERCENTAGE_OFF", "value": 15}},
		}
		items := []domain.CartCheckItem{{ItemID: "I1", Price: 10000, Quantity: 1}}
		disc, _, _ := evaluatePromotions([]domain.Promotion{uncapped}, items, 10000)
		if disc != 1500 {
			t.Fatalf("expected uncapped 15%% = 1500, got %.2f", disc)
		}

		capped := domain.Promotion{
			ID:       "P_PCT_CAP",
			Priority: 10,
			Actions:  []map[string]any{{"type": "PERCENTAGE_OFF", "value": 50, "maxDiscount": 2000}},
		}
		disc, _, _ = evaluatePromotions([]domain.Promotion{capped}, items, 10000)
		if disc != 2000 {
			t.Fatalf("expected capped 50%% (max 2000) = 2000, got %.2f", disc)
		}
	})

	t.Run("BOGO cheapest unit free", func(t *testing.T) {
		bogo := domain.Promotion{
			ID:       "P_BOGO",
			Priority: 10,
			Actions:  []map[string]any{{"type": "BOGO"}},
		}
		items := []domain.CartCheckItem{
			{ItemID: "I1", Price: 9000, Quantity: 1},
			{ItemID: "I2", Price: 4500, Quantity: 1},
			{ItemID: "I3", Price: 3000, Quantity: 1},
		}
		// 3 units -> 1 free unit (cheapest: 3000)
		disc, freeShip, ids := evaluatePromotions([]domain.Promotion{bogo}, items, 16500)
		if disc != 3000 || freeShip || len(ids) != 1 || ids[0] != "P_BOGO" {
			t.Fatalf("BOGO 3 items: got disc=%.2f freeShip=%v ids=%v", disc, freeShip, ids)
		}
	})

	t.Run("FREE_SHIPPING standalone", func(t *testing.T) {
		fs := domain.Promotion{
			ID:         "P_FS",
			Priority:   10,
			Stackable:  true,
			Conditions: []map[string]any{{"type": "MIN_AMOUNT", "value": 10000}},
			Actions:    []map[string]any{{"type": "FREE_SHIPPING"}},
		}
		items := []domain.CartCheckItem{{ItemID: "I1", Price: 10000, Quantity: 1}}
		disc, freeShip, ids := evaluatePromotions([]domain.Promotion{fs}, items, 10000)
		if disc != 0 || !freeShip || len(ids) != 1 || ids[0] != "P_FS" {
			t.Fatalf("FREE_SHIPPING: got disc=%.2f freeShip=%v ids=%v", disc, freeShip, ids)
		}
	})

	t.Run("Anti-double-dipping promo vs item discount", func(t *testing.T) {
		promo := domain.Promotion{
			ID:       "P_ANTIDIP",
			Priority: 10,
			Actions:  []map[string]any{{"type": "FIXED_OFF", "value": 2000}},
		}
		// Case A: promo (2000) > itemDiscount (1200) -> net extra = 800
		itemsHigher := []domain.CartCheckItem{{ItemID: "I1", Price: 10000, Quantity: 1, Discount: 1200}}
		disc, _, ids := evaluatePromotions([]domain.Promotion{promo}, itemsHigher, 8800)
		if disc != 800 || len(ids) != 1 {
			t.Fatalf("promo > itemDisc: expected extra=800 and 1 id, got disc=%.2f ids=%v", disc, ids)
		}

		// Case B: promo (2000) <= itemDiscount (2500) -> net extra = 0, promo not applied
		itemsLower := []domain.CartCheckItem{{ItemID: "I1", Price: 10000, Quantity: 1, Discount: 2500}}
		disc, _, ids = evaluatePromotions([]domain.Promotion{promo}, itemsLower, 7500)
		if disc != 0 || len(ids) != 0 {
			t.Fatalf("promo <= itemDisc: expected disc=0 and 0 ids, got disc=%.2f ids=%v", disc, ids)
		}
	})

	t.Run("Stackable FREE_SHIPPING + non-stackable monetary + stackable monetary", func(t *testing.T) {
		fsHigh := domain.Promotion{
			ID:        "P_FS_HIGH",
			Priority:  100,
			Stackable: true,
			Actions:   []map[string]any{{"type": "FREE_SHIPPING"}},
		}
		nonStackMed := domain.Promotion{
			ID:        "P_NONSTACK_2500",
			Priority:  50,
			Stackable: false,
			Actions:   []map[string]any{{"type": "FIXED_OFF", "value": 2500}},
		}
		stackLow := domain.Promotion{
			ID:        "P_STACK_1000",
			Priority:  10,
			Stackable: true,
			Actions:   []map[string]any{{"type": "FIXED_OFF", "value": 1000}},
		}
		items := []domain.CartCheckItem{{ItemID: "I1", Price: 20000, Quantity: 1}}
		// Stackable FREE_SHIPPING must NOT lock out non-stackable 2500,
		// and non-stackable 2500 MUST lock out lower-priority stackable 1000.
		disc, freeShip, ids := evaluatePromotions(
			[]domain.Promotion{stackLow, nonStackMed, fsHigh},
			items,
			20000,
		)
		if disc != 2500 || !freeShip || len(ids) != 2 || ids[0] != "P_FS_HIGH" || ids[1] != "P_NONSTACK_2500" {
			t.Fatalf("expected disc=2500, freeShip=true, ids=[P_FS_HIGH P_NONSTACK_2500], got disc=%.2f freeShip=%v ids=%v", disc, freeShip, ids)
		}
	})

	t.Run("Reversed priority: non-stackable monetary + stackable vs non-stackable FREE_SHIPPING", func(t *testing.T) {
		nonStackMonetary := domain.Promotion{
			ID:        "P_MON_HIGH",
			Priority:  100,
			Stackable: false,
			Actions:   []map[string]any{{"type": "FIXED_OFF", "value": 2500}},
		}
		stackFS := domain.Promotion{
			ID:        "P_FS_STACK_LOW",
			Priority:  50,
			Stackable: true,
			Actions:   []map[string]any{{"type": "FREE_SHIPPING"}},
		}
		nonStackFS := domain.Promotion{
			ID:        "P_FS_NONSTACK_LOW",
			Priority:  50,
			Stackable: false,
			Actions:   []map[string]any{{"type": "FREE_SHIPPING"}},
		}
		items := []domain.CartCheckItem{{ItemID: "I1", Price: 20000, Quantity: 1}}

		// Stackable FREE_SHIPPING still applies after non-stackable monetary
		disc, freeShip, ids := evaluatePromotions([]domain.Promotion{nonStackMonetary, stackFS}, items, 20000)
		if disc != 2500 || !freeShip || len(ids) != 2 {
			t.Fatalf("non-stackable monetary + stackable FS: got disc=%.2f freeShip=%v ids=%v", disc, freeShip, ids)
		}

		// Non-stackable FREE_SHIPPING is blocked after non-stackable monetary
		disc, freeShip, ids = evaluatePromotions([]domain.Promotion{nonStackMonetary, nonStackFS}, items, 20000)
		if disc != 2500 || freeShip || len(ids) != 1 || ids[0] != "P_MON_HIGH" {
			t.Fatalf("non-stackable monetary + non-stackable FS: expected freeShip=false, got disc=%.2f freeShip=%v ids=%v", disc, freeShip, ids)
		}
	})

	t.Run("Cart-total clamping across stacked promotions", func(t *testing.T) {
		p1 := domain.Promotion{
			ID:        "P_CLAMP_1",
			Priority:  20,
			Stackable: true,
			Actions:   []map[string]any{{"type": "FIXED_OFF", "value": 4000}},
		}
		p2 := domain.Promotion{
			ID:        "P_CLAMP_2",
			Priority:  10,
			Stackable: true,
			Actions:   []map[string]any{{"type": "FIXED_OFF", "value": 3000}},
		}
		// Net cart total is 5000 (6000 price - 1000 item discount):
		// p1 yields min(4000-1000, 5000) = 3000; remainingNet = 2000
		// p2 yields min(3000-1000, 2000) = 2000; total = 5000 (clamped to cartNetTotal)
		items := []domain.CartCheckItem{{ItemID: "I1", Price: 6000, Quantity: 1, Discount: 1000}}
		disc, _, ids := evaluatePromotions([]domain.Promotion{p1, p2}, items, 5000)
		if disc != 5000 || len(ids) != 2 {
			t.Fatalf("expected clamped total disc=5000 across 2 promos, got disc=%.2f ids=%v", disc, ids)
		}
	})
}
