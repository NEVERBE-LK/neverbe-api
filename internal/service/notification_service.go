package service

import (
	"context"
	"strings"

	"server/internal/apperror"
	"server/internal/domain"
	"server/internal/repository"
)

// NotificationService serves ERP notifications and POS pending order alerts.
type NotificationService struct {
	repo *repository.NotificationRepository
}

// NewNotificationService creates a NotificationService.
func NewNotificationService(repo *repository.NotificationRepository) *NotificationService {
	return &NotificationService{repo: repo}
}

func (s *NotificationService) ListERPNotifications(ctx context.Context, limit int) ([]domain.Notification, error) {
	if s.repo == nil {
		return nil, apperror.ServiceUnavailable("Database not configured")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	items, err := s.repo.ListERP(ctx, limit)
	if err != nil {
		return nil, apperror.Internal("Failed to load notifications", err)
	}
	return items, nil
}

func (s *NotificationService) MarkERPRead(ctx context.Context, id string, all bool) (string, error) {
	if s.repo == nil {
		return "", apperror.ServiceUnavailable("Database not configured")
	}
	if all {
		if err := s.repo.MarkAllERPRead(ctx); err != nil {
			return "", apperror.Internal("Failed to mark notifications as read", err)
		}
		return "All notifications marked as read", nil
	}
	if id == "" {
		return "", apperror.BadRequest("Missing ID or 'all' flag")
	}
	if err := s.repo.MarkERPRead(ctx, id); err != nil {
		return "", apperror.Internal("Failed to mark notification as read", err)
	}
	return "Notification marked as read", nil
}

func (s *NotificationService) DeleteERPNotifications(ctx context.Context, id string, all bool, readOnly bool) (string, error) {
	if s.repo == nil {
		return "", apperror.ServiceUnavailable("Database not configured")
	}
	trimmedID := strings.TrimSpace(id)
	if all {
		if _, err := s.repo.DeleteAllERPNotifications(ctx, false); err != nil {
			return "", apperror.Internal("Failed to clear notifications", err)
		}
		return "All notifications cleared", nil
	}
	if readOnly {
		if _, err := s.repo.DeleteAllERPNotifications(ctx, true); err != nil {
			return "", apperror.Internal("Failed to clear read notifications", err)
		}
		return "Read notifications cleared", nil
	}
	if trimmedID != "" {
		if err := s.repo.DeleteERPNotification(ctx, trimmedID); err != nil {
			return "", apperror.Internal("Failed to delete notification", err)
		}
		return "Notification deleted", nil
	}
	return "", apperror.BadRequest("Missing ID, 'all', or 'readOnly' flag")
}

func (s *NotificationService) CountProcessingOrders(ctx context.Context) (int, error) {
	if s.repo == nil {
		return 0, apperror.ServiceUnavailable("Database not configured")
	}
	count, err := s.repo.CountProcessingWebsiteOrders(ctx)
	if err != nil {
		return 0, apperror.Internal("Failed to count processing orders", err)
	}
	return count, nil
}
