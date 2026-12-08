package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"server/internal/apperror"
	"server/internal/config"
	"server/internal/domain"
	"server/internal/repository"
	"strings"
	"time"
)

// WebCheckoutService orchestrates website orders, COD OTPs, customer profile data, IPG settlement, and notifications.
type WebCheckoutService struct {
	cfg          config.Config
	orderRepo    *repository.OrderRepository
	catalogRepo  *repository.CatalogRepository
	settingsRepo *repository.SettingsRepository
	notifRepo    *repository.NotificationRepository
	mktSvc       *MarketingService
	msg          *MessagingService
	fraud        *FraudService
}

// NewWebCheckoutService creates a WebCheckoutService.
func NewWebCheckoutService(
	cfg config.Config,
	orderRepo *repository.OrderRepository,
	catalogRepo *repository.CatalogRepository,
	settingsRepo *repository.SettingsRepository,
	notifRepo *repository.NotificationRepository,
	mktSvc *MarketingService,
	msg *MessagingService,
	fraud *FraudService,
) *WebCheckoutService {
	return &WebCheckoutService{
		cfg:          cfg,
		orderRepo:    orderRepo,
		catalogRepo:  catalogRepo,
		settingsRepo: settingsRepo,
		notifRepo:    notifRepo,
		mktSvc:       mktSvc,
		msg:          msg,
		fraud:        fraud,
	}
}

func (s *WebCheckoutService) requireRepos() error {
	if s.orderRepo == nil || s.catalogRepo == nil || s.settingsRepo == nil {
		return apperror.ServiceUnavailable("Database not configured")
	}
	return nil
}

// ==================== Order ID, Payment Methods & Invoice ====================

func (s *WebCheckoutService) GenerateOrderID(ctx context.Context) string {
	datePart := time.Now().UTC().Format("060102")
	for attempt := 0; attempt < 5; attempt++ {
		n, _ := rand.Int(rand.Reader, big.NewInt(900000))
		candidate := fmt.Sprintf("%s%06d", datePart, n.Int64()+100000)
		if s.orderRepo != nil {
			exists, err := s.orderRepo.OrderExists(ctx, candidate)
			if err == nil && !exists {
				return candidate
			}
		} else {
			return candidate
		}
	}
	n, _ := rand.Int(rand.Reader, big.NewInt(900000))
	return fmt.Sprintf("%s%06d", datePart, n.Int64()+100000)
}

func (s *WebCheckoutService) GetWebPaymentMethods(ctx context.Context) ([]map[string]any, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	methods, err := s.orderRepo.FindPaymentMethodsByChannel(ctx, "Website")
	if err != nil {
		return nil, apperror.Internal("Failed to fetch payment methods", err)
	}
	return methods, nil
}

const webEBillExpiry = 30 * 24 * time.Hour

func (s *WebCheckoutService) GetOrderForInvoice(ctx context.Context, orderID string) (*domain.Order, int, error) {
	if err := s.requireRepos(); err != nil {
		return nil, 0, err
	}
	o, err := s.orderRepo.FindOrderByRef(ctx, orderID, false, "")
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, apperror.NotFound("Order not found")
	}
	if err != nil {
		return nil, 0, apperror.Internal("Failed to fetch order", err)
	}
	if strings.EqualFold(o.From, "Store") && o.CreatedAt != "" {
		if dt, err := time.Parse(time.RFC3339, o.CreatedAt); err == nil {
			elapsed := time.Since(dt.UTC())
			if elapsed > webEBillExpiry {
				return o, 0, apperror.New(http.StatusGone, "This eBill has expired. POS receipts are available for 30 days from the date of purchase.", nil)
			}
			daysLeft := int(math.Ceil(float64(webEBillExpiry-elapsed) / float64(24*time.Hour)))
			return o, daysLeft, nil
		}
	}
	return o, 0, nil
}

func (s *WebCheckoutService) GetOrderPrepaidStatus(ctx context.Context, orderID string) (map[string]any, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	o, err := s.orderRepo.FindOrderByRef(ctx, orderID, false, "")
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Order not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to fetch order", err)
	}
	risk := o.RiskStatus
	if risk == "" {
		risk = "NORMAL"
	}
	var txn any
	if o.DeliveryFeeTxnID != "" {
		txn = o.DeliveryFeeTxnID
	}
	return map[string]any{
		"deliveryFeePrepaid": o.DeliveryFeePrepaid,
		"riskStatus":         risk,
		"deliveryFeeTxnId":   txn,
	}, nil
}

