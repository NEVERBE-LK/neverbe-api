package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"server/internal/apperror"
	"server/internal/domain"
	"server/internal/repository"
	"strconv"
	"strings"
	"time"
)

// ==================== IPG Initiation, Verification & Settlement ====================

func fillIPGCustomerDefaults(c *domain.Customer, firstName, lastName, email, phone, address, city *string) {
	if c == nil {
		return
	}
	parts := strings.Fields(strings.TrimSpace(c.Name))
	if firstName != nil && strings.TrimSpace(*firstName) == "" && len(parts) > 0 {
		*firstName = parts[0]
	}
	if lastName != nil && strings.TrimSpace(*lastName) == "" {
		if len(parts) > 1 {
			*lastName = strings.Join(parts[1:], " ")
		} else if len(parts) == 1 {
			*lastName = parts[0]
		}
	}
	if email != nil && strings.TrimSpace(*email) == "" {
		*email = c.Email
	}
	if phone != nil && strings.TrimSpace(*phone) == "" {
		*phone = firstNonEmpty(c.Phone, c.ShippingPhone)
	}
	if address != nil && strings.TrimSpace(*address) == "" {
		*address = firstNonEmpty(c.Address, c.ShippingAddress)
	}
	if city != nil && strings.TrimSpace(*city) == "" {
		*city = firstNonEmpty(c.City, c.ShippingCity)
	}
}

func orderBlockedForPayment(o *domain.Order) bool {
	return strings.EqualFold(o.Status, domain.OrderStatusCancelled) ||
		strings.EqualFold(o.Status, domain.OrderStatusReturned) ||
		strings.EqualFold(o.Status, domain.OrderStatusRefusedRTO) ||
		strings.EqualFold(o.PaymentStatus, domain.PaymentStatusVoided) ||
		strings.EqualFold(o.PaymentStatus, domain.PaymentStatusRefunded)
}

// ResolvePayHereInitiation validates an order (or -FEE high-risk COD delivery prepayment)
// and enforces the authoritative PayHere charge amount from the database.
func (s *WebCheckoutService) ResolvePayHereInitiation(ctx context.Context, req PayHereInitiateRequest) (PayHereInitiateRequest, error) {
	if err := s.requireRepos(); err != nil {
		return req, err
	}
	req.OrderID = strings.TrimSpace(req.OrderID)
	if req.OrderID == "" {
		return req, apperror.BadRequest("Order ID is required")
	}
	if strings.HasSuffix(req.OrderID, "-FEE") {
		parentID := strings.TrimSuffix(req.OrderID, "-FEE")
		o, err := s.orderRepo.FindOrderByRef(ctx, parentID, false, "")
		if errors.Is(err, sql.ErrNoRows) {
			return req, apperror.NotFound("Order not found")
		}
		if err != nil {
			return req, apperror.Internal("Failed to load order", err)
		}
		if !isCODOrder(*o) {
			return req, apperror.BadRequest("Delivery fee prepayment is only valid for COD orders")
		}
		if o.DeliveryFeePrepaid {
			return req, apperror.BadRequest("Delivery fee has already been paid")
		}
		if orderBlockedForPayment(o) {
			return req, apperror.BadRequest("Order is no longer eligible for payment")
		}
		if o.ShippingFee <= 0 {
			return req, apperror.BadRequest("Order has no delivery fee to prepay")
		}
		req.Amount = fmt.Sprintf("%.2f", o.ShippingFee)
		if strings.TrimSpace(req.Items) == "" {
			req.Items = fmt.Sprintf("Delivery Prepayment Fee for Order #%s", o.OrderID)
		}
		fillIPGCustomerDefaults(o.Customer, &req.FirstName, &req.LastName, &req.Email, &req.Phone, &req.Address, &req.City)
		return req, nil
	}

	o, err := s.orderRepo.FindOrderByRef(ctx, req.OrderID, false, "")
	if errors.Is(err, sql.ErrNoRows) {
		return req, apperror.NotFound("Order not found")
	}
	if err != nil {
		return req, apperror.Internal("Failed to load order", err)
	}
	if !isPayHereOrder(*o) {
		return req, apperror.BadRequest("Order payment method is not PayHere")
	}
	if strings.EqualFold(o.PaymentStatus, domain.PaymentStatusPaid) {
		return req, apperror.BadRequest("Order is already paid")
	}
	if orderBlockedForPayment(o) || o.Total <= 0 {
		return req, apperror.BadRequest("Order is not eligible for payment")
	}
	req.Amount = fmt.Sprintf("%.2f", o.Total)
	req.Items = fmt.Sprintf("%d Products", maxInt(1, len(o.Items)))
	fillIPGCustomerDefaults(o.Customer, &req.FirstName, &req.LastName, &req.Email, &req.Phone, &req.Address, &req.City)
	return req, nil
}

