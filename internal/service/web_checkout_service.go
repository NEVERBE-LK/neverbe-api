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
	if err := s.msg.SendSMS(ctx, normPhone, fmt.Sprintf("Your verification code is %s. Valid for 5 minutes.", otpCode)); err != nil {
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
	o.From = "Website"
	if o.SourceName == "" {
		o.SourceName = "Website"
	}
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
		updated, err := s.orderRepo.MarkDeliveryFeePrepaidTx(ctx, parentID, paymentID)
		if err != nil {
			return apperror.Internal("Failed to mark delivery fee prepaid", err)
		}
		go s.SendOrderConfirmation(updated.OrderID)
		if s.notifRepo != nil {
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

	updated, err := s.orderRepo.UpdateOrderPaymentTx(ctx, orderID, paymentID, status)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Order not found")
	}
	if err != nil {
		return apperror.Internal("Failed to update order payment status", err)
	}
	if strings.EqualFold(status, "Paid") {
		go s.SendOrderConfirmation(updated.OrderID)
		s.notifyNewOrder(updated, true, false)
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
	vars := map[string]string{
		"orderId":       o.OrderID,
		"customerName":  o.Customer.Name,
		"name":          strings.Split(o.Customer.Name+" ", " ")[0],
		"total":         fmt.Sprintf("LKR %.2f", o.Total),
		"shippingFee":   fmt.Sprintf("LKR %.2f", o.ShippingFee),
		"paymentMethod": o.PaymentMethod,
		"paymentStatus": o.PaymentStatus,
	}

	if phone := FormatPhoneForSMS(o.Customer.Phone); phone != "" && s.settingsRepo != nil {
		body := fmt.Sprintf("Neverbe: Order #%s confirmed. Total: LKR %.2f. Thank you!", strings.ToUpper(o.OrderID), o.Total)
		if tpl, err := s.settingsRepo.GetSMSTemplate(ctx, "ORDER_CONFIRMED"); err == nil && tpl != nil {
			if rendered := RenderMultilingualSMS(tpl, vars); rendered != "" {
				body = rendered
			}
		}
		if err := s.msg.SendSMS(ctx, phone, body); err == nil {
			_ = s.orderRepo.LogSentNotification(ctx, o.OrderID, "sms_confirm", phone, body, "SENT", o.OrderID)
		}
	}
	if email := strings.TrimSpace(o.Customer.Email); email != "" && s.settingsRepo != nil {
		if err := s.msg.SendTemplateEmail(ctx, []string{email}, "order_confirmation", vars); err == nil {
			_ = s.orderRepo.LogSentNotification(ctx, o.OrderID, "email_confirm", email, vars["total"], "SENT", o.OrderID)
		}
	}
}

// ==================== Customer Addresses / Autofill / Reviews ====================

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

func (s *WebCheckoutService) ListCustomerReviews(ctx context.Context, userRef string) ([]domain.Review, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(userRef) == "" {
		return []domain.Review{}, nil
	}
	list, err := s.settingsRepo.ListUserReviews(ctx, userRef)
	if err != nil {
		return nil, apperror.Internal("Failed to fetch customer reviews", err)
	}
	return list, nil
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

	switch strings.ToLower(strings.TrimSpace(notifType)) {
	case "sms":
		dest := FormatPhoneForSMS(to)
		if err := s.msg.SendSMS(ctx, dest, content); err != nil {
			return apperror.Internal("Failed to send SMS", err)
		}
		_ = s.orderRepo.LogSentNotification(ctx, orderID, "manual_sms", dest, content, "SENT", "")
	case "email":
		subj := strings.TrimSpace(subject)
		if subj == "" {
			if orderID != "" {
				subj = "Update regarding your order #" + strings.ToUpper(orderID)
			} else {
				subj = "Update from NEVERBE"
			}
		}
		htmlContent := strings.ReplaceAll(content, "\n", "<br/>")
		if err := s.msg.SendTemplateEmail(ctx, []string{to}, "generic_notification", map[string]string{
			"subject": subj,
			"content": htmlContent,
		}); err != nil {
			return apperror.Internal("Failed to send email", err)
		}
		_ = s.orderRepo.LogSentNotification(ctx, orderID, "manual_email", to, content, "SENT", "")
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
