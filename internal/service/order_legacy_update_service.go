package service

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"server/internal/apperror"
	"server/internal/domain"
	"server/internal/repository"
	"strings"
	"time"
)

// ==================== Legacy Backwards-Compatible UpdateOrder Bridge ====================

// UpdateOrderPayload mirrors legacy ERP PUT /api/v1/erp/orders/:orderId and PATCH /:orderId/tracking.
type UpdateOrderPayload struct {
	PaymentStatus        string                `json:"paymentStatus"`
	Status               string                `json:"status"`
	StockID              string                `json:"stockId"`
	Customer             *domain.Customer      `json:"customer"`
	Items                []domain.OrderItem    `json:"items"`
	PaymentReceived      []domain.OrderPayment `json:"paymentReceived"`
	Total                *float64              `json:"total"`
	Discount             *float64              `json:"discount"`
	ShippingFee          *float64              `json:"shippingFee"`
	Fee                  *float64              `json:"fee"`
	TransactionFeeCharge *float64              `json:"transactionFeeCharge"`
	TrackingNumber       *string               `json:"trackingNumber"`
	Courier              *string               `json:"courier"`
	EstimatedDelivery    *string               `json:"estimatedDelivery"`
	Restocked            *bool                 `json:"restocked"`
	ReturnReason         *string               `json:"returnReason"`
	ReturnNotes          *string               `json:"returnNotes"`
	DeliveryFeePrepaid   *bool                 `json:"deliveryFeePrepaid"`
	DeliveryFeeTxnID     *string               `json:"deliveryFeeTxnId"`
	SendNotification     bool                  `json:"sendNotification"`
}

