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
	"strings"
	"time"

	"server/internal/apperror"
	"server/internal/config"
	"server/internal/domain"
	"server/internal/repository"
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

// ==================== Web Order Creation ====================

func (s *WebCheckoutService) AddWebOrder(ctx context.Context, o domain.Order, actorRef string) (*domain.Order, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(o.OrderID) == "" {
		return nil, apperror.BadRequest("Order ID is required")
	}
	if len(o.Items) == 0 {
		return nil, apperror.BadRequest("Order items are required")
	}

	isCOD := isCODOrder(o)
	userPhone := ""
	if o.Customer != nil {
		userPhone = o.Customer.Phone
	}
	normPhone := FormatPhoneForSMS(userPhone)
	if isCOD {
		if normPhone == "" {
			return nil, apperror.BadRequest("Phone number is required for COD")
		}
		ok, err := s.settingsRepo.HasRecentVerifiedOTP(ctx, normPhone, 15*time.Minute)
		if err != nil || !ok {
			return nil, apperror.BadRequest("Please verify your phone number via OTP")
		}
	}

	stockRef := s.orderRepo.LookupOnlineStockRef(ctx)
	if stockRef == "" {
		return nil, apperror.Internal("Online stock location not configured", nil)
	}
	o.StockID = stockRef
	rawFrom := strings.TrimSpace(o.From)
	if o.SourceName == "" {
		if rawFrom != "" && !strings.EqualFold(rawFrom, "Website") {
			o.SourceName = rawFrom
		} else {
			o.SourceName = "Website"
		}
	}
	o.From = "Website"
	if o.StoreName == "" {
		o.StoreName = "Online Store"
	}
	if o.UserID == nil && actorRef != "" {
		u := actorRef
		o.UserID = &u
	}

	// Fetch catalog products for authoritative price, weight, and buyingPrice
	pRefs := make([]string, 0, len(o.Items))
	for _, it := range o.Items {
		if it.ItemID != "" {
			pRefs = append(pRefs, it.ItemID)
		}
	}
	prods, err := s.catalogRepo.FindProductsByRefs(ctx, pRefs, false)
	if err != nil {
		return nil, apperror.Internal("Failed to load order products", err)
	}
	prodMap := make(map[string]domain.Product, len(prods))
	for _, p := range prods {
		prodMap[p.ID] = p
	}

	cartItems := make([]domain.CartCheckItem, 0, len(o.Items))
	var serverCartTotal, totalWeightKg float64
	for idx := range o.Items {
		it := &o.Items[idx]
		if prod, ok := prodMap[it.ItemID]; ok {
			if prod.BuyingPrice != nil {
				it.BuyingPrice = *prod.BuyingPrice
			}
			unitPrice := prod.SellingPrice
			if unitPrice <= 0 {
				unitPrice = it.Price
			}
			w := prod.Weight
			if w <= 0 {
				w = 1000
			}
			totalWeightKg += (w / 1000.0) * float64(it.Quantity)
			serverCartTotal += unitPrice*float64(it.Quantity) - it.Discount
			cartItems = append(cartItems, domain.CartCheckItem{
				ItemID:    it.ItemID,
				ProductID: it.ItemID,
				VariantID: it.VariantID,
				Quantity:  it.Quantity,
				Price:     unitPrice,
				Discount:  it.Discount,
				Category:  prod.Category,
				Brand:     prod.Brand,
			})
		} else {
			serverCartTotal += it.Price*float64(it.Quantity) - it.Discount
			totalWeightKg += float64(it.Quantity)
			cartItems = append(cartItems, domain.CartCheckItem{
				ItemID:    it.ItemID,
				ProductID: it.ItemID,
				VariantID: it.VariantID,
				Quantity:  it.Quantity,
				Price:     it.Price,
				Discount:  it.Discount,
			})
		}
	}

	var userIDStr string
	if o.UserID != nil {
		userIDStr = *o.UserID
	}
	var custEmail, custID string
	if o.Customer != nil {
		custEmail = o.Customer.Email
		custID = o.Customer.ID
	}

	// Validate optional coupon
	var couponDisc float64
	if strings.TrimSpace(o.CouponCode) != "" && s.mktSvc != nil {
		chkUser := userIDStr
		if chkUser == "" {
			chkUser = custID
		}
		res, err := s.mktSvc.ValidateCoupon(ctx, o.CouponCode, chkUser, serverCartTotal, cartItems, custEmail, userPhone)
		if err != nil {
			return nil, err
		}
		if !res.Valid {
			return nil, apperror.BadRequest("Coupon Invalid: " + res.Message)
		}
		couponDisc = res.Discount
		if res.Coupon != nil {
			o.AppliedCouponID = res.Coupon.ID
		}
	}

	// Calculate active automatic promotions
	var promoDisc float64
	var promoIDs []string
	if s.mktSvc != nil {
		promoDisc, promoIDs, _ = s.mktSvc.CalculateCartDiscount(ctx, cartItems, serverCartTotal)
	}
	o.CouponDiscount = couponDisc
	o.PromotionDiscount = promoDisc
	o.AppliedPromotionIDs = promoIDs
	if len(promoIDs) > 0 {
		o.AppliedPromotionID = promoIDs[0]
	}
	combined := couponDisc + promoDisc
	if combined > o.Discount {
		o.Discount = combined
	}

	// Shipping calculation from DB rules (unless already supplied / free shipping rule)
	if rules, err := s.settingsRepo.ListShippingRules(ctx, true); err == nil && len(rules) > 0 {
		for _, r := range rules {
			if totalWeightKg >= r.MinWeight && totalWeightKg < r.MaxWeight {
				if r.IsIncremental && r.BaseWeight != nil && r.PerKgRate != nil {
					extraKg := math.Ceil(math.Max(0, totalWeightKg-*r.BaseWeight))
					o.ShippingFee = r.Rate + extraKg*(*r.PerKgRate)
				} else {
					o.ShippingFee = r.Rate
				}
				break
			}
		}
	}

	// Authoritative server-side in-house fraud risk scoring for COD orders
	if isCOD && s.fraud != nil && o.Customer != nil {
		parts := strings.Fields(strings.TrimSpace(o.Customer.Name))
		firstName, lastName := "", ""
		if len(parts) > 0 {
			firstName = parts[0]
			if len(parts) > 1 {
				lastName = strings.Join(parts[1:], " ")
			}
		}
		addr := o.Customer.ShippingAddress
		if strings.TrimSpace(addr) == "" {
			addr = o.Customer.Address
		}
		city := o.Customer.ShippingCity
		if strings.TrimSpace(city) == "" {
			city = o.Customer.City
		}
		zip := o.Customer.ShippingZip
		if strings.TrimSpace(zip) == "" {
			zip = o.Customer.Zip
		}
		phone := o.Customer.ShippingPhone
		if strings.TrimSpace(phone) == "" {
			phone = o.Customer.Phone
		}
		riskRes := s.fraud.EvaluateFraudRisk(ctx, CustomerFormData{
			Phone:     phone,
			Email:     o.Customer.Email,
			FirstName: firstName,
			LastName:  lastName,
			Address:   addr,
			City:      city,
			Zip:       zip,
		}, 50)
		serverScoreInt, _ := riskRes["fraudScore"].(int)
		serverScore := float64(serverScoreInt)
		if o.IPQSFraudScore == nil || serverScore >= *o.IPQSFraudScore {
			o.IPQSFraudScore = &serverScore
			if rl, _ := riskRes["riskLevel"].(string); rl != "" {
				o.IPQSRiskLevel = rl
			}
			if lt, _ := riskRes["lineType"].(string); lt != "" {
				o.IPQSLineType = lt
			}
			if rs := extractStrings(riskRes["reasons"]); len(rs) > 0 {
				o.IPQSReasons = rs
			}
		}
		if highRisk, _ := riskRes["isHighRisk"].(bool); highRisk {
			o.RiskStatus = "HIGH_RISK"
		} else if strings.TrimSpace(o.RiskStatus) == "" {
			if rl, _ := riskRes["riskLevel"].(string); rl != "" {
				o.RiskStatus = rl
			}
		}
	}

	trackingUser := userIDStr
	if trackingUser == "" {
		trackingUser = userPhone
	}
	if trackingUser == "" {
		trackingUser = custEmail
	}
	if trackingUser == "" {
		trackingUser = "guest"
	}

	// Set canonical initial lifecycle status based on payment/risk state:
	// - Paid or verified normal COD -> Processing (ready to pick/pack)
	// - Unpaid IPG or High-Risk COD awaiting prepaid delivery fee -> Pending
	payLowerPre := strings.ToLower(strings.TrimSpace(o.PaymentStatus))
	isPaidPre := payLowerPre == "paid" || payLowerPre == "completed"
	isHighRiskPendingPre := isCOD && strings.EqualFold(o.RiskStatus, "HIGH_RISK") && !o.DeliveryFeePrepaid
	if isPaidPre || (isCOD && !isHighRiskPendingPre) {
		o.Status = domain.OrderStatusProcessing
	} else {
		o.Status = domain.OrderStatusPending
	}

	created, err := s.orderRepo.CreateWebsiteOrderTx(ctx, o, trackingUser)
	if err != nil {
		return nil, apperror.Internal("Failed to create website order", err)
	}

	if isCOD && normPhone != "" {
		_ = s.settingsRepo.ConsumeLatestOTP(ctx, normPhone)
	}

	payLower := strings.ToLower(created.PaymentStatus)
	isPaid := payLower == "paid" || payLower == "completed"
	isHighRiskPendingCOD := isCOD && strings.EqualFold(created.RiskStatus, "HIGH_RISK") && !created.DeliveryFeePrepaid
	shouldNotify := (isCOD && !isHighRiskPendingCOD) || (!isCOD && isPaid)

	if shouldNotify {
		s.notifyNewOrder(created, isPaid, isCOD)
	}
	if isCOD && !isHighRiskPendingCOD {
		go s.SendOrderConfirmation(created.OrderID)
	}
	return created, nil
}

// ==================== IPG Payment Settlement ====================

func (s *WebCheckoutService) HandlePaymentSuccess(ctx context.Context, orderID, paymentID, status string) error {
	if err := s.requireRepos(); err != nil {
		return err
	}
	if strings.HasSuffix(orderID, "-FEE") && strings.EqualFold(status, "Paid") {
		parentID := strings.TrimSuffix(orderID, "-FEE")
		updated, newlyPrepaid, err := s.orderRepo.MarkDeliveryFeePrepaidTx(ctx, parentID, paymentID)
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
				subj = "Update from NEVERBE"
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

func isCODOrder(o domain.Order) bool {
	if strings.EqualFold(o.PaymentMethodID, "PM-001") {
		return true
	}
	pm := strings.ToLower(strings.TrimSpace(o.PaymentMethod))
	return pm == "cod" || strings.Contains(pm, "cash on delivery")
}
