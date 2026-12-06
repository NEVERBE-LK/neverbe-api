package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"server/internal/apperror"
	"server/internal/auth"
	"server/internal/domain"
	"server/internal/repository"
)

const orderExchangeMaxWorkingDays = 14

// OrderService handles ERP order querying, lifecycle state transitions, payments, returns/credit notes, exchanges, and notifications.
type OrderService struct {
	repo         *repository.OrderRepository
	settingsRepo *repository.SettingsRepository
	notifRepo    *repository.NotificationRepository
	msg          *MessagingService
	httpClient   *http.Client
}

// NewOrderService creates an OrderService.
func NewOrderService(
	repo *repository.OrderRepository,
	settingsRepo *repository.SettingsRepository,
	notifRepo *repository.NotificationRepository,
	msg *MessagingService,
) *OrderService {
	return &OrderService{
		repo:         repo,
		settingsRepo: settingsRepo,
		notifRepo:    notifRepo,
		msg:          msg,
		httpClient:   &http.Client{Timeout: 12 * time.Second},
	}
}

func (s *OrderService) requireRepo() error {
	if s.repo == nil {
		return apperror.ServiceUnavailable("Database not configured")
	}
	return nil
}

func classifyOrderRepoError(err error, fallback string) error {
	if err == nil {
		return nil
	}
	var appErr *apperror.AppError
	if errors.As(err, &appErr) {
		return appErr
	}
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Order not found")
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	for _, needle := range []string{
		"invalid website order transition",
		"invalid store order transition",
		"cannot mark order",
		"cannot record payment",
		"cannot be cancelled",
		"cannot be voided",
		"cannot be edited",
		"legally locked",
		"immutable paid invoice",
		"already paid/locked",
		"already has linked",
		"previous business day",
		"courier and tracking number are required",
		"must be positive",
		"must be greater than 0",
		"must contain at least one item",
		"exceeds remaining",
		"no remaining returnable",
		"was not found on order",
		"is not on order",
		"can only be recorded on",
		"can only be processed on",
		"can only be edited before",
		"refund amount",
		"insufficient stock",
		"bank account",
		"not found",
	} {
		if strings.Contains(lower, needle) {
			return apperror.BadRequest(msg)
		}
	}
	return apperror.Internal(fallback, err)
}

func (s *OrderService) ListOrders(ctx context.Context, f repository.OrderFilter) (domain.ListResult[domain.Order], error) {
	if err := s.requireRepo(); err != nil {
		return domain.ListResult[domain.Order]{}, err
	}
	list, total, err := s.repo.FindOrdersPaginated(ctx, f)
	if err != nil {
		return domain.ListResult[domain.Order]{}, apperror.Internal("Failed to fetch orders", err)
	}
	return domain.ListResult[domain.Order]{DataList: list, Total: total, RowCount: total}, nil
}

func (s *OrderService) GetOrder(ctx context.Context, orderID string) (*domain.Order, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	o, err := s.repo.FindOrderByRef(ctx, orderID, false, "")
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound(fmt.Sprintf("Order with ID %s not found", orderID))
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load order", err)
	}
	return o, nil
}

func (s *OrderService) CreateOrder(ctx context.Context, o domain.Order, actor domain.OrderActor) (*domain.Order, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(o.From) == "" {
		return nil, apperror.BadRequest("Order source (from) is required")
	}
	if len(o.Items) == 0 {
		return nil, apperror.BadRequest("Order must contain at least one item")
	}
	o.From = domain.NormalizeOrderSource(o.From)
	if strings.TrimSpace(o.StockID) == "" {
		o.StockID = s.repo.LookupOnlineStockRef(ctx)
	}
	if strings.TrimSpace(o.OrderID) == "" {
		if domain.IsStoreOrder(o.From) {
			o.OrderID = auth.NewRef("POS-", 8, true)
		} else {
			o.OrderID = auth.NewRef("ORD-", 8, true)
		}
	}
	if o.UserID == nil && actor.Ref != "" {
		u := actor.Ref
		o.UserID = &u
	}

	created, err := s.repo.CreateManualOrderTx(ctx, o, actor)
	if err != nil {
		return nil, classifyOrderRepoError(err, "Failed to create order")
	}

	if s.notifRepo != nil {
		custName := "Customer"
		if created.Customer != nil && strings.TrimSpace(created.Customer.Name) != "" {
			custName = created.Customer.Name
		}
		_ = s.notifRepo.CreateERPNotification(
			context.Background(),
			"ORDER",
			fmt.Sprintf("Manual %s Order Created", created.From),
			fmt.Sprintf("Order #%s (%s) created by %s for %s.", strings.ToUpper(created.OrderID), formatLKR(created.Total), firstNonEmpty(actor.Name, actor.Ref, "Staff"), custName),
			map[string]any{"orderId": created.OrderID, "from": created.From, "status": created.Status, "total": created.Total},
		)
	}
	return created, nil
}