// UpdateOrder routes legacy PUT/PATCH calls through the canonical state machine & immutability rules.
func (s *OrderService) UpdateOrder(ctx context.Context, orderID string, p UpdateOrderPayload, actor domain.OrderActor) error {
	existing, err := s.GetOrder(ctx, orderID)
	if err != nil {
		return err
	}
	if domain.NormalizePaymentStatus(existing.PaymentStatus) == domain.PaymentStatusRefunded {
		return apperror.BadRequest(fmt.Sprintf("Order #%s is already refunded and locked", orderID))
	}

	isEditingItems := p.Items != nil && !equalJSON(p.Items, existing.Items)
	isEditingCustomer := p.Customer != nil && !equalJSON(p.Customer, existing.Customer)

	if isEditingCustomer {
		if _, err := s.UpdateOrderCustomer(ctx, orderID, p.Customer, nil, actor); err != nil {
			return err
		}
	}
	if isEditingItems {
		if _, err := s.UpdateOrderItems(ctx, orderID, p.Items, p.ShippingFee, p.Discount, actor); err != nil {
			return err
		}
	}

	// Reload after customer/item edits
	if isEditingCustomer || isEditingItems {
		existing, err = s.GetOrder(ctx, orderID)
		if err != nil {
			return err
		}
	}

	targetStatus := domain.NormalizeOrderStatus(existing.Status)
	if strings.TrimSpace(p.Status) != "" {
		targetStatus = domain.NormalizeOrderStatus(p.Status)
	}
	targetPay := domain.NormalizePaymentStatus(existing.PaymentStatus)
	if strings.TrimSpace(p.PaymentStatus) != "" {
		targetPay = domain.NormalizePaymentStatus(p.PaymentStatus)
	}
	curStatus := domain.NormalizeOrderStatus(existing.Status)
	curPay := domain.NormalizePaymentStatus(existing.PaymentStatus)

	// Handle payment settlement if payment status transitioned to Paid or Failed
	if targetPay == domain.PaymentStatusPaid && curPay != domain.PaymentStatusPaid {
		bal := math.Round(math.Max(0, existing.Total-existing.PaidAmount)*100) / 100
		if bal > 0 {
			autoAdv := false
			if _, err := s.RecordPayment(ctx, orderID, RecordPaymentRequest{
				Amount:            bal,
				PaymentMethod:     existing.PaymentMethod,
				PaymentMethodID:   existing.PaymentMethodID,
				PaymentType:       "COD_SETTLEMENT",
				AutoAdvanceStatus: &autoAdv,
			}, actor); err != nil {
				return err
			}
			existing, _ = s.GetOrder(ctx, orderID)
		}
	} else if targetPay == domain.PaymentStatusFailed && curPay != domain.PaymentStatusFailed {
		if _, err := s.RecordPayment(ctx, orderID, RecordPaymentRequest{
			MarkPaymentFailed: true,
		}, actor); err != nil {
			return err
		}
	}

	// Handle status change via canonical lifecycle methods
	if targetStatus != curStatus {
		switch targetStatus {
		case domain.OrderStatusProcessing:
			_, err = s.ConfirmOrder(ctx, orderID, ConfirmOrderInput{
				OverrideHighRisk: true,
				Reason:           "Confirmed via ERP order update",
				SendNotification: p.SendNotification,
			}, actor)
			return err
		case domain.OrderStatusShipped:
			courier, tracking, est := existing.Courier, existing.TrackingNumber, existing.EstimatedDelivery
			if p.Courier != nil {
				courier = *p.Courier
			}
			if p.TrackingNumber != nil {
				tracking = *p.TrackingNumber
			}
			if p.EstimatedDelivery != nil {
				est = *p.EstimatedDelivery
			}
			_, err = s.ShipOrder(ctx, orderID, ShipOrderInput{
				Courier:           courier,
				TrackingNumber:    tracking,
				EstimatedDelivery: est,
				SendNotification:  p.SendNotification,
			}, actor)
			return err
		case domain.OrderStatusDelivered:
			_, err = s.DeliverOrder(ctx, orderID, DeliverOrderInput{
				SendNotification: p.SendNotification,
			}, actor)
			return err
		case domain.OrderStatusCompleted:
			// Support legacy direct Processing -> Completed calls ONLY if courier & tracking are provided by advancing through Shipped -> Delivered -> Completed cleanly
			if curStatus == domain.OrderStatusProcessing && !domain.IsStoreOrder(existing.From) {
				courier, tracking, est := existing.Courier, existing.TrackingNumber, existing.EstimatedDelivery
				if p.Courier != nil {
					courier = *p.Courier
				}
				if p.TrackingNumber != nil {
					tracking = *p.TrackingNumber
				}
				if p.EstimatedDelivery != nil {
					est = *p.EstimatedDelivery
				}
				if strings.TrimSpace(courier) == "" || strings.TrimSpace(tracking) == "" {
					return apperror.BadRequest("Cannot ship/complete order: Courier and Waybill Tracking Number are required.")
				}
				_, err = s.ShipOrder(ctx, orderID, ShipOrderInput{
					Courier:           courier,
					TrackingNumber:    tracking,
					EstimatedDelivery: est,
					SendNotification:  p.SendNotification,
				}, actor)
				return err
			}
			_, err = s.CompleteOrder(ctx, orderID, CompleteOrderInput{
				SendNotification: p.SendNotification,
			}, actor)
			return err
		case domain.OrderStatusCancelled:
			reason := "Cancelled via ERP"
			notes := ""
			if p.ReturnReason != nil && strings.TrimSpace(*p.ReturnReason) != "" {
				reason = *p.ReturnReason
			}
			if p.ReturnNotes != nil {
				notes = *p.ReturnNotes
			}
			_, _, err = s.CancelOrder(ctx, orderID, CancelOrderRequest{
				Reason:           reason,
				Notes:            notes,
				Restock:          p.Restocked,
				SendNotification: p.SendNotification,
			}, actor)
			return err
		case domain.OrderStatusRefusedRTO:
			reason := "Refused by customer (RTO)"
			notes := ""
			if p.ReturnReason != nil && strings.TrimSpace(*p.ReturnReason) != "" {
				reason = *p.ReturnReason
			}
			if p.ReturnNotes != nil {
				notes = *p.ReturnNotes
			}
			_, _, _, err = s.ProcessReturn(ctx, orderID, ProcessReturnRequest{
				ReturnType:       "RTO",
				Reason:           reason,
				Notes:            notes,
				SendNotification: p.SendNotification,
			}, actor)
			return err
		case domain.OrderStatusReturned:
			reason := "Customer return"
			notes := ""
			if p.ReturnReason != nil && strings.TrimSpace(*p.ReturnReason) != "" {
				reason = *p.ReturnReason
			}
			if p.ReturnNotes != nil {
				notes = *p.ReturnNotes
			}
			_, _, _, err = s.ProcessReturn(ctx, orderID, ProcessReturnRequest{
				ReturnType:       "CUSTOMER_RETURN",
				Reason:           reason,
				Notes:            notes,
				SendNotification: p.SendNotification,
			}, actor)
			return err
		default:
			return apperror.BadRequest(fmt.Sprintf("Unsupported target status: %s", targetStatus))
		}
	}

	// If only tracking fields were updated without changing status
	if p.Courier != nil || p.TrackingNumber != nil || p.EstimatedDelivery != nil {
		courier, tracking, est := existing.Courier, existing.TrackingNumber, existing.EstimatedDelivery
		if p.Courier != nil {
			courier = *p.Courier
		}
		if p.TrackingNumber != nil {
			tracking = *p.TrackingNumber
		}
		if p.EstimatedDelivery != nil {
			est = *p.EstimatedDelivery
		}
		_, err = s.repo.TransitionOrderStatusTx(ctx, orderID, repository.TransitionOrderStatusInput{
			TargetStatus:      curStatus,
			ActionType:        "TRACKING_UPDATED",
			Courier:           courier,
			TrackingNumber:    tracking,
			EstimatedDelivery: est,
			Notes:             "Courier / tracking details updated",
		}, actor)
		return classifyOrderRepoError(err, "Failed to update tracking details")
	}

	return nil
}

