package service

import (
	"context"
	"fmt"
	"server/internal/apperror"
	"server/internal/repository"
	"strings"
	"time"
)

// ==================== ERP Communications & Manual Notifications ====================

func (s *WebCheckoutService) ListAllCommunications(ctx context.Context, page, size int, search string) ([]map[string]any, int, error) {
	if s.notifRepo == nil {
		return nil, 0, apperror.ServiceUnavailable("Database not configured")
	}
	list, total, err := s.notifRepo.ListAllNotificationsSent(ctx, page, size, search)
	if err != nil {
		return nil, 0, apperror.Internal("Failed to fetch communication logs", err)
	}
	return list, total, nil
}

func (s *WebCheckoutService) ListOrderNotificationLogs(ctx context.Context, orderID string) ([]map[string]any, error) {
	if s.notifRepo == nil {
		return nil, apperror.ServiceUnavailable("Database not configured")
	}
	list, err := s.notifRepo.ListNotificationsSentByOrder(ctx, orderID)
	if err != nil {
		return nil, apperror.Internal("Failed to load notification logs", err)
	}
	return list, nil
}

func (s *WebCheckoutService) SendManualNotification(ctx context.Context, orderID, notifType, content, subject, toOverride string) error {
	if s.msg == nil || s.orderRepo == nil {
		return apperror.ServiceUnavailable("Messaging or database not configured")
	}
	to := strings.TrimSpace(toOverride)
	if to == "" && orderID != "" {
		o, err := s.orderRepo.FindOrderByRef(ctx, orderID, false, "")
		if err != nil || o.Customer == nil {
			return apperror.NotFound("Order or customer contact not found")
		}
		if strings.EqualFold(notifType, "sms") {
			to = strings.TrimSpace(o.Customer.Phone)
		} else {
			to = strings.TrimSpace(o.Customer.Email)
		}
	}
	if to == "" {
		return apperror.BadRequest("Recipient contact not found")
	}

	trimmedOrder := strings.TrimSpace(orderID)
	trimmedContent := strings.TrimSpace(content)
	if trimmedContent == "" {
		return apperror.BadRequest("Message content is required")
	}

	switch strings.ToLower(strings.TrimSpace(notifType)) {
	case "sms":
		dest := FormatPhoneForSMS(to)
		if dest == "" {
			return apperror.BadRequest("Valid recipient phone number is required")
		}
		hashVal := sha256Hex("manual_sms|" + trimmedOrder + "|" + dest + "|" + trimmedContent)
		var dedupeKey string
		if trimmedOrder != "" {
			dedupeKey = repository.NotificationDedupeKey("manual_sms_order", trimmedOrder, dest, trimmedContent)
		} else {
			bucket := fmt.Sprintf("%d", time.Now().UTC().Unix()/300)
			dedupeKey = repository.NotificationDedupeKey("manual_sms_custom", bucket, dest, trimmedContent)
		}
		claimRef, claimed, err := s.orderRepo.ClaimNotification(ctx, trimmedOrder, "manual_sms", dest, trimmedContent, hashVal, dedupeKey)
		if err != nil {
			return apperror.Internal("Failed to queue SMS", err)
		}
		if !claimed {
			return apperror.BadRequest("This exact SMS message has already been sent.")
		}
		if err := s.msg.SendSMS(ctx, dest, trimmedContent); err != nil {
			finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = s.orderRepo.FinalizeNotificationClaim(finalCtx, claimRef, "FAILED", "")
			finalCancel()
			return apperror.Internal("Failed to send SMS", err)
		}
		finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = s.orderRepo.FinalizeNotificationClaim(finalCtx, claimRef, "SENT", trimmedContent)
		finalCancel()
	case "email":
		subj := strings.TrimSpace(subject)
		if subj == "" {
			if trimmedOrder != "" {
				subj = "Update regarding your order #" + strings.ToUpper(trimmedOrder)
			} else {
				subj = "Update from neverbe."
			}
		}
		dest := strings.ToLower(strings.TrimSpace(to))
		hashVal := sha256Hex("manual_email|" + trimmedOrder + "|" + dest + "|" + subj + "|" + trimmedContent)
		var dedupeKey string
		if trimmedOrder != "" {
			dedupeKey = repository.NotificationDedupeKey("manual_email_order", trimmedOrder, dest, subj, trimmedContent)
		} else {
			bucket := fmt.Sprintf("%d", time.Now().UTC().Unix()/300)
			dedupeKey = repository.NotificationDedupeKey("manual_email_custom", bucket, dest, subj, trimmedContent)
		}
		claimRef, claimed, err := s.orderRepo.ClaimNotification(ctx, trimmedOrder, "manual_email", to, trimmedContent, hashVal, dedupeKey)
		if err != nil {
			return apperror.Internal("Failed to queue email", err)
		}
		if !claimed {
			return apperror.BadRequest("This exact email message has already been sent.")
		}
		if err := s.msg.SendNotificationEmail(ctx, to, subj, trimmedContent); err != nil {
			finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = s.orderRepo.FinalizeNotificationClaim(finalCtx, claimRef, "FAILED", "")
			finalCancel()
			return apperror.Internal("Failed to send email", err)
		}
		finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = s.orderRepo.FinalizeNotificationClaim(finalCtx, claimRef, "SENT", trimmedContent)
		finalCancel()
	default:
		return apperror.BadRequest("Invalid notification type. Must be 'sms' or 'email'")
	}
	return nil
}
