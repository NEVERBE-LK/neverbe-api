package service

import (
	"testing"

	"server/internal/repository"
)

func TestComputeOrderEconomics(t *testing.T) {
	row := repository.OrderAnalyticsRow{
		Ref:                  "ORD-100",
		Total:                10400,
		Discount:             500,
		ShippingFee:          400,
		TransactionFeeCharge: 120,
		Fee:                  100,
		Items: []repository.OrderItemAnalyticsRow{
			{Quantity: 2, Price: 5250, BuyingPrice: 3000, Discount: 250},
		},
	}

	ec := computeOrderEconomics(row)
	if ec.netSale != 9900 {
		t.Fatalf("expected netSale=9900, got %v", ec.netSale)
	}
	if ec.discount != 600 {
		t.Fatalf("expected discount=600, got %v", ec.discount)
	}
	if ec.grossSale != 10500 {
		t.Fatalf("expected grossSale=10500, got %v", ec.grossSale)
	}
	if ec.buyingCost != 6000 {
		t.Fatalf("expected buyingCost=6000, got %v", ec.buyingCost)
	}
	if ec.profit != 3880 {
		t.Fatalf("expected profit=3880, got %v", ec.profit)
	}
	if ec.itemsSold != 2 {
		t.Fatalf("expected itemsSold=2, got %d", ec.itemsSold)
	}
}

func TestInHouseFraudHeuristicsAndEntropy(t *testing.T) {
	svc := NewFraudService(nil)

	// 1. Clean Sri Lankan buyer -> Dialog Mobile carrier identified, low risk
	low := svc.EvaluateFraudRisk(t.Context(), CustomerFormData{
		Phone:     "0775438912",
		Email:     "nimal.perera@gmail.com",
		FirstName: "Nimal",
		LastName:  "Perera",
		Address:   "42 Galle Road, Colombo 03",
		City:      "Colombo",
		Zip:       "00300",
	}, 55)
	if highRisk, _ := low["isHighRisk"].(bool); highRisk {
		t.Fatalf("expected clean Sri Lankan customer to not be high risk, got %+v", low)
	}
	if valid, _ := low["isValid"].(bool); !valid || low["lineType"] != "Mobile" || low["carrier"] != "Dialog" {
		t.Fatalf("expected valid Dialog Mobile line, got %+v", low)
	}

	// 2. Disposable email + dummy pattern phone + junk name
	high := svc.EvaluateFraudRisk(t.Context(), CustomerFormData{
		Phone:     "0771234567",
		Email:     "abc@mailinator.com",
		FirstName: "test",
		LastName:  "x",
		Address:   "asdf",
		City:      "x",
	}, 55)
	if highRisk, _ := high["isHighRisk"].(bool); !highRisk {
		t.Fatalf("expected disposable email + junk name to trigger high risk, got %+v", high)
	}
	if disp, _ := high["isDisposable"].(bool); !disp {
		t.Fatalf("expected isDisposable=true for mailinator.com")
	}
	if valid, _ := high["isValid"].(bool); valid || high["lineType"] != "Invalid" {
		t.Fatalf("expected dummy phone number to produce isValid=false, lineType=Invalid; got %+v", high)
	}
	if high["actionRequired"] != "PREPAY_DELIVERY_FEE" {
		t.Fatalf("expected PREPAY_DELIVERY_FEE action, got %v", high["actionRequired"])
	}

	// 3. Keyboard smash + consonant cluster + synthetic repeated subscriber phone + duplicate word address
	smash := svc.EvaluateFraudRisk(t.Context(), CustomerFormData{
		Phone:     "0771111112",
		Email:     "xk928374651@gmail.com",
		FirstName: "Qwerty",
		LastName:  "Bcdfgh",
		Address:   "no 1 no 1 qwert city city",
		City:      "Colombo",
		Zip:       "12345",
	}, 50)
	if highRisk, _ := smash["isHighRisk"].(bool); !highRisk {
		t.Fatalf("expected keyboard-smash + low-diversity phone + numeric handle to trigger high risk, got %+v", smash)
	}
	if valid, _ := smash["isValid"].(bool); valid {
		t.Fatalf("expected low-diversity 0771111112 phone to be invalid")
	}

	// 4. Genuine fixed landline prefix vs sequential landline
	landline := svc.EvaluateFraudRisk(t.Context(), CustomerFormData{
		Phone:     "0112684391",
		Email:     "buyer@gmal.com",
		FirstName: "Kasun",
		LastName:  "Bandara",
		Address:   "No 10 Peradeniya Road, Kandy",
		City:      "Kandy",
	}, 55)
	if landline["lineType"] != "Landline" {
		t.Fatalf("expected Landline lineType for genuine 011 prefix, got %v", landline["lineType"])
	}
	seqLandline := svc.EvaluateFraudRisk(t.Context(), CustomerFormData{
		Phone:     "0112345678",
		Email:     "buyer@gmail.com",
		FirstName: "Kasun",
		LastName:  "Bandara",
		Address:   "No 10 Peradeniya Road, Kandy",
		City:      "Kandy",
	}, 55)
	if seqLandline["lineType"] != "Invalid" {
		t.Fatalf("expected sequential 0112345678 to be flagged Invalid, got %v", seqLandline["lineType"])
	}
}