// ==================== Deduplicated Lifecycle Customer Notifications ====================

func (s *OrderService) dispatchOrderStatusNotification(orderRef, newStatus string) {
	if s.msg == nil || s.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	order, err := s.repo.FindOrderByRef(ctx, orderRef, false, "")
	if err != nil || order.Customer == nil {
		return
	}
	statusUpper := strings.ToUpper(strings.TrimSpace(newStatus))

	if email := strings.TrimSpace(order.Customer.Email); email != "" {
		subject, html, renderErr := s.msg.RenderOrderStatusEmail(*order, statusUpper)
		if renderErr == nil {
			msgHash := sha256Hex("ORDER_STATUS_EMAIL|" + order.OrderID + "|" + strings.ToLower(email) + "|" + subject + "|" + html)
			dedupeKey := repository.NotificationDedupeKey("ORDER_STATUS_EMAIL", order.OrderID, strings.ToLower(email), statusUpper, subject)
			if claimRef, claimed, err := s.repo.ClaimNotification(ctx, order.OrderID, "ORDER_STATUS_EMAIL", email, statusUpper, msgHash, dedupeKey); err == nil && claimed {
				finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
				if err := s.msg.SendEmail(ctx, []string{email}, subject, html); err != nil {
					_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "FAILED", "")
				} else {
					_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "SENT", statusUpper)
				}
				finalCancel()
			}
		}
	}
	if phone := FormatPhoneForSMS(firstNonEmpty(order.Customer.Phone, order.Customer.ShippingPhone)); phone != "" {
		body := BuildOrderStatusSMS(*order, statusUpper)
		msgHash := sha256Hex("ORDER_STATUS_SMS|" + order.OrderID + "|" + phone + "|" + body)
		dedupeKey := repository.NotificationDedupeKey("ORDER_STATUS_SMS", order.OrderID, phone, statusUpper, body)
		if claimRef, claimed, err := s.repo.ClaimNotification(ctx, order.OrderID, "ORDER_STATUS_SMS", phone, body, msgHash, dedupeKey); err == nil && claimed {
			finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := s.msg.SendSMS(ctx, phone, body); err != nil {
				_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "FAILED", "")
			} else {
				_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "SENT", body)
			}
			finalCancel()
		}
	}
}