// ResolveKokoInitiation validates a Koko order and enforces the authoritative charge amount from DB.
func (s *WebCheckoutService) ResolveKokoInitiation(ctx context.Context, req KokoInitiateRequest) (KokoInitiateRequest, error) {
	if err := s.requireRepos(); err != nil {
		return req, err
	}
	req.OrderID = strings.TrimSpace(req.OrderID)
	if req.OrderID == "" {
		return req, apperror.BadRequest("Order ID is required")
	}
	o, err := s.orderRepo.FindOrderByRef(ctx, req.OrderID, false, "")
	if errors.Is(err, sql.ErrNoRows) {
		return req, apperror.NotFound("Order not found")
	}
	if err != nil {
		return req, apperror.Internal("Failed to load order", err)
	}
	if !isKokoOrder(*o) {
		return req, apperror.BadRequest("Order payment method is not Koko")
	}
	if strings.EqualFold(o.PaymentStatus, domain.PaymentStatusPaid) {
		return req, apperror.BadRequest("Order is already paid")
	}
	if orderBlockedForPayment(o) || o.Total <= 0 {
		return req, apperror.BadRequest("Order is not eligible for payment")
	}
	req.Amount = fmt.Sprintf("%.2f", o.Total)
	if strings.TrimSpace(req.Description) == "" {
		req.Description = fmt.Sprintf("%d products", maxInt(1, len(o.Items)))
	}
	fillIPGCustomerDefaults(o.Customer, &req.FirstName, &req.LastName, &req.Email, nil, nil, nil)
	return req, nil
}

// VerifyAndSettleKokoOrder checks Koko's orderView API for a Koko order and settles it
// if Koko confirms SUCCESS/APPROVED/COMPLETED.
func (s *WebCheckoutService) VerifyAndSettleKokoOrder(ctx context.Context, ipg *IPGService, orderID string) (map[string]any, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	orderID = strings.TrimSpace(orderID)
	if orderID == "" {
		return nil, apperror.BadRequest("Order ID is required")
	}
	o, err := s.orderRepo.FindOrderByRef(ctx, orderID, false, "")
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Order not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load order", err)
	}
	if !isKokoOrder(*o) {
		return nil, apperror.BadRequest("Order payment method is not Koko")
	}
	if strings.EqualFold(o.PaymentStatus, domain.PaymentStatusPaid) {
		return map[string]any{
			"orderId":       o.OrderID,
			"paid":          true,
			"paymentStatus": o.PaymentStatus,
			"status":        o.Status,
			"trnId":         o.PaymentID,
			"alreadyPaid":   true,
		}, nil
	}
	if orderBlockedForPayment(o) {
		return map[string]any{
			"orderId":       o.OrderID,
			"paid":          false,
			"paymentStatus": o.PaymentStatus,
			"status":        o.Status,
		}, nil
	}

	res, err := ipg.VerifyKokoOrderViaAPI(ctx, o.OrderID)
	if err != nil {
		return nil, err
	}
	trnID := firstNonEmpty(strings.TrimSpace(res.TrnID), o.PaymentID)
	if IsKokoSuccessStatus(res.Status) {
		if err := s.HandlePaymentSuccess(ctx, o.OrderID, trnID, "Paid"); err != nil {
			return nil, err
		}
		return map[string]any{
			"orderId":       o.OrderID,
			"paid":          true,
			"paymentStatus": domain.PaymentStatusPaid,
			"status":        domain.OrderStatusProcessing,
			"trnId":         trnID,
			"kokoStatus":    res.Status,
		}, nil
	}
	if IsKokoFailedStatus(res.Status) {
		if err := s.HandlePaymentSuccess(ctx, o.OrderID, trnID, "Failed"); err != nil {
			return nil, err
		}
		return map[string]any{
			"orderId":       o.OrderID,
			"paid":          false,
			"paymentStatus": domain.PaymentStatusFailed,
			"status":        o.Status,
			"trnId":         trnID,
			"kokoStatus":    res.Status,
		}, nil
	}
	return map[string]any{
		"orderId":       o.OrderID,
		"paid":          false,
		"paymentStatus": o.PaymentStatus,
		"status":        o.Status,
		"trnId":         trnID,
		"kokoStatus":    res.Status,
	}, nil
}