// ==================== Explicit Lifecycle Actions ====================

// ConfirmOrderInput configures Pending -> Processing confirmation.
type ConfirmOrderInput struct {
	OverrideHighRisk bool   `json:"overrideHighRisk"`
	Reason           string `json:"reason"`
	Notes            string `json:"notes"`
	SendNotification bool   `json:"sendNotification"`
}

func (s *OrderService) ConfirmOrder(ctx context.Context, orderID string, in ConfirmOrderInput, actor domain.OrderActor) (*domain.Order, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	existing, err := s.GetOrder(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(existing.RiskStatus, "HIGH_RISK") && !existing.DeliveryFeePrepaid && isCODOrder(*existing) {
		if !in.OverrideHighRisk {
			return nil, apperror.BadRequest("Order is flagged HIGH_RISK with unpaid delivery fee. Collect delivery fee or provide an explicit manager override reason.")
		}
		if strings.TrimSpace(in.Reason) == "" {
			return nil, apperror.BadRequest("A reason is required when overriding a HIGH_RISK order confirmation.")
		}
	}

	updated, err := s.repo.TransitionOrderStatusTx(ctx, orderID, repository.TransitionOrderStatusInput{
		TargetStatus: domain.OrderStatusProcessing,
		ActionType:   "CONFIRMED",
		Reason:       in.Reason,
		Notes:        in.Notes,
		Metadata:     map[string]any{"overrideHighRisk": in.OverrideHighRisk},
	}, actor)
	if err != nil {
		return nil, classifyOrderRepoError(err, "Failed to confirm order")
	}

	if in.SendNotification {
		go s.dispatchOrderStatusNotification(updated.OrderID, domain.OrderStatusProcessing)
	}
	return updated, nil
}

// ShipOrderInput configures Processing -> Shipped dispatch.
type ShipOrderInput struct {
	Courier           string `json:"courier"`
	TrackingNumber    string `json:"trackingNumber"`
	EstimatedDelivery string `json:"estimatedDelivery"`
	Notes             string `json:"notes"`
	SendNotification  bool   `json:"sendNotification"`
}

func (s *OrderService) ShipOrder(ctx context.Context, orderID string, in ShipOrderInput, actor domain.OrderActor) (*domain.Order, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Courier) == "" || strings.TrimSpace(in.TrackingNumber) == "" {
		return nil, apperror.BadRequest("Courier and tracking number are required to ship an order")
	}

	updated, err := s.repo.TransitionOrderStatusTx(ctx, orderID, repository.TransitionOrderStatusInput{
		TargetStatus:      domain.OrderStatusShipped,
		ActionType:        "SHIPPED",
		Courier:           in.Courier,
		TrackingNumber:    in.TrackingNumber,
		EstimatedDelivery: in.EstimatedDelivery,
		Notes:             in.Notes,
		LockInvoice:       true,
	}, actor)
	if err != nil {
		return nil, classifyOrderRepoError(err, "Failed to ship order")
	}

	if in.SendNotification {
		go s.dispatchOrderStatusNotification(updated.OrderID, domain.OrderStatusShipped)
	}
	return updated, nil
}

// DeliverOrderInput configures Shipped -> Delivered (and optional auto-complete if Paid).
type DeliverOrderInput struct {
	AutoCompleteIfPaid bool   `json:"autoCompleteIfPaid"`
	Notes              string `json:"notes"`
	SendNotification   bool   `json:"sendNotification"`
}