func (s *WebCheckoutService) GetUserOrders(ctx context.Context, userRef string) ([]domain.Order, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(userRef) == "" {
		return []domain.Order{}, nil
	}
	list, err := s.orderRepo.FindOrdersByUserRef(ctx, userRef, 50)
	if err != nil {
		return nil, apperror.Internal("Failed to load customer orders", err)
	}
	return list, nil
}

// ==================== COD OTP Verification ====================

func (s *WebCheckoutService) VerifyCaptcha(ctx context.Context, token string) bool {
	if strings.TrimSpace(s.cfg.RecaptchaSecretKey) == "" {
		return true
	}
	if strings.TrimSpace(token) == "" {
		return false
	}
	form := url.Values{}
	form.Set("secret", s.cfg.RecaptchaSecretKey)
	form.Set("response", token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://www.google.com/recaptcha/api/siteverify", strings.NewReader(form.Encode()))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cli := &http.Client{Timeout: 6 * time.Second}
	resp, err := cli.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var parsed struct {
		Success bool    `json:"success"`
		Score   float64 `json:"score"`
	}
	if json.NewDecoder(resp.Body).Decode(&parsed) != nil {
		return false
	}
	return parsed.Success && (parsed.Score == 0 || parsed.Score >= 0.3)
}

func (s *WebCheckoutService) SendCODOTP(ctx context.Context, phone, captchaToken string) error {
	if err := s.requireRepos(); err != nil {
		return err
	}
	if strings.TrimSpace(phone) == "" {
		return apperror.BadRequest("Phone number is required")
	}
	if s.cfg.RecaptchaSecretKey != "" && !s.VerifyCaptcha(ctx, captchaToken) {
		return apperror.BadRequest("Security verification failed. Please try again.")
	}
	normPhone := FormatPhoneForSMS(phone)
	if normPhone == "" {
		return apperror.BadRequest("Invalid phone number")
	}
	otpCode, err := s.msg.IssueOTP(ctx, normPhone, "", "COD", 5*time.Minute)
	if err != nil {
		return err
	}
	if err := s.msg.SendCheckoutOTPSMS(ctx, normPhone, otpCode); err != nil {
		s.msg.RollbackLatestUnverifiedOTP(ctx, normPhone)
		return apperror.Internal("Failed to send OTP.", err)
	}
	return nil
}

func (s *WebCheckoutService) VerifyCODOTP(ctx context.Context, phone, otp string) error {
	if err := s.requireRepos(); err != nil {
		return err
	}
	normPhone := FormatPhoneForSMS(phone)
	if normPhone == "" {
		return apperror.BadRequest("Phone number is required")
	}
	return s.msg.VerifyStoredOTP(ctx, normPhone, otp, false)
}

// ==================== Customer Addresses / Autofill ====================

func (s *WebCheckoutService) ListCustomerAddresses(ctx context.Context, userRef string) ([]map[string]any, error) {
	orders, err := s.GetUserOrders(ctx, userRef)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, 2)
	for _, o := range orders {
		if o.Customer == nil {
			continue
		}
		if o.Customer.ShippingAddress != "" {
			out = append(out, map[string]any{
				"id": "Shipping", "type": "Shipping",
				"address": o.Customer.ShippingAddress, "city": o.Customer.ShippingCity, "phone": o.Customer.ShippingPhone, "default": true,
			})
		}
		if o.Customer.Address != "" {
			out = append(out, map[string]any{
				"id": "Billing", "type": "Billing",
				"address": o.Customer.Address, "city": o.Customer.City, "phone": o.Customer.Phone, "default": len(out) == 0,
			})
		}
		if len(out) > 0 {
			break
		}
	}
	return out, nil
}

func isCODOrder(o domain.Order) bool {
	if strings.EqualFold(o.PaymentMethodID, "PM-001") {
		return true
	}
	pm := strings.ToLower(strings.TrimSpace(o.PaymentMethod))
	return pm == "cod" || strings.Contains(pm, "cash on delivery")
}

func isPayHereOrder(o domain.Order) bool {
	if strings.EqualFold(o.PaymentMethodID, "PM-003") {
		return true
	}
	pm := strings.ToLower(strings.TrimSpace(o.PaymentMethod))
	return strings.Contains(pm, "payhere")
}

func isKokoOrder(o domain.Order) bool {
	if strings.EqualFold(o.PaymentMethodID, "PM-006") {
		return true
	}
	pm := strings.ToLower(strings.TrimSpace(o.PaymentMethod))
	return strings.Contains(pm, "koko")
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