// ConfirmPayHerePayment verifies PayHere webhook amount and currency match the persisted order before settlement.
func (s *WebCheckoutService) ConfirmPayHerePayment(ctx context.Context, orderID, paymentID, paidAmountStr, currency string) error {
	if err := s.requireRepos(); err != nil {
		return err
	}
	if cur := strings.TrimSpace(currency); cur != "" && !strings.EqualFold(cur, "LKR") {
		return apperror.BadRequest("Invalid payment currency")
	}
	paidAmt, err := strconv.ParseFloat(strings.TrimSpace(paidAmountStr), 64)
	if err != nil || paidAmt <= 0 {
		return apperror.BadRequest("Invalid PayHere payment amount")
	}
	lookupID := strings.TrimSuffix(strings.TrimSpace(orderID), "-FEE")
	o, err := s.orderRepo.FindOrderByRef(ctx, lookupID, false, "")
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Order not found")
	}
	if err != nil {
		return apperror.Internal("Failed to verify order amount", err)
	}
	expectedAmt := o.Total
	if strings.HasSuffix(orderID, "-FEE") {
		expectedAmt = o.ShippingFee
	}
	if math.Abs(round2(paidAmt)-round2(expectedAmt)) > 0.01 {
		if s.notifRepo != nil {
			_ = s.notifRepo.CreateERPNotification(ctx, "PAYMENT_ALERT", "PayHere Amount Mismatch",
				fmt.Sprintf("Rejected PayHere notification for #%s: expected LKR %.2f, got LKR %.2f (Ref: %s).", strings.ToUpper(o.OrderID), expectedAmt, paidAmt, paymentID),
				map[string]any{"orderId": o.OrderID, "expectedAmount": expectedAmt, "paidAmount": paidAmt, "paymentId": paymentID})
		}
		return apperror.BadRequest("PayHere payment amount does not match order total")
	}
	return s.HandlePaymentSuccess(ctx, orderID, paymentID, "Paid")
}

func (s *WebCheckoutService) HandlePaymentSuccess(ctx context.Context, orderID, paymentID, status string) error {
	if err := s.requireRepos(); err != nil {
		return err
	}
	if strings.HasSuffix(orderID, "-FEE") {
		parentID := strings.TrimSuffix(orderID, "-FEE")
		if !strings.EqualFold(status, "Paid") {
			o, err := s.orderRepo.FindOrderByRef(ctx, parentID, false, "")
			if errors.Is(err, sql.ErrNoRows) {
				return apperror.NotFound("Order not found")
			}
			if err != nil {
				return apperror.Internal("Failed to load order", err)
			}
			if s.notifRepo != nil && !o.DeliveryFeePrepaid {
				_ = s.notifRepo.CreateERPNotification(ctx, "PAYMENT_ALERT", "Prepaid Delivery Fee Failed",
					fmt.Sprintf("Prepaid delivery fee payment attempt failed for COD order #%s (Ref: %s).", strings.ToUpper(o.OrderID), paymentID),
					map[string]any{"orderId": o.OrderID, "paymentStatus": o.PaymentStatus, "paymentId": paymentID})
			}
			return nil
		}
		updated, newlyPrepaid, err := s.orderRepo.MarkDeliveryFeePrepaidTx(ctx, parentID, paymentID)
		if errors.Is(err, sql.ErrNoRows) {
			return apperror.NotFound("Order not found")
		}
		if err != nil {
			return apperror.Internal("Failed to mark delivery fee prepaid", err)
		}
		go s.SendOrderConfirmation(updated.OrderID)
		if newlyPrepaid && s.notifRepo != nil {
			custName := "Customer"
			if updated.Customer != nil && updated.Customer.Name != "" {
				custName = updated.Customer.Name
			}
			_ = s.notifRepo.CreateERPNotification(ctx, "ORDER", "New COD Order (Prepaid Fee Paid)",
				fmt.Sprintf("Order #%s confirmed (Delivery Fee Paid) by %s.", strings.ToUpper(updated.OrderID), custName),
				map[string]any{
					"orderId": updated.OrderID, "paymentStatus": updated.PaymentStatus, "paymentMethod": "COD",
					"paymentMethodId": "PM-001", "status": updated.Status, "total": updated.Total, "customerName": custName,
				})
		}
		return nil
	}

	updated, newlyPaid, err := s.orderRepo.UpdateOrderPaymentTx(ctx, orderID, paymentID, status)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Order not found")
	}
	if err != nil {
		return apperror.Internal("Failed to update order payment status", err)
	}
	if strings.EqualFold(status, "Paid") {
		go s.SendOrderConfirmation(updated.OrderID)
		if newlyPaid {
			s.notifyNewOrder(updated, true, false)
		}
	} else if strings.EqualFold(status, "Failed") && s.notifRepo != nil {
		_ = s.notifRepo.CreateERPNotification(ctx, "PAYMENT_ALERT", "Online Payment Failed",
			fmt.Sprintf("IPG payment attempt failed for order #%s (Ref: %s).", strings.ToUpper(updated.OrderID), paymentID),
			map[string]any{"orderId": updated.OrderID, "paymentStatus": updated.PaymentStatus, "paymentId": paymentID})
	}
	return nil
}