func (s *OrderService) DeliverOrder(ctx context.Context, orderID string, in DeliverOrderInput, actor domain.OrderActor) (*domain.Order, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	updated, err := s.repo.TransitionOrderStatusTx(ctx, orderID, repository.TransitionOrderStatusInput{
		TargetStatus: domain.OrderStatusDelivered,
		ActionType:   "DELIVERED",
		Notes:        in.Notes,
		LockInvoice:  true,
	}, actor)
	if err != nil {
		return nil, classifyOrderRepoError(err, "Failed to mark order delivered")
	}

	notifyStatus := domain.OrderStatusDelivered
	if in.AutoCompleteIfPaid && domain.NormalizePaymentStatus(updated.PaymentStatus) == domain.PaymentStatusPaid {
		if completed, compErr := s.repo.TransitionOrderStatusTx(ctx, orderID, repository.TransitionOrderStatusInput{
			TargetStatus: domain.OrderStatusCompleted,
			ActionType:   "COMPLETED",
			Notes:        "Auto-completed upon delivery (payment settled)",
			RequirePaid:  true,
			LockInvoice:  true,
		}, actor); compErr == nil {
			updated = completed
			notifyStatus = domain.OrderStatusCompleted
		}
	}

	if in.SendNotification {
		go s.dispatchOrderStatusNotification(updated.OrderID, notifyStatus)
	}
	return updated, nil
}

// CompleteOrderInput configures Delivered -> Completed (requires Paid).
type CompleteOrderInput struct {
	Notes            string `json:"notes"`
	SendNotification bool   `json:"sendNotification"`
}

func (s *OrderService) CompleteOrder(ctx context.Context, orderID string, in CompleteOrderInput, actor domain.OrderActor) (*domain.Order, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	updated, err := s.repo.TransitionOrderStatusTx(ctx, orderID, repository.TransitionOrderStatusInput{
		TargetStatus: domain.OrderStatusCompleted,
		ActionType:   "COMPLETED",
		Notes:        in.Notes,
		RequirePaid:  true,
		LockInvoice:  true,
	}, actor)
	if err != nil {
		return nil, classifyOrderRepoError(err, "Failed to complete order")
	}

	if in.SendNotification {
		go s.dispatchOrderStatusNotification(updated.OrderID, domain.OrderStatusCompleted)
	}
	return updated, nil
}

// RecordPaymentRequest captures an explicit payment settlement request from ERP.
type RecordPaymentRequest struct {
	Amount              float64 `json:"amount"`
	PaymentMethod       string  `json:"paymentMethod"`
	PaymentMethodID     string  `json:"paymentMethodId"`
	PaymentType         string  `json:"paymentType"`
	ReferenceID         string  `json:"referenceId"`
	CardNumber          string  `json:"cardNumber"`
	BankAccountID       string  `json:"bankAccountId"`
	Notes               string  `json:"notes"`
	MarkDeliveryPrepaid bool    `json:"markDeliveryPrepaid"`
	MarkPaymentFailed   bool    `json:"markPaymentFailed"`
	AutoAdvanceStatus   *bool   `json:"autoAdvanceStatus"`
	SendNotification    bool    `json:"sendNotification"`
}

func (s *OrderService) RecordPayment(ctx context.Context, orderID string, req RecordPaymentRequest, actor domain.OrderActor) (*domain.Order, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	autoAdvance := true
	if req.AutoAdvanceStatus != nil {
		autoAdvance = *req.AutoAdvanceStatus
	}
	updated, advanced, err := s.repo.RecordOrderPaymentTx(ctx, orderID, repository.RecordOrderPaymentInput{
		Amount:              req.Amount,
		PaymentMethod:       req.PaymentMethod,
		PaymentMethodID:     req.PaymentMethodID,
		PaymentType:         req.PaymentType,
		ReferenceID:         req.ReferenceID,
		CardNumber:          req.CardNumber,
		BankAccountID:       req.BankAccountID,
		Notes:               req.Notes,
		MarkDeliveryPrepaid: req.MarkDeliveryPrepaid,
		MarkPaymentFailed:   req.MarkPaymentFailed,
		AutoAdvanceStatus:   autoAdvance,
	}, actor)
	if err != nil {
		return nil, classifyOrderRepoError(err, "Failed to record payment")
	}

	if req.MarkPaymentFailed && s.notifRepo != nil {
		_ = s.notifRepo.CreateERPNotification(
			context.Background(),
			"PAYMENT_ALERT",
			"Order Payment Marked Failed",
			fmt.Sprintf("Payment for order #%s was marked Failed by %s.", strings.ToUpper(updated.OrderID), firstNonEmpty(actor.Name, actor.Ref, "Staff")),
			map[string]any{"orderId": updated.OrderID, "paymentStatus": updated.PaymentStatus},
		)
	}
	if req.SendNotification && advanced {
		go s.dispatchOrderStatusNotification(updated.OrderID, updated.Status)
	}
	return updated, nil
}

