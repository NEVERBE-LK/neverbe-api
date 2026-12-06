package domain

import (
	"fmt"
	"math"
	"strings"
	"time"
)

var colomboLocation = time.FixedZone("Asia/Colombo", 5*3600+30*60)

// NormalizeOrderSource maps legacy device-specific web strings (e.g. "Windows Web") to canonical "Website" or "Store".
func NormalizeOrderSource(from string) string {
	s := strings.ToLower(strings.TrimSpace(from))
	switch {
	case s == "store" || s == "pos" || s == "in-store":
		return "Store"
	case s == "" || s == "website" || s == "web" || s == "online" || strings.HasSuffix(s, " web"):
		return "Website"
	default:
		return strings.TrimSpace(from)
	}
}

// IsStoreOrder reports whether the order originated from POS / physical store.
func IsStoreOrder(from string) bool {
	return strings.EqualFold(NormalizeOrderSource(from), "Store")
}

// NormalizeOrderStatus returns the canonical casing for a known order fulfillment status.
func NormalizeOrderStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "pending":
		return OrderStatusPending
	case "processing":
		return OrderStatusProcessing
	case "shipped", "dispatched":
		return OrderStatusShipped
	case "delivered":
		return OrderStatusDelivered
	case "completed":
		return OrderStatusCompleted
	case "cancelled", "canceled":
		return OrderStatusCancelled
	case "returned":
		return OrderStatusReturned
	case "refused (rto)", "refused", "rto":
		return OrderStatusRefusedRTO
	default:
		return strings.TrimSpace(raw)
	}
}

// NormalizePaymentStatus returns the canonical casing for a known payment status.
func NormalizePaymentStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "pending":
		return PaymentStatusPending
	case "partially paid", "partial", "partially_paid":
		return PaymentStatusPartiallyPaid
	case "paid", "success", "completed":
		return PaymentStatusPaid
	case "partially refunded", "partially_refunded":
		return PaymentStatusPartiallyRefunded
	case "refunded":
		return PaymentStatusRefunded
	case "failed":
		return PaymentStatusFailed
	case "voided", "void":
		return PaymentStatusVoided
	case "cancelled", "canceled":
		return PaymentStatusCancelled
	default:
		return strings.TrimSpace(raw)
	}
}

// NormalizeReturnCondition normalizes an item inspection condition to RESTOCKABLE or DAMAGED.
func NormalizeReturnCondition(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case ReturnConditionDamaged, "DEFECTIVE", "WRITE_OFF", "UNSELLABLE":
		return ReturnConditionDamaged
	default:
		return ReturnConditionRestockable
	}
}

// NormalizeRefundMethod normalizes a refund/credit settlement method.
func NormalizeRefundMethod(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case RefundMethodBankTransfer, "BANK", "TRANSFER":
		return RefundMethodBankTransfer
	case RefundMethodCardIPG, "CARD", "IPG", "PAYHERE", "KOKO", "ONLINE":
		return RefundMethodCardIPG
	case RefundMethodStoreCredit, "STORE CREDIT", "CREDIT":
		return RefundMethodStoreCredit
	default:
		return RefundMethodCash
	}
}

// IsTerminalOrderStatus reports whether the fulfillment status cannot advance further.
func IsTerminalOrderStatus(status string) bool {
	switch NormalizeOrderStatus(status) {
	case OrderStatusCancelled, OrderStatusReturned, OrderStatusRefusedRTO:
		return true
	default:
		return false
	}
}

// ValidateStatusTransition enforces canonical industry-standard state machine transitions.
func ValidateStatusTransition(source, fromStatus, toStatus string) error {
	src := NormalizeOrderSource(source)
	from := NormalizeOrderStatus(fromStatus)
	to := NormalizeOrderStatus(toStatus)
	if from == to {
		return nil
	}

	if IsStoreOrder(src) {
		switch from {
		case OrderStatusCompleted:
			if to == OrderStatusReturned || to == OrderStatusCancelled {
				return nil
			}
		}
		return fmt.Errorf("invalid Store order transition from %s to %s", from, to)
	}

	// Website order state machine
	allowed := map[string][]string{
		OrderStatusPending:    {OrderStatusProcessing, OrderStatusCancelled},
		OrderStatusProcessing: {OrderStatusShipped, OrderStatusCancelled},
		OrderStatusShipped:    {OrderStatusDelivered, OrderStatusRefusedRTO},
		OrderStatusDelivered:  {OrderStatusCompleted, OrderStatusReturned},
		OrderStatusCompleted:  {OrderStatusReturned},
	}
	for _, candidate := range allowed[from] {
		if candidate == to {
			return nil
		}
	}
	return fmt.Errorf("invalid Website order transition from %s to %s", from, to)
}

// CanEditCustomer checks whether shipping/customer info may still be updated.
func CanEditCustomer(o *Order) error {
	if o == nil {
		return fmt.Errorf("order is required")
	}
	if IsStoreOrder(o.From) {
		return fmt.Errorf("POS Store order #%s is legally locked and customer details cannot be edited", o.OrderID)
	}
	st := NormalizeOrderStatus(o.Status)
	if st != OrderStatusPending && st != OrderStatusProcessing {
		return fmt.Errorf("customer shipping details can only be edited before dispatch (current status: %s)", o.Status)
	}
	return nil
}