func (s *WebCheckoutService) TriggerCODNotifications(ctx context.Context, orderID, captchaToken string) (string, error) {
	if err := s.requireRepos(); err != nil {
		return "", err
	}
	if s.cfg.RecaptchaSecretKey != "" && !s.VerifyCaptcha(ctx, captchaToken) {
		return "", apperror.BadRequest("Security verification failed")
	}
	o, err := s.orderRepo.FindOrderByRef(ctx, orderID, false, "")
	if errors.Is(err, sql.ErrNoRows) {
		return "", apperror.NotFound("Order not found")
	}
	if err != nil {
		return "", apperror.Internal("Failed to load order", err)
	}
	if isCODOrder(*o) && strings.EqualFold(o.RiskStatus, "HIGH_RISK") && !o.DeliveryFeePrepaid {
		return "Notifications deferred due to high risk", nil
	}
	s.SendOrderConfirmation(o.OrderID)
	return "Notifications sent successfully", nil
}

func (s *WebCheckoutService) notifyNewOrder(o *domain.Order, isPaid, isCOD bool) {
	if s.notifRepo == nil || o == nil {
		return
	}
	custName := "Guest"
	if o.Customer != nil && o.Customer.Name != "" {
		custName = o.Customer.Name
	}
	pMethod := o.PaymentMethod
	if pMethod == "" {
		if isCOD {
			pMethod = "COD"
		} else if strings.EqualFold(o.PaymentMethodID, "PM-006") {
			pMethod = "Koko"
		} else {
			pMethod = "PayHere"
		}
	}
	title := "New Website Order (COD)"
	if isPaid {
		title = fmt.Sprintf("New Website Order (Paid - %s)", pMethod)
	}
	_ = s.notifRepo.CreateERPNotification(context.Background(), "ORDER", title,
		fmt.Sprintf("Order #%s placed via %s by %s.", strings.ToUpper(o.OrderID), pMethod, custName),
		map[string]any{
			"orderId": o.OrderID, "paymentStatus": o.PaymentStatus, "paymentMethod": pMethod,
			"paymentMethodId": o.PaymentMethodID, "status": o.Status, "total": o.Total, "customerName": custName,
		})
}

func (s *WebCheckoutService) SendOrderConfirmation(orderRef string) {
	if s.msg == nil || s.orderRepo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	o, err := s.orderRepo.FindOrderByRef(ctx, orderRef, false, "")
	if err != nil || o.Customer == nil {
		return
	}

	if phone := FormatPhoneForSMS(firstNonEmpty(o.Customer.Phone, o.Customer.ShippingPhone)); phone != "" {
		body := BuildOrderConfirmationSMS(*o)
		dedupeKey := repository.NotificationDedupeKey("sms_confirm", o.OrderID)
		if claimRef, claimed, err := s.orderRepo.ClaimNotification(ctx, o.OrderID, "sms_confirm", phone, body, o.OrderID, dedupeKey); err == nil && claimed {
			finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := s.msg.SendSMS(ctx, phone, body); err != nil {
				_ = s.orderRepo.FinalizeNotificationClaim(finalCtx, claimRef, "FAILED", "")
			} else {
				_ = s.orderRepo.FinalizeNotificationClaim(finalCtx, claimRef, "SENT", body)
			}
			finalCancel()
		}
	}
	if email := strings.TrimSpace(o.Customer.Email); email != "" {
		subject, html, renderErr := s.msg.RenderOrderConfirmationEmail(*o)
		if renderErr == nil {
			summary := fmt.Sprintf("LKR %.2f", o.Total)
			dedupeKey := repository.NotificationDedupeKey("email_confirm", o.OrderID)
			if claimRef, claimed, err := s.orderRepo.ClaimNotification(ctx, o.OrderID, "email_confirm", email, summary, o.OrderID, dedupeKey); err == nil && claimed {
				finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
				if err := s.msg.SendEmail(ctx, []string{email}, subject, html); err != nil {
					_ = s.orderRepo.FinalizeNotificationClaim(finalCtx, claimRef, "FAILED", "")
				} else {
					_ = s.orderRepo.FinalizeNotificationClaim(finalCtx, claimRef, "SENT", summary)
				}
				finalCancel()
			}
		}
	}
}