// CancelOrderRequest captures pre-ship Website Cancel or Same-Day Store POS Void.
type CancelOrderRequest struct {
	Reason           string `json:"reason"`
	Notes            string `json:"notes"`
	Restock          *bool  `json:"restock"`
	RefundMethod     string `json:"refundMethod"`
	BankAccountID    string `json:"bankAccountId"`
	ReferenceNo      string `json:"referenceNo"`
	IsVoid           bool   `json:"isVoid"`
	SendNotification bool   `json:"sendNotification"`
}

func (s *OrderService) CancelOrder(ctx context.Context, orderID string, req CancelOrderRequest, actor domain.OrderActor) (*domain.Order, *domain.CreditNote, error) {
	if err := s.requireRepo(); err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(req.Reason) == "" {
		return nil, nil, apperror.BadRequest("Cancellation / void reason is required")
	}
	existing, err := s.GetOrder(ctx, orderID)
	if err != nil {
		return nil, nil, err
	}
	isStore := domain.IsStoreOrder(existing.From)
	isVoid := req.IsVoid || isStore
	if isStore && !isManagerOrAdminRole(actor.Role) {
		return nil, nil, apperror.Forbidden("Only an Admin or Manager can void a same-day POS Store order")
	}

	restock := true
	if req.Restock != nil {
		restock = *req.Restock
	}

	updated, cn, err := s.repo.CancelOrderTx(ctx, orderID, repository.CancelOrderInput{
		Reason:        req.Reason,
		Notes:         req.Notes,
		Restock:       restock,
		RefundMethod:  req.RefundMethod,
		BankAccountID: req.BankAccountID,
		ReferenceNo:   req.ReferenceNo,
		IsVoid:        isVoid,
	}, actor)
	if err != nil {
		return nil, nil, classifyOrderRepoError(err, "Failed to cancel order")
	}

	if s.notifRepo != nil && (isStore || cn != nil) {
		title := "Paid Order Cancelled & Refunded"
		if isStore {
			title = "POS Store Order Voided"
		}
		msg := fmt.Sprintf("Order #%s was %s by %s (Reason: %s).", strings.ToUpper(updated.OrderID), map[bool]string{true: "voided", false: "cancelled"}[isStore], firstNonEmpty(actor.Name, actor.Ref, "Staff"), req.Reason)
		if cn != nil {
			msg += fmt.Sprintf(" Credit Note %s (%s).", cn.ID, formatLKR(cn.Amount))
		}
		_ = s.notifRepo.CreateERPNotification(context.Background(), "ORDER_ALERT", title, msg, map[string]any{
			"orderId": updated.OrderID, "isVoid": isStore, "creditNoteId": creditNoteIDOrEmpty(cn),
		})
	}

	if req.SendNotification {
		go s.dispatchOrderStatusNotification(updated.OrderID, domain.OrderStatusCancelled)
		if cn != nil {
			go s.dispatchCreditNoteNotification(updated.OrderID, *cn)
		}
	}
	return updated, cn, nil
}

