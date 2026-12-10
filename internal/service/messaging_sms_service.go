package service

import (
	"context"
	"fmt"
	"server/internal/apperror"
	"server/internal/domain"
	"strings"
)

// ==================== Centralized English SMS Builders & Senders ====================

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func formatOrderDisplayID(id string) string {
	return strings.ToUpper(strings.TrimSpace(id))
}

func resolveCustomerName(c *domain.Customer) string {
	if c == nil {
		return "Customer"
	}
	return firstNonEmpty(c.Name, c.ShippingName, "Customer")
}

func resolveCustomerFirstName(c *domain.Customer) string {
	name := resolveCustomerName(c)
	parts := strings.Fields(name)
	if len(parts) > 0 {
		return parts[0]
	}
	return "Customer"
}

func formatLKR(amount float64) string {
	return fmt.Sprintf("LKR %.2f", amount)
}

// BuildOrderConfirmationSMS returns the single-language English order confirmation SMS.
func BuildOrderConfirmationSMS(o domain.Order) string {
	return fmt.Sprintf(
		"NEVERBE: Got it, %s. Order #%s is confirmed (Total: %s). We'll update you once it ships.",
		resolveCustomerName(o.Customer),
		formatOrderDisplayID(o.OrderID),
		formatLKR(o.Total),
	)
}

// SendOrderConfirmationSMS dispatches the order confirmation SMS and returns the rendered text.
func (m *MessagingService) SendOrderConfirmationSMS(ctx context.Context, o domain.Order) (string, error) {
	if o.Customer == nil {
		return "", nil
	}
	phone := FormatPhoneForSMS(firstNonEmpty(o.Customer.Phone, o.Customer.ShippingPhone))
	if phone == "" {
		return "", nil
	}
	body := BuildOrderConfirmationSMS(o)
	return body, m.SendSMS(ctx, phone, body)
}

// DefaultReviewURL is the branded shortlink redirecting to the NEVERBE Google review form.
const DefaultReviewURL = "https://neverbe.lk/review"

// BuildOrderStatusSMS returns the single-language English order status SMS.
func BuildOrderStatusSMS(o domain.Order, newStatus string) string {
	return buildOrderStatusSMS(o, newStatus, DefaultReviewURL)
}

func buildOrderStatusSMS(o domain.Order, newStatus, reviewURL string) string {
	name := resolveCustomerFirstName(o.Customer)
	orderID := formatOrderDisplayID(o.OrderID)
	statusUpper := strings.ToUpper(strings.TrimSpace(newStatus))

	switch statusUpper {
	case "PROCESSING":
		return fmt.Sprintf("NEVERBE: Hi %s, your order #%s is confirmed and being packed. We'll send your tracking number once shipped.", name, orderID)
	case "SHIPPED":
		msg := fmt.Sprintf("NEVERBE: Good news %s! Your order #%s has been shipped.", name, orderID)
		tracking := strings.TrimSpace(o.TrackingNumber)
		courier := strings.TrimSpace(o.Courier)
		if tracking != "" && courier != "" {
			msg += fmt.Sprintf(" %s Tracking: %s.", courier, tracking)
		} else if tracking != "" {
			msg += fmt.Sprintf(" Tracking: %s.", tracking)
		}
		return msg
	case "DELIVERED":
		link := strings.TrimSpace(reviewURL)
		if link == "" {
			link = DefaultReviewURL
		}
		return fmt.Sprintf("NEVERBE: Hi %s, your order #%s has been delivered! Loved your order? Review us on Google: %s", name, orderID, link)
	case "COMPLETED":
		msg := fmt.Sprintf("NEVERBE: Thank you %s! Your order #%s is now complete.", name, orderID)
		tracking := strings.TrimSpace(o.TrackingNumber)
		courier := strings.TrimSpace(o.Courier)
		if tracking != "" && courier != "" {
			msg += fmt.Sprintf(" %s Tracking: %s.", courier, tracking)
		} else if tracking != "" {
			msg += fmt.Sprintf(" Tracking: %s.", tracking)
		}
		return msg
	case "CANCELLED", "VOIDED":
		if o.RefundedAmount > 0 || o.PaidAmount > 0 {
			return fmt.Sprintf("NEVERBE: Hi %s, your order #%s has been cancelled and your refund is being processed. Questions? Call 070 520 8990.", name, orderID)
		}
		return fmt.Sprintf("NEVERBE: Hi %s, your order #%s has been cancelled. For details or assistance, call 070 520 8990.", name, orderID)
	case "REFUSED (RTO)", "REFUSED", "RTO":
		return fmt.Sprintf("NEVERBE: Hi %s, delivery for order #%s was returned to sender (RTO). To arrange redelivery or assistance, call 070 520 8990.", name, orderID)
	case "RETURNED":
		return fmt.Sprintf("NEVERBE: Hi %s, your return for order #%s has been processed. Call 070 520 8990 if you need any help.", name, orderID)
	default:
		return fmt.Sprintf("NEVERBE: Hi %s, your order #%s status has been updated to %s.", name, orderID, statusUpper)
	}
}