func (s *OrderService) dispatchCreditNoteNotification(orderRef string, cn domain.CreditNote) {
	if s.msg == nil || s.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	order, err := s.repo.FindOrderByRef(ctx, orderRef, false, "")
	if err != nil || order.Customer == nil {
		return
	}

	if email := strings.TrimSpace(order.Customer.Email); email != "" {
		subject, html, renderErr := s.msg.RenderCreditNoteEmail(*order, cn)
		if renderErr == nil {
			msgHash := sha256Hex("CREDIT_NOTE_EMAIL|" + cn.ID + "|" + strings.ToLower(email))
			dedupeKey := repository.NotificationDedupeKey("CREDIT_NOTE_EMAIL", order.OrderID, cn.ID, strings.ToLower(email))
			if claimRef, claimed, err := s.repo.ClaimNotification(ctx, order.OrderID, "CREDIT_NOTE_EMAIL", email, cn.ID, msgHash, dedupeKey); err == nil && claimed {
				finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
				if err := s.msg.SendEmail(ctx, []string{email}, subject, html); err != nil {
					_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "FAILED", "")
				} else {
					_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "SENT", subject)
				}
				finalCancel()
			}
		}
	}
	if phone := FormatPhoneForSMS(firstNonEmpty(order.Customer.Phone, order.Customer.ShippingPhone)); phone != "" {
		body := BuildCreditNoteSMS(*order, cn)
		msgHash := sha256Hex("CREDIT_NOTE_SMS|" + cn.ID + "|" + phone)
		dedupeKey := repository.NotificationDedupeKey("CREDIT_NOTE_SMS", order.OrderID, cn.ID, phone)
		if claimRef, claimed, err := s.repo.ClaimNotification(ctx, order.OrderID, "CREDIT_NOTE_SMS", phone, body, msgHash, dedupeKey); err == nil && claimed {
			finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := s.msg.SendSMS(ctx, phone, body); err != nil {
				_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "FAILED", "")
			} else {
				_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "SENT", body)
			}
			finalCancel()
		}
	}
}

func (s *OrderService) dispatchExchangeNotification(orderRef string, ex domain.ExchangeRecord, cn *domain.CreditNote) {
	if s.msg == nil || s.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	order, err := s.repo.FindOrderByRef(ctx, orderRef, false, "")
	if err != nil || order.Customer == nil {
		return
	}

	ebillURL := strings.TrimRight(s.msg.webBaseURL(), "/") + "/ebill/" + url.PathEscape(order.OrderID)
	if email := strings.TrimSpace(order.Customer.Email); email != "" {
		subject, html, renderErr := s.msg.RenderExchangeEmail(*order, ex, cn)
		if renderErr == nil {
			msgHash := sha256Hex("EXCHANGE_EMAIL|" + ex.ID + "|" + strings.ToLower(email))
			dedupeKey := repository.NotificationDedupeKey("EXCHANGE_EMAIL", order.OrderID, ex.ID, strings.ToLower(email))
			if claimRef, claimed, err := s.repo.ClaimNotification(ctx, order.OrderID, "EXCHANGE_EMAIL", email, ex.ID, msgHash, dedupeKey); err == nil && claimed {
				finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
				if err := s.msg.SendEmail(ctx, []string{email}, subject, html); err != nil {
					_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "FAILED", "")
				} else {
					_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "SENT", subject)
				}
				finalCancel()
			}
		}
	}
	if phone := FormatPhoneForSMS(firstNonEmpty(order.Customer.Phone, order.Customer.ShippingPhone)); phone != "" {
		body := BuildExchangeSMS(*order, ex, cn, ebillURL)
		msgHash := sha256Hex("EXCHANGE_SMS|" + ex.ID + "|" + phone)
		dedupeKey := repository.NotificationDedupeKey("EXCHANGE_SMS", order.OrderID, ex.ID, phone)
		if claimRef, claimed, err := s.repo.ClaimNotification(ctx, order.OrderID, "EXCHANGE_SMS", phone, body, msgHash, dedupeKey); err == nil && claimed {
			finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := s.msg.SendSMS(ctx, phone, body); err != nil {
				_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "FAILED", "")
			} else {
				_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "SENT", body)
			}
			finalCancel()
		}
	}
}