// ProcessReturnRequest captures Customer Return or Courier RTO from ERP/POS.
type ProcessReturnRequest struct {
	ReturnType       string                              `json:"returnType"` // CUSTOMER_RETURN or RTO
	Reason           string                              `json:"reason"`
	Notes            string                              `json:"notes"`
	StockID          string                              `json:"stockId"`
	Items            []repository.ProcessReturnItemInput `json:"items"`
	RefundAmount     *float64                            `json:"refundAmount"`
	RefundMethod     string                              `json:"refundMethod"`
	BankAccountID    string                              `json:"bankAccountId"`
	ReferenceNo      string                              `json:"referenceNo"`
	SendNotification bool                                `json:"sendNotification"`
}

func (s *OrderService) ProcessReturn(ctx context.Context, orderID string, req ProcessReturnRequest, actor domain.OrderActor) (*domain.Order, *domain.OrderReturn, *domain.CreditNote, error) {
	if err := s.requireRepo(); err != nil {
		return nil, nil, nil, err
	}
	if strings.TrimSpace(req.Reason) == "" {
		return nil, nil, nil, apperror.BadRequest("Return / RTO reason is required")
	}

	updated, ret, cn, err := s.repo.ProcessReturnTx(ctx, orderID, repository.ProcessReturnInput{
		ReturnType:    req.ReturnType,
		Reason:        req.Reason,
		Notes:         req.Notes,
		StockID:       req.StockID,
		Items:         req.Items,
		RefundAmount:  req.RefundAmount,
		RefundMethod:  req.RefundMethod,
		BankAccountID: req.BankAccountID,
		ReferenceNo:   req.ReferenceNo,
	}, actor)
	if err != nil {
		return nil, nil, nil, classifyOrderRepoError(err, "Failed to process return")
	}

	isRTO := strings.EqualFold(strings.TrimSpace(req.ReturnType), "RTO")
	if s.notifRepo != nil {
		title := "Order Return Processed"
		if isRTO {
			title = "Courier RTO Recorded"
		}
		msg := fmt.Sprintf("%s %s recorded for order #%s by %s (Restocked: %d, Damaged: %d).", title, ret.ID, strings.ToUpper(updated.OrderID), firstNonEmpty(actor.Name, actor.Ref, "Staff"), ret.RestockedQty, ret.DamagedQty)
		if cn != nil {
			msg += fmt.Sprintf(" Credit Note %s (%s).", cn.ID, formatLKR(cn.Amount))
		}
		_ = s.notifRepo.CreateERPNotification(context.Background(), "RETURN", title, msg, map[string]any{
			"orderId": updated.OrderID, "returnId": ret.ID, "creditNoteId": creditNoteIDOrEmpty(cn), "returnType": ret.ReturnType,
		})
	}

	if req.SendNotification {
		if isRTO {
			go s.dispatchOrderStatusNotification(updated.OrderID, domain.OrderStatusRefusedRTO)
		} else if cn != nil {
			go s.dispatchCreditNoteNotification(updated.OrderID, *cn)
		} else {
			go s.dispatchOrderStatusNotification(updated.OrderID, domain.OrderStatusReturned)
		}
	}
	return updated, ret, cn, nil
}

// ProcessOrderExchangeRequest captures an immutable Exchange from ERP (supports BOTH Website & Store orders).
type ProcessOrderExchangeRequest struct {
	StockID          string                `json:"stockId"`
	ReturnedItems    []domain.ExchangeItem `json:"returnedItems"`
	ReplacementItems []domain.ExchangeItem `json:"replacementItems"`
	PaymentMethod    string                `json:"paymentMethod"`
	PaymentReceived  float64               `json:"paymentReceived"`
	RefundMethod     string                `json:"refundMethod"`
	BankAccountID    string                `json:"bankAccountId"`
	ReferenceNo      string                `json:"referenceNo"`
	Notes            string                `json:"notes"`
	OverrideWindow   bool                  `json:"overrideWindow"`
	OverrideReason   string                `json:"overrideReason"`
	SendNotification bool                  `json:"sendNotification"`
}

