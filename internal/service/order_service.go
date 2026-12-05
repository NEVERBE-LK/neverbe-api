package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// OrderService handles ERP order querying, editing/restocking, tracking, exchanges, and customer risk evaluation.
type OrderService struct {
	repo         *repository.OrderRepository
	settingsRepo *repository.SettingsRepository
	msg          *MessagingService
	httpClient   *http.Client
}

// NewOrderService creates an OrderService.
func NewOrderService(repo *repository.OrderRepository, settingsRepo *repository.SettingsRepository, msg *MessagingService) *OrderService {
	return &OrderService{
		repo:         repo,
		settingsRepo: settingsRepo,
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

func (s *OrderService) CreateOrder(ctx context.Context, o domain.Order, actorID uint64, actorRef string) (*domain.Order, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(o.From) == "" {
		return nil, apperror.BadRequest("Order source (from) is required")
	}
	if strings.EqualFold(o.From, "Store") {
		if strings.TrimSpace(o.OrderID) == "" {
			o.OrderID = auth.NewRef("POS-", 8, true)
		}
		if o.UserID == nil && actorRef != "" {
			u := actorRef
			o.UserID = &u
		}
		return s.repo.CreatePOSOrder(ctx, o, actorID)
	}
	if strings.TrimSpace(o.OrderID) == "" {
		o.OrderID = auth.NewRef("ORD-", 8, true)
	}
	return s.repo.CreatePOSOrder(ctx, o, actorID)
}

// UpdateOrderPayload mirrors ERP PUT /api/v1/erp/orders/:orderId with optional partial patches.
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

func (s *OrderService) UpdateOrder(ctx context.Context, orderID string, p UpdateOrderPayload) error {
	existing, err := s.GetOrder(ctx, orderID)
	if err != nil {
		return err
	}
	if strings.EqualFold(existing.PaymentStatus, "Refunded") {
		return apperror.BadRequest(fmt.Sprintf("Order with ID %s is already refunded can't proceed with update", orderID))
	}

	existingStatusLower := strings.ToLower(strings.TrimSpace(existing.Status))
	targetStatus := existing.Status
	if strings.TrimSpace(p.Status) != "" {
		targetStatus = strings.TrimSpace(p.Status)
	}
	targetStatusLower := strings.ToLower(targetStatus)
	isWebsiteOrder := strings.EqualFold(existing.From, "Website")

	// Rule 1: Customer info and order items can only be edited for Website orders in Pending/Processing status.
	isEditingItems := p.Items != nil && !equalJSON(p.Items, existing.Items)
	isEditingCustomer := p.Customer != nil && !equalJSON(p.Customer, existing.Customer)
	if isEditingItems || isEditingCustomer {
		if !isWebsiteOrder || (existingStatusLower != "pending" && existingStatusLower != "processing") {
			return apperror.BadRequest(fmt.Sprintf("Order details (customer info & order items) can ONLY be edited for Website orders in Processing status. Order #%s (%s, %s) cannot be edited.", orderID, existing.From, existing.Status))
		}
	}

	merged := *existing
	if strings.TrimSpace(p.PaymentStatus) != "" {
		merged.PaymentStatus = p.PaymentStatus
	}
	merged.Status = targetStatus
	if p.StockID != "" {
		merged.StockID = p.StockID
	}
	if p.Customer != nil {
		if existing.Customer != nil {
			c := *existing.Customer
			if p.Customer.Name != "" {
				c.Name = p.Customer.Name
			}
			if p.Customer.Email != "" {
				c.Email = p.Customer.Email
			}
			if p.Customer.Phone != "" {
				c.Phone = p.Customer.Phone
			}
			if p.Customer.Address != "" {
				c.Address = p.Customer.Address
			}
			if p.Customer.City != "" {
				c.City = p.Customer.City
			}
			if p.Customer.Zip != "" {
				c.Zip = p.Customer.Zip
			}
			if p.Customer.ShippingName != "" {
				c.ShippingName = p.Customer.ShippingName
			}
			if p.Customer.ShippingPhone != "" {
				c.ShippingPhone = p.Customer.ShippingPhone
			}
			if p.Customer.ShippingAddress != "" {
				c.ShippingAddress = p.Customer.ShippingAddress
			}
			if p.Customer.ShippingCity != "" {
				c.ShippingCity = p.Customer.ShippingCity
			}
			if p.Customer.ShippingZip != "" {
				c.ShippingZip = p.Customer.ShippingZip
			}
			merged.Customer = &c
		} else {
			merged.Customer = p.Customer
		}
	}
	if p.Items != nil {
		merged.Items = p.Items
	}
	if p.PaymentReceived != nil {
		merged.PaymentReceived = p.PaymentReceived
	}
	if p.Total != nil {
		merged.Total = *p.Total
	}
	if p.Discount != nil {
		merged.Discount = *p.Discount
	}
	if p.ShippingFee != nil {
		merged.ShippingFee = *p.ShippingFee
	}
	if p.Fee != nil {
		merged.Fee = *p.Fee
	}
	if p.TransactionFeeCharge != nil {
		merged.TransactionFeeCharge = *p.TransactionFeeCharge
	}
	if p.TrackingNumber != nil {
		merged.TrackingNumber = *p.TrackingNumber
	}
	if p.Courier != nil {
		merged.Courier = *p.Courier
	}
	if p.EstimatedDelivery != nil {
		merged.EstimatedDelivery = *p.EstimatedDelivery
	}
	if p.Restocked != nil {
		merged.Restocked = *p.Restocked
	}
	if p.ReturnReason != nil {
		merged.ReturnReason = *p.ReturnReason
	}
	if p.ReturnNotes != nil {
		merged.ReturnNotes = *p.ReturnNotes
	}
	if p.DeliveryFeePrepaid != nil {
		merged.DeliveryFeePrepaid = *p.DeliveryFeePrepaid
	}
	if p.DeliveryFeeTxnID != nil {
		merged.DeliveryFeeTxnID = *p.DeliveryFeeTxnID
	}

	// Rule 3: Completion guard requires courier & tracking number for website or delivery orders.
	if targetStatusLower == "completed" {
		isDelivery := isWebsiteOrder || merged.Courier != "" || merged.TrackingNumber != ""
		if isDelivery && (strings.TrimSpace(merged.Courier) == "" || strings.TrimSpace(merged.TrackingNumber) == "") {
			return apperror.BadRequest("Cannot mark order as Completed: Courier and Waybill Tracking Number must be provided for delivery orders.")
		}
	}

	// Compute net active stock quantity deltas across status/restock transitions.
	oldActive := map[string]int{}
	if !isInactiveOrderStatus(existingStatusLower) && !existing.Restocked {
		for _, it := range existing.Items {
			oldActive[it.ItemID+"::"+it.VariantID+"::"+it.Size] += it.Quantity
		}
	}
	newActive := map[string]int{}
	if !isInactiveOrderStatus(targetStatusLower) && !merged.Restocked {
		for _, it := range merged.Items {
			newActive[it.ItemID+"::"+it.VariantID+"::"+it.Size] += it.Quantity
		}
	}
	deltas := map[string]int{}
	for k, v := range newActive {
		deltas[k] = v - oldActive[k]
	}
	for k, v := range oldActive {
		if _, ok := newActive[k]; !ok {
			deltas[k] = -v
		}
	}

	statusChanged := !strings.EqualFold(existing.Status, merged.Status)
	if err := s.repo.UpdateOrderTx(ctx, existing, merged, deltas, statusChanged); err != nil {
		return apperror.Internal("Failed to update order", err)
	}

	if p.SendNotification && statusChanged {
		upper := strings.ToUpper(merged.Status)
		if upper == "PROCESSING" || upper == "COMPLETED" || upper == "CANCELLED" {
			go s.dispatchOrderStatusNotification(merged.OrderID, upper)
		}
	}
	return nil
}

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

	if email := strings.TrimSpace(order.Customer.Email); email != "" {
		subject, html, renderErr := s.msg.RenderOrderStatusEmail(*order, newStatus)
		if renderErr == nil {
			msgHash := sha256Hex("ORDER_STATUS_EMAIL|" + order.OrderID + "|" + strings.ToLower(email) + "|" + subject + "|" + html)
			dedupeKey := repository.NotificationDedupeKey("ORDER_STATUS_EMAIL", order.OrderID, strings.ToLower(email), subject, html)
			if claimRef, claimed, err := s.repo.ClaimNotification(ctx, order.OrderID, "ORDER_STATUS_EMAIL", email, newStatus, msgHash, dedupeKey); err == nil && claimed {
				finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
				if err := s.msg.SendEmail(ctx, []string{email}, subject, html); err != nil {
					_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "FAILED", "")
				} else {
					_ = s.repo.FinalizeNotificationClaim(finalCtx, claimRef, "SENT", newStatus)
				}
				finalCancel()
			}
		}
	}
	if phone := FormatPhoneForSMS(firstNonEmpty(order.Customer.Phone, order.Customer.ShippingPhone)); phone != "" {
		body := BuildOrderStatusSMS(*order, newStatus)
		msgHash := sha256Hex("ORDER_STATUS_SMS|" + order.OrderID + "|" + phone + "|" + body)
		dedupeKey := repository.NotificationDedupeKey("ORDER_STATUS_SMS", order.OrderID, phone, body)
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

func isInactiveOrderStatus(s string) bool {
	switch s {
	case "cancelled", "returned", "refused (rto)", "refused", "exchanged":
		return true
	default:
		return false
	}
}

func equalJSON(a, b any) bool {
	ba, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ba) == string(bb)
}