// BuildCreditNoteSMS returns the single-language English SMS for a refund / credit note issuance.
func BuildCreditNoteSMS(o domain.Order, cn domain.CreditNote) string {
	name := resolveCustomerFirstName(o.Customer)
	orderID := formatOrderDisplayID(o.OrderID)
	cnID := formatOrderDisplayID(cn.ID)
	method := formatRefundMethodLabel(cn.RefundMethod)
	if strings.EqualFold(cn.RefundMethod, domain.RefundMethodStoreCredit) {
		return fmt.Sprintf("NEVERBE: Hi %s, Store Credit %s for %s has been issued for order #%s. Present this reference in-store or contact 070 520 8990.", name, cnID, formatLKR(cn.Amount), orderID)
	}
	return fmt.Sprintf("NEVERBE: Hi %s, Credit Note %s for %s (%s) has been issued for order #%s. For assistance, call 070 520 8990.", name, cnID, formatLKR(cn.Amount), method, orderID)
}

// BuildExchangeSMS returns the single-language English SMS for a processed exchange.
func BuildExchangeSMS(o domain.Order, ex domain.ExchangeRecord, cn *domain.CreditNote, ebillURL string) string {
	name := resolveCustomerFirstName(o.Customer)
	orderID := formatOrderDisplayID(o.OrderID)
	exID := formatOrderDisplayID(ex.ID)
	var settlement string
	if ex.PriceDifference > 0 {
		settlement = fmt.Sprintf(" Balance paid: %s.", formatLKR(ex.PriceDifference))
	} else if ex.PriceDifference < 0 {
		amt := -ex.PriceDifference
		if cn != nil && cn.ID != "" {
			settlement = fmt.Sprintf(" %s issued (%s: %s).", formatRefundMethodLabel(cn.RefundMethod), formatOrderDisplayID(cn.ID), formatLKR(amt))
		} else {
			settlement = fmt.Sprintf(" Refund/Credit: %s.", formatLKR(amt))
		}
	}
	link := strings.TrimSpace(ebillURL)
	if link != "" {
		return fmt.Sprintf("NEVERBE: Hi %s, Exchange %s for order #%s is complete.%s View receipt: %s", name, exID, orderID, settlement, link)
	}
	return fmt.Sprintf("NEVERBE: Hi %s, Exchange %s for order #%s is complete.%s", name, exID, orderID, settlement)
}

func formatRefundMethodLabel(method string) string {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case domain.RefundMethodBankTransfer:
		return "Bank Transfer"
	case domain.RefundMethodCardIPG:
		return "Card / IPG Refund"
	case domain.RefundMethodStoreCredit:
		return "Store Credit"
	default:
		return "Cash Refund"
	}
}

// SendOrderStatusSMS dispatches the order status SMS and returns the rendered text.
func (m *MessagingService) SendOrderStatusSMS(ctx context.Context, o domain.Order, newStatus string) (string, error) {
	if o.Customer == nil {
		return "", nil
	}
	phone := FormatPhoneForSMS(firstNonEmpty(o.Customer.Phone, o.Customer.ShippingPhone))
	if phone == "" {
		return "", nil
	}
	body := buildOrderStatusSMS(o, newStatus, m.reviewURL())
	return body, m.SendSMS(ctx, phone, body)
}

// BuildEBillSMS returns the single-language English eBill SMS.
func BuildEBillSMS(o domain.Order, ebillURL string) string {
	return fmt.Sprintf(
		"NEVERBE: Thank you for shopping with us! Order #%s (%s). View your eBill: %s",
		formatOrderDisplayID(o.OrderID),
		formatLKR(o.Total),
		strings.TrimSpace(ebillURL),
	)
}

// SendEBillSMS dispatches the POS eBill SMS and returns the rendered text.
func (m *MessagingService) SendEBillSMS(ctx context.Context, phone string, o domain.Order, ebillURL string) (string, error) {
	dest := FormatPhoneForSMS(phone)
	if dest == "" {
		return "", apperror.BadRequest("Valid phone number is required")
	}
	body := BuildEBillSMS(o, ebillURL)
	return body, m.SendSMS(ctx, dest, body)
}

// SendCheckoutOTPSMS dispatches a checkout verification code via SMS.
func (m *MessagingService) SendCheckoutOTPSMS(ctx context.Context, phone, code string) error {
	dest := FormatPhoneForSMS(phone)
	if dest == "" {
		return apperror.BadRequest("Invalid phone number")
	}
	return m.SendSMS(ctx, dest, fmt.Sprintf("NEVERBE: Your verification code is %s. Valid for 5 minutes.", strings.TrimSpace(code)))
}

// SendPasswordResetOTPSMS dispatches an admin/staff password reset code via SMS.
func (m *MessagingService) SendPasswordResetOTPSMS(ctx context.Context, phone, code string) error {
	dest := FormatPhoneForSMS(phone)
	if dest == "" {
		return apperror.BadRequest("Invalid phone number")
	}
	return m.SendSMS(ctx, dest, fmt.Sprintf("NEVERBE: Your password reset verification code is %s. Valid for 5 minutes.", strings.TrimSpace(code)))
}