// CanEditItems checks whether order line items and pricing may still be mutated in-place.
// Paid, shipped, completed, or Store POS orders are legally immutable and must use Returns/Credit Notes or Exchanges.
func CanEditItems(o *Order) error {
	if o == nil {
		return fmt.Errorf("order is required")
	}
	if IsStoreOrder(o.From) {
		return fmt.Errorf("POS Store order #%s is an immutable paid invoice; use Exchange or Return/Credit Note instead", o.OrderID)
	}
	st := NormalizeOrderStatus(o.Status)
	if st != OrderStatusPending && st != OrderStatusProcessing {
		return fmt.Errorf("order items cannot be edited after dispatch (current status: %s); use Return or Exchange instead", o.Status)
	}
	ps := NormalizePaymentStatus(o.PaymentStatus)
	if o.InvoiceLocked || ps == PaymentStatusPaid || ps == PaymentStatusPartiallyRefunded || ps == PaymentStatusRefunded {
		return fmt.Errorf("order #%s is already paid/locked; use Cancel + Credit Note or Exchange instead of editing items", o.OrderID)
	}
	return nil
}

// IsSameColomboBusinessDay checks if an order was created on the same Asia/Colombo calendar day as now.
func IsSameColomboBusinessDay(createdAt time.Time, now time.Time) bool {
	c := createdAt.In(colomboLocation)
	n := now.In(colomboLocation)
	return c.Year() == n.Year() && c.Month() == n.Month() && c.Day() == n.Day()
}

// IsCODPaymentMethod reports whether paymentMethod represents Cash on Delivery.
func IsCODPaymentMethod(paymentMethod string) bool {
	pm := strings.ToLower(strings.TrimSpace(paymentMethod))
	return strings.Contains(pm, "cod") || strings.Contains(pm, "cash on delivery")
}

// ComputeOrderFinancials sets BalanceDue and ensures NetTotal is consistent on a hydrated Order.
func ComputeOrderFinancials(o *Order) {
	if o == nil {
		return
	}
	effectiveTotal := o.NetTotal
	if effectiveTotal == 0 && !IsTerminalOrderStatus(o.Status) && NormalizePaymentStatus(o.PaymentStatus) != PaymentStatusRefunded {
		effectiveTotal = o.Total
	}
	effectivePaid := o.PaidAmount
	if o.DeliveryFeePrepaid && IsCODPaymentMethod(o.PaymentMethod) && effectivePaid == 0 && o.ShippingFee > 0 {
		effectivePaid = o.ShippingFee
	}
	bal := math.Round((o.Total-effectivePaid)*100) / 100
	ps := NormalizePaymentStatus(o.PaymentStatus)
	if IsTerminalOrderStatus(o.Status) || ps == PaymentStatusPaid || ps == PaymentStatusRefunded || ps == PaymentStatusVoided || ps == PaymentStatusCancelled {
		bal = 0
	}
	if bal < 0 {
		bal = 0
	}
	o.BalanceDue = bal
}

// AllowedOrderActions computes the valid lifecycle actions for the current order state.
func AllowedOrderActions(o *Order, now time.Time) []string {
	if o == nil {
		return nil
	}
	st := NormalizeOrderStatus(o.Status)
	ps := NormalizePaymentStatus(o.PaymentStatus)
	actions := make([]string, 0, 6)

	if IsStoreOrder(o.From) {
		if st == OrderStatusCompleted {
			actions = append(actions, "exchange", "return")
			if o.CreatedAt != "" {
				if dt, err := time.Parse(time.RFC3339, o.CreatedAt); err == nil && IsSameColomboBusinessDay(dt, now) {
					actions = append(actions, "void")
				}
			}
		}
		return actions
	}

	// Website order actions
	switch st {
	case OrderStatusPending:
		actions = append(actions, "confirm")
		if ps != PaymentStatusPaid {
			actions = append(actions, "record_payment")
		}
		actions = append(actions, "edit_customer")
		if CanEditItems(o) == nil {
			actions = append(actions, "edit_items")
		}
		actions = append(actions, "cancel")
	case OrderStatusProcessing:
		actions = append(actions, "ship")
		if ps != PaymentStatusPaid {
			actions = append(actions, "record_payment")
		}
		actions = append(actions, "edit_customer")
		if CanEditItems(o) == nil {
			actions = append(actions, "edit_items")
		}
		actions = append(actions, "cancel")
	case OrderStatusShipped:
		actions = append(actions, "deliver", "rto")
		if ps != PaymentStatusPaid {
			actions = append(actions, "record_payment")
		}
	case OrderStatusDelivered:
		if ps != PaymentStatusPaid {
			actions = append(actions, "record_payment")
		}
		actions = append(actions, "complete", "return", "exchange")
	case OrderStatusCompleted:
		if ps != PaymentStatusRefunded {
			actions = append(actions, "return", "exchange")
		}
	}
	return actions
}