func (s *OrderService) ProcessOrderExchange(ctx context.Context, orderID string, req ProcessOrderExchangeRequest, actor domain.OrderActor) (*domain.Order, *domain.ExchangeRecord, *domain.CreditNote, error) {
	if err := s.requireRepo(); err != nil {
		return nil, nil, nil, err
	}
	if len(req.ReturnedItems) == 0 {
		return nil, nil, nil, apperror.BadRequest("At least one returned item is required for an exchange")
	}

	order, err := s.GetOrder(ctx, orderID)
	if err != nil {
		return nil, nil, nil, err
	}
	normStatus := domain.NormalizeOrderStatus(order.Status)
	if domain.IsStoreOrder(order.From) {
		if normStatus != domain.OrderStatusCompleted {
			return nil, nil, nil, apperror.BadRequest(fmt.Sprintf("POS Store order #%s in status %s cannot be exchanged", order.OrderID, order.Status))
		}
	} else {
		if normStatus != domain.OrderStatusDelivered && normStatus != domain.OrderStatusCompleted {
			return nil, nil, nil, apperror.BadRequest(fmt.Sprintf("Website order #%s must be Delivered or Completed before exchange (current: %s)", order.OrderID, order.Status))
		}
	}

	// 14 working day window check (allow manager/admin override with mandatory reason)
	refTime := order.CreatedAt
	if !domain.IsStoreOrder(order.From) && order.DeliveredAt != "" {
		refTime = order.DeliveredAt
	}
	if createdAt, err := time.Parse(time.RFC3339, refTime); err == nil {
		workingDays := countWorkingDaysBetween(createdAt.In(colomboLoc), time.Now().In(colomboLoc))
		if workingDays > orderExchangeMaxWorkingDays {
			if !req.OverrideWindow || strings.TrimSpace(req.OverrideReason) == "" {
				return nil, nil, nil, apperror.BadRequest(fmt.Sprintf("Exchange window expired (%d working days elapsed; limit is %d working days). Provide manager override + reason to proceed.", workingDays, orderExchangeMaxWorkingDays))
			}
			if !isManagerOrAdminRole(actor.Role) {
				return nil, nil, nil, apperror.Forbidden("Only an Admin or Manager can override the 14-working-day exchange window")
			}
		}
	}

	stockID := strings.TrimSpace(req.StockID)
	if stockID == "" {
		stockID = order.StockID
	}
	if stockID == "" {
		stockID = s.repo.LookupOnlineStockRef(ctx)
	}

	var returnTotal float64
	for idx := range req.ReturnedItems {
		ret := &req.ReturnedItems[idx]
		if ret.Quantity <= 0 {
			return nil, nil, nil, apperror.BadRequest("Returned quantity must be positive")
		}
		unitNet := ret.Price - ret.Discount
		if unitNet < 0 {
			unitNet = 0
		}
		returnTotal += unitNet * float64(ret.Quantity)
	}

	var replacementTotal float64
	for idx := range req.ReplacementItems {
		rep := &req.ReplacementItems[idx]
		if rep.Quantity <= 0 {
			return nil, nil, nil, apperror.BadRequest("Replacement quantity must be positive")
		}
		unitNet := rep.Price - rep.Discount
		if unitNet < 0 {
			unitNet = 0
		}
		replacementTotal += unitNet * float64(rep.Quantity)
	}

	priceDiff := math.Round((replacementTotal-returnTotal)*100) / 100
	var refundGiven, creditIssued float64
	refundMethod := strings.TrimSpace(req.RefundMethod)
	if priceDiff < 0 {
		absDiff := math.Abs(priceDiff)
		if refundMethod == "" {
			refundMethod = domain.RefundMethodStoreCredit
		}
		refundMethod = domain.NormalizeRefundMethod(refundMethod)
		if refundMethod == domain.RefundMethodStoreCredit {
			creditIssued = absDiff
		} else {
			refundGiven = absDiff
		}
	}

	notes := strings.TrimSpace(req.Notes)
	if req.OverrideWindow && strings.TrimSpace(req.OverrideReason) != "" {
		if notes != "" {
			notes += " | "
		}
		notes += "Window Override: " + strings.TrimSpace(req.OverrideReason)
	}

	rec := domain.ExchangeRecord{
		OriginalOrderID:  order.OrderID,
		StockID:          stockID,
		ReturnedItems:    req.ReturnedItems,
		ReplacementItems: req.ReplacementItems,
		ReturnTotal:      math.Round(returnTotal*100) / 100,
		ReplacementTotal: math.Round(replacementTotal*100) / 100,
		PriceDifference:  priceDiff,
		CreditIssued:     creditIssued,
		PaymentMethod:    req.PaymentMethod,
		PaymentReceived:  req.PaymentReceived,
		RefundGiven:      refundGiven,
		RefundMethod:     refundMethod,
		BankAccountID:    req.BankAccountID,
		ReferenceNo:      req.ReferenceNo,
		Status:           "COMPLETED",
		ProcessedBy:      actor.Ref,
		ProcessedByName:  actor.Name,
		Notes:            notes,
	}

	saved, cn, err := s.repo.ProcessExchangeTx(ctx, order.OrderID, rec, actor)
	if err != nil {
		return nil, nil, nil, classifyOrderRepoError(err, "Failed to process exchange")
	}

	updatedOrder, _ := s.repo.FindOrderByRef(ctx, order.OrderID, false, "")
	if s.notifRepo != nil {
		msg := fmt.Sprintf("Exchange %s processed for order #%s by %s (Diff: %s).", saved.ID, strings.ToUpper(order.OrderID), firstNonEmpty(actor.Name, actor.Ref, "Staff"), formatLKR(saved.PriceDifference))
		if cn != nil {
			msg += fmt.Sprintf(" Credit Note %s (%s).", cn.ID, formatLKR(cn.Amount))
		}
		_ = s.notifRepo.CreateERPNotification(context.Background(), "EXCHANGE", "Order Exchange Processed", msg, map[string]any{
			"orderId": order.OrderID, "exchangeId": saved.ID, "creditNoteId": creditNoteIDOrEmpty(cn),
		})
	}

	if req.SendNotification {
		go s.dispatchExchangeNotification(order.OrderID, *saved, cn)
	}
	return updatedOrder, saved, cn, nil
}

