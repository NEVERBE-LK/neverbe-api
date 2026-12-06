package domain

import (
	"testing"
	"time"
)

func TestOrderLifecycleStateMachine(t *testing.T) {
	// Source normalization
	if got := NormalizeOrderSource("Windows Web"); got != "Website" {
		t.Fatalf("expected Website, got %s", got)
	}
	if got := NormalizeOrderSource("Android Web"); got != "Website" {
		t.Fatalf("expected Website, got %s", got)
	}
	if got := NormalizeOrderSource("POS"); got != "Store" {
		t.Fatalf("expected Store, got %s", got)
	}

	// Website valid transitions
	validWeb := [][2]string{
		{OrderStatusPending, OrderStatusProcessing},
		{OrderStatusPending, OrderStatusCancelled},
		{OrderStatusProcessing, OrderStatusShipped},
		{OrderStatusProcessing, OrderStatusCancelled},
		{OrderStatusShipped, OrderStatusDelivered},
		{OrderStatusShipped, OrderStatusRefusedRTO},
		{OrderStatusDelivered, OrderStatusCompleted},
		{OrderStatusDelivered, OrderStatusReturned},
		{OrderStatusCompleted, OrderStatusReturned},
	}
	for _, pair := range validWeb {
		if err := ValidateStatusTransition("Website", pair[0], pair[1]); err != nil {
			t.Errorf("expected valid Website transition %s -> %s, got err: %v", pair[0], pair[1], err)
		}
	}

	// Website invalid transitions
	invalidWeb := [][2]string{
		{OrderStatusPending, OrderStatusShipped},
		{OrderStatusPending, OrderStatusCompleted},
		{OrderStatusProcessing, OrderStatusDelivered},
		{OrderStatusProcessing, OrderStatusCompleted},
		{OrderStatusShipped, OrderStatusCancelled},
		{OrderStatusShipped, OrderStatusCompleted},
		{OrderStatusCompleted, OrderStatusProcessing},
		{OrderStatusCancelled, OrderStatusProcessing},
		{OrderStatusReturned, OrderStatusCompleted},
		{OrderStatusRefusedRTO, OrderStatusDelivered},
	}
	for _, pair := range invalidWeb {
		if err := ValidateStatusTransition("Website", pair[0], pair[1]); err == nil {
			t.Errorf("expected invalid Website transition %s -> %s to fail", pair[0], pair[1])
		}
	}

	// Store valid & invalid transitions
	if err := ValidateStatusTransition("Store", OrderStatusCompleted, OrderStatusReturned); err != nil {
		t.Errorf("expected Store Completed -> Returned valid, got %v", err)
	}
	if err := ValidateStatusTransition("Store", OrderStatusCompleted, OrderStatusCancelled); err != nil {
		t.Errorf("expected Store Completed -> Cancelled (void) valid, got %v", err)
	}
	if err := ValidateStatusTransition("Store", OrderStatusCompleted, OrderStatusProcessing); err == nil {
		t.Errorf("expected Store Completed -> Processing invalid")
	}
}

func TestImmutabilityAndSameDayGuards(t *testing.T) {
	unpaidWeb := &Order{OrderID: "WEB-1", From: "Website", Status: OrderStatusProcessing, PaymentStatus: PaymentStatusPending}
	if err := CanEditCustomer(unpaidWeb); err != nil {
		t.Fatalf("expected unpaid Processing Website customer editable, got %v", err)
	}
	if err := CanEditItems(unpaidWeb); err != nil {
		t.Fatalf("expected unpaid Processing Website items editable, got %v", err)
	}

	paidWeb := &Order{OrderID: "WEB-2", From: "Website", Status: OrderStatusProcessing, PaymentStatus: PaymentStatusPaid, InvoiceLocked: true}
	if err := CanEditCustomer(paidWeb); err != nil {
		t.Fatalf("expected paid pre-ship Website customer shipping address still editable, got %v", err)
	}
	if err := CanEditItems(paidWeb); err == nil {
		t.Fatalf("expected paid Website items to be locked")
	}

	shippedWeb := &Order{OrderID: "WEB-3", From: "Website", Status: OrderStatusShipped, PaymentStatus: PaymentStatusPending}
	if err := CanEditCustomer(shippedWeb); err == nil {
		t.Fatalf("expected Shipped Website customer to be locked")
	}
	if err := CanEditItems(shippedWeb); err == nil {
		t.Fatalf("expected Shipped Website items to be locked")
	}

	posOrder := &Order{OrderID: "POS-1", From: "Store", Status: OrderStatusCompleted, PaymentStatus: PaymentStatusPaid, InvoiceLocked: true}
	if err := CanEditCustomer(posOrder); err == nil {
		t.Fatalf("expected POS order customer to be locked")
	}
	if err := CanEditItems(posOrder); err == nil {
		t.Fatalf("expected POS order items to be locked")
	}

	// Asia/Colombo same business day check
	colombo := time.FixedZone("Asia/Colombo", 5*3600+30*60)
	t1 := time.Date(2026, 12, 6, 1, 0, 0, 0, colombo).UTC()
	t2 := time.Date(2026, 12, 6, 23, 55, 0, 0, colombo).UTC()
	t3 := time.Date(2026, 12, 7, 0, 5, 0, 0, colombo).UTC()
	if !IsSameColomboBusinessDay(t1, t2) {
		t.Fatalf("expected same Colombo day to return true")
	}
	if IsSameColomboBusinessDay(t1, t3) {
		t.Fatalf("expected next Colombo day to return false")
	}
}