func (s *OrderService) UpdateOrderCustomer(ctx context.Context, orderID string, cust *domain.Customer, deliveryInstructions *string, actor domain.OrderActor) (*domain.Order, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if cust == nil && deliveryInstructions == nil {
		return nil, apperror.BadRequest("Customer details or delivery instructions are required")
	}
	updated, err := s.repo.UpdateOrderCustomerTx(ctx, orderID, cust, deliveryInstructions, actor)
	if err != nil {
		return nil, classifyOrderRepoError(err, "Failed to update customer details")
	}
	return updated, nil
}

func (s *OrderService) UpdateOrderItems(ctx context.Context, orderID string, items []domain.OrderItem, shippingFee, discount *float64, actor domain.OrderActor) (*domain.Order, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	updated, err := s.repo.UpdateOrderItemsTx(ctx, orderID, items, shippingFee, discount, actor)
	if err != nil {
		return nil, classifyOrderRepoError(err, "Failed to update order items")
	}
	return updated, nil
}

func (s *OrderService) ListOrderReturns(ctx context.Context, orderID string) ([]domain.OrderReturn, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListOrderReturns(ctx, orderID)
	if err != nil {
		return nil, apperror.Internal("Failed to load order returns", err)
	}
	return list, nil
}

func (s *OrderService) ListOrderCreditNotes(ctx context.Context, orderID string) ([]domain.CreditNote, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListOrderCreditNotes(ctx, orderID)
	if err != nil {
		return nil, apperror.Internal("Failed to load credit notes", err)
	}
	return list, nil
}

// GetReturnableSummary returns the order with each item's remaining returnable/exchangeable quantity (`maxQuantity`).
func (s *OrderService) GetReturnableSummary(ctx context.Context, orderID string) (map[string]any, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	order, err := s.GetOrder(ctx, orderID)
	if err != nil {
		return nil, err
	}
	rem, err := s.repo.GetOrderReturnableSummary(ctx, orderID)
	if err != nil {
		return nil, classifyOrderRepoError(err, "Failed to compute returnable quantities")
	}
	items := make([]map[string]any, 0, len(order.Items))
	totalRemaining := 0
	for _, it := range order.Items {
		k := strings.TrimSpace(it.ItemID) + "::" + strings.TrimSpace(it.VariantID) + "::" + strings.TrimSpace(it.Size)
		avail := rem[k]
		if avail < 0 {
			avail = 0
		}
		totalRemaining += avail
		perUnitDisc := 0.0
		if it.Quantity > 0 && it.Discount > 0 {
			perUnitDisc = math.Round((it.Discount/float64(it.Quantity))*100) / 100
		}
		items = append(items, map[string]any{
			"itemId":            it.ItemID,
			"variantId":         it.VariantID,
			"name":              it.Name,
			"variantName":       it.VariantName,
			"size":              it.Size,
			"originalQuantity":  it.Quantity,
			"remainingQuantity": avail,
			"price":             it.Price,
			"buyingPrice":       it.BuyingPrice,
			"discount":          perUnitDisc,
			"thumbnail":         it.Thumbnail,
			"itemType":          it.ItemType,
		})
	}
	maxRefundable := math.Round(math.Max(0, order.PaidAmount-order.RefundedAmount)*100) / 100
	return map[string]any{
		"orderId":        order.OrderID,
		"from":           order.From,
		"status":         order.Status,
		"paymentStatus":  order.PaymentStatus,
		"paidAmount":     order.PaidAmount,
		"refundedAmount": order.RefundedAmount,
		"maxRefundable":  maxRefundable,
		"totalRemaining": totalRemaining,
		"items":          items,
	}, nil
}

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

func (s *OrderService) GetExchangesByOrder(ctx context.Context, orderID string) ([]domain.ExchangeRecord, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListExchanges(ctx, "", orderID, 50)
	if err != nil {
		return nil, apperror.Internal("Failed to load exchanges for order", err)
	}
	return list, nil
}

func (s *OrderService) EvaluateCustomerRisk(ctx context.Context, phone, email, name, address string) (map[string]any, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	return s.repo.EvaluateCustomerRisk(ctx, phone, email, name, address)
}

var (
	htmlTableRe = regexp.MustCompile(`(?is)<table[^>]*>.*?</table>`)
	htmlRowRe   = regexp.MustCompile(`(?is)<tr[^>]*>(.*?)</tr>`)
	htmlCellRe  = regexp.MustCompile(`(?is)<td[^>]*>(.*?)</td>`)
	htmlTagRe   = regexp.MustCompile(`<[^>]+>`)
)

// GetDomexTracking fetches tracking events from Domex for the given order tracking number.
func (s *OrderService) GetDomexTracking(ctx context.Context, wbno string) ([]map[string]string, error) {
	u := "https://domex.lk/Order-Details.php?wbno=" + url.QueryEscape(strings.TrimSpace(wbno))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, apperror.New(http.StatusBadGateway, fmt.Sprintf("Tracking fetch failed: %v", err), err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, apperror.New(http.StatusBadGateway, "Failed to read tracking response", err)
	}

	tables := htmlTableRe.FindAllString(string(raw), -1)
	events := make([]map[string]string, 0)
	for _, tbl := range tables {
		if !strings.Contains(strings.ToUpper(tbl), "TRACKING INFORMATION") {
			continue
		}
		rows := htmlRowRe.FindAllStringSubmatch(tbl, -1)
		for i, r := range rows {
			if i < 2 {
				continue
			}
			cells := htmlCellRe.FindAllStringSubmatch(r[1], -1)
			if len(cells) >= 2 {
				d := strings.TrimSpace(htmlTagRe.ReplaceAllString(cells[0][1], ""))
				st := strings.TrimSpace(htmlTagRe.ReplaceAllString(cells[1][1], ""))
				if d != "" && st != "" {
					events = append(events, map[string]string{"date": d, "status": st})
				}
			}
		}
		break
	}
	return events, nil
}

func isManagerOrAdminRole(role string) bool {
	r := strings.ToLower(strings.TrimSpace(role))
	return r == "admin" || r == "superadmin" || r == "manager" || strings.Contains(r, "manager") || strings.Contains(r, "admin")
}

func creditNoteIDOrEmpty(cn *domain.CreditNote) string {
	if cn == nil {
		return ""
	}
	return cn.ID
}

func equalJSON(a, b any) bool {
	ba, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ba) == string(bb)
}
