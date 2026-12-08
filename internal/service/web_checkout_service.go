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
	"strconv"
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
	o.OrderID = strings.TrimSpace(o.OrderID)
	if o.OrderID == "" {
		return nil, apperror.BadRequest("Order ID is required")
	}
	if len(o.Items) == 0 {
		return nil, apperror.BadRequest("Order items are required")
	}
	for _, it := range o.Items {
		if strings.TrimSpace(it.ItemID) == "" || it.Quantity <= 0 {
			return nil, apperror.BadRequest("Each order item must specify a valid product and positive quantity")
		}
	}
	if exists, err := s.orderRepo.OrderExists(ctx, o.OrderID); err == nil && exists {
		return nil, apperror.Conflict("Order already exists. Please refresh checkout and try again.")
	}

	// Clear all client-supplied settlement, pricing, discount, fee, and risk fields;
	// every financial and lifecycle value below is computed authoritatively on the server.
	o.PaymentID = ""
	o.PaymentStatus = domain.PaymentStatusPending
	o.PaidAmount = 0
	o.RefundedAmount = 0
	o.NetTotal = 0
	o.BalanceDue = 0
	o.InvoiceLocked = false
	o.DeliveryFeePrepaid = false
	o.DeliveryFeeTxnID = ""
	o.Total = 0
	o.Fee = 0
	o.TransactionFeeCharge = 0
	o.ShippingFee = 0
	o.Discount = 0
	o.CouponDiscount = 0
	o.PromotionDiscount = 0
	o.AppliedCouponID = ""
	o.AppliedPromotionID = ""
	o.AppliedPromotionIDs = nil
	o.RiskStatus = ""
	o.IPQSFraudScore = nil
	o.IPQSRiskLevel = ""
	o.IPQSLineType = ""
	o.IPQSReasons = nil

	pmID, pmName, customerFeePct, merchantFeePct, err := s.resolveWebsitePaymentMethod(ctx, o.PaymentMethodID, o.PaymentMethod)
	if err != nil {
		return nil, err
	}
	o.PaymentMethodID = pmID
	o.PaymentMethod = pmName

	isCOD := isCODOrder(o)
	if !isCOD && s.cfg.IsProduction() {
		switch {
		case isPayHereOrder(o) && (s.cfg.PayHereMerchantID == "" || s.cfg.PayHereSecret == ""):
			return nil, apperror.ServiceUnavailable("PayHere gateway is not configured")
		case isKokoOrder(o) && (s.cfg.KokoMerchantID == "" || s.cfg.KokoAPIKey == "" || s.cfg.KokoPrivateKey == ""):
			return nil, apperror.ServiceUnavailable("Koko gateway is not configured")
		}
	}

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

	// Fetch catalog products for authoritative price, variant, discount, weight, and buyingPrice
	refSet := make(map[string]struct{}, len(o.Items))
	pRefs := make([]string, 0, len(o.Items))
	for _, it := range o.Items {
		ref := strings.TrimSpace(it.ItemID)
		if ref != "" {
			if _, seen := refSet[ref]; !seen {
				refSet[ref] = struct{}{}
				pRefs = append(pRefs, ref)
			}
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

	if err := s.resolveAuthoritativeOrderItems(ctx, o.Items, prodMap); err != nil {
		return nil, err
	}

	cartItems := make([]domain.CartCheckItem, 0, len(o.Items))
	var rawSubtotal, itemDiscountTotal, serverCartTotal, totalWeightKg float64
	var totalUnits int
	hasComboItems := false
	for _, it := range o.Items {
		prod := prodMap[it.ItemID]
		if it.IsComboItem {
			hasComboItems = true
		}
		lineGross := round2(it.Price * float64(it.Quantity))
		rawSubtotal += lineGross
		itemDiscountTotal += it.Discount
		serverCartTotal += math.Max(0, lineGross-it.Discount)
		totalUnits += it.Quantity
		totalWeightKg += (it.Weight / 1000.0) * float64(it.Quantity)
		cartItems = append(cartItems, domain.CartCheckItem{
			ItemID:    it.ItemID,
			ProductID: it.ItemID,
			VariantID: it.VariantID,
			Quantity:  it.Quantity,
			Price:     it.Price,
			Discount:  it.Discount,
			Category:  prod.Category,
			Brand:     prod.Brand,
		})
	}
	serverCartTotal = round2(serverCartTotal)

	var userIDStr string
	if o.UserID != nil {
		userIDStr = *o.UserID
	}
	var custEmail, custID, custPhone string
	if o.Customer != nil {
		custEmail = o.Customer.Email
		custID = o.Customer.ID
		custPhone = firstNonEmpty(o.Customer.Phone, o.Customer.ShippingPhone)
	}

	// Validate optional coupon (cannot be stacked with combo deals)
	var couponDisc float64
	freeShipping := false
	if strings.TrimSpace(o.CouponCode) != "" {
		if hasComboItems {
			return nil, apperror.BadRequest("Coupons cannot be combined with combo deals")
		}
		if s.mktSvc != nil {
			chkUser := userIDStr
			if chkUser == "" {
				chkUser = custID
			}
			res, err := s.mktSvc.ValidateCoupon(ctx, o.CouponCode, chkUser, serverCartTotal, cartItems, custEmail, custPhone)
			if err != nil {
				return nil, err
			}
			if !res.Valid {
				return nil, apperror.BadRequest("Coupon Invalid: " + res.Message)
			}
			couponDisc = res.Discount
			if res.Coupon != nil {
				o.AppliedCouponID = res.Coupon.ID
				o.CouponCode = res.Coupon.Code
				if strings.EqualFold(res.Coupon.DiscountType, "FREE_SHIPPING") {
					freeShipping = true
				}
			}
		}
	}

	// Calculate active automatic promotions (not stacked with bundle deals)
	var promoDisc float64
	var promoIDs []string
	if !hasComboItems && s.mktSvc != nil {
		var promoFreeShipping bool
		promoDisc, promoFreeShipping, promoIDs, _ = s.mktSvc.CalculateCartPromotions(ctx, cartItems, serverCartTotal)
		if promoFreeShipping {
			freeShipping = true
		}
	}
	couponDisc = round2(math.Min(couponDisc, serverCartTotal))
	promoDisc = round2(math.Min(promoDisc, math.Max(0, serverCartTotal-couponDisc)))

	o.CouponDiscount = couponDisc
	o.PromotionDiscount = promoDisc
	o.AppliedPromotionIDs = promoIDs
	if len(promoIDs) > 0 {
		o.AppliedPromotionID = promoIDs[0]
	}
	o.Discount = round2(itemDiscountTotal + couponDisc + promoDisc)

	// Authoritative shipping calculation from active DB weight rules (or free shipping coupon)
	shipFee, err := CalculateShippingWithRepo(ctx, s.settingsRepo, totalWeightKg, totalUnits)
	if err != nil {
		return nil, err
	}
	if freeShipping {
		shipFee = 0
	}
	o.ShippingFee = round2(shipFee)

	// Authoritative payment fee, merchant fee, and order total
	netItems := math.Max(0, serverCartTotal-couponDisc-promoDisc)
	taxableBase := netItems + o.ShippingFee
	o.Fee = round2(taxableBase * (customerFeePct / 100.0))
	o.Total = round2(taxableBase + o.Fee)
	o.NetTotal = o.Total
	o.TransactionFeeCharge = round2(o.Total * (merchantFeePct / 100.0))

	if !isCOD && o.Total <= 0 {
		return nil, apperror.BadRequest("Order total is Rs. 0.00 — online payment gateways require a positive amount. Please select Cash on Delivery.")
	}

	// Authoritative server-side in-house fraud risk scoring for COD orders
	o.RiskStatus = "NORMAL"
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
		if highRisk, _ := riskRes["isHighRisk"].(bool); highRisk {
			o.RiskStatus = "HIGH_RISK"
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

	// Set canonical initial lifecycle status based on authoritative payment/risk state:
	// - Verified normal COD -> Processing (ready to pick/pack)
	// - High-risk COD with zero delivery fee (free shipping) cannot collect prepaid delivery fee, so require online payment
	// - Unpaid IPG (PayHere/Koko) or High-Risk COD awaiting prepaid delivery fee -> Pending
	isHighRiskPendingPre := isCOD && strings.EqualFold(o.RiskStatus, "HIGH_RISK")
	if isHighRiskPendingPre && o.ShippingFee <= 0 {
		return nil, apperror.BadRequest("Cash on Delivery requires a delivery fee prepayment for risk verification, which cannot be processed on free-shipping orders. Please pay online with Card (PayHere) or Koko.")
	}
	if isCOD && !isHighRiskPendingPre {
		o.Status = domain.OrderStatusProcessing
	} else {
		o.Status = domain.OrderStatusPending
	}
	o.PaymentStatus = domain.PaymentStatusPending

	created, err := s.orderRepo.CreateWebsiteOrderTx(ctx, o, trackingUser)
	if err != nil {
		var appErr *apperror.AppError
		if errors.As(err, &appErr) {
			return nil, appErr
		}
		return nil, apperror.Internal("Failed to create website order", err)
	}

	if isCOD && normPhone != "" {
		_ = s.settingsRepo.ConsumeLatestOTP(ctx, normPhone)
	}

	isHighRiskPendingCOD := isCOD && strings.EqualFold(created.RiskStatus, "HIGH_RISK") && !created.DeliveryFeePrepaid
	shouldNotify := isCOD && !isHighRiskPendingCOD

	if shouldNotify {
		s.notifyNewOrder(created, false, true)
	}
	if isCOD && !isHighRiskPendingCOD {
		go s.SendOrderConfirmation(created.OrderID)
	}
	return created, nil
}

type fallbackMethodDef struct {
	paymentID   string
	name        string
	customerFee float64
	merchantFee float64
}

var defaultWebsitePaymentMethods = []fallbackMethodDef{
	{paymentID: "pm-001", name: "CASH ON DELIVERY", customerFee: 0, merchantFee: 0},
	{paymentID: "pm-003", name: "PAYHERE", customerFee: 3.5, merchantFee: 3.3},
	{paymentID: "pm-006", name: "KOKO", customerFee: 13.5, merchantFee: 12},
}

func paymentMethodMatches(reqID, reqName, candID, candName string) bool {
	if reqID != "" && strings.EqualFold(strings.TrimSpace(reqID), strings.TrimSpace(candID)) {
		return true
	}
	n := strings.ToLower(strings.TrimSpace(reqName))
	cn := strings.ToLower(strings.TrimSpace(candName))
	if n == "" {
		return false
	}
	if n == cn {
		return true
	}
	if (n == "cod" || strings.Contains(n, "cash on delivery")) && (cn == "cod" || strings.Contains(cn, "cash on delivery")) {
		return true
	}
	if strings.Contains(n, "payhere") && strings.Contains(cn, "payhere") {
		return true
	}
	if strings.Contains(n, "koko") && strings.Contains(cn, "koko") {
		return true
	}
	return false
}

func (s *WebCheckoutService) resolveWebsitePaymentMethod(ctx context.Context, reqID, reqName string) (string, string, float64, float64, error) {
	methods, err := s.orderRepo.FindPaymentMethodsByChannel(ctx, "Website")
	if err != nil {
		return "", "", 0, 0, apperror.Internal("Failed to load payment methods", err)
	}
	if len(methods) > 0 {
		for _, m := range methods {
			candID, _ := m["paymentId"].(string)
			candName, _ := m["name"].(string)
			if paymentMethodMatches(reqID, reqName, candID, candName) {
				custFee, _ := m["customerFee"].(float64)
				merchFee, _ := m["fee"].(float64)
				return candID, candName, custFee, merchFee, nil
			}
		}
		return "", "", 0, 0, apperror.BadRequest("Selected payment method is invalid or unavailable for website checkout")
	}
	for _, fb := range defaultWebsitePaymentMethods {
		if paymentMethodMatches(reqID, reqName, fb.paymentID, fb.name) {
			return fb.paymentID, fb.name, fb.customerFee, fb.merchantFee, nil
		}
	}
	return "", "", 0, 0, apperror.BadRequest("Selected payment method is invalid or unavailable for website checkout")
}

func (s *WebCheckoutService) resolveAuthoritativeOrderItems(ctx context.Context, items []domain.OrderItem, prodMap map[string]domain.Product) error {
	comboGroups := make(map[string][]int)

	for idx := range items {
		it := &items[idx]
		it.ItemID = strings.TrimSpace(it.ItemID)
		it.VariantID = strings.TrimSpace(it.VariantID)
		it.ComboID = strings.TrimSpace(it.ComboID)

		prod, ok := prodMap[it.ItemID]
		if !ok || prod.IsDeleted || !prod.Status {
			label := firstNonEmpty(strings.TrimSpace(it.Name), it.ItemID)
			return apperror.BadRequest(fmt.Sprintf("Item %q is no longer available — please remove it from your bag and re-add current items.", label))
		}

		var activeVariants []*domain.ProductVariant
		for vIdx := range prod.Variants {
			v := &prod.Variants[vIdx]
			if !v.IsDeleted && v.Status {
				activeVariants = append(activeVariants, v)
			}
		}

		var matchedVariant *domain.ProductVariant
		if len(activeVariants) > 0 {
			if it.VariantID == "" {
				return apperror.BadRequest(fmt.Sprintf("Please select a valid option for %q before checking out.", prod.Name))
			}
			for _, v := range activeVariants {
				if strings.EqualFold(v.VariantID, it.VariantID) {
					matchedVariant = v
					break
				}
			}
			if matchedVariant == nil {
				return apperror.BadRequest(fmt.Sprintf("Selected option for %q is no longer available — please remove it from your bag and re-add.", prod.Name))
			}
			it.VariantID = matchedVariant.VariantID
			if strings.TrimSpace(matchedVariant.VariantName) != "" {
				it.VariantName = matchedVariant.VariantName
			}
			if len(matchedVariant.Sizes) > 0 {
				it.Size = strings.TrimSpace(it.Size)
				if it.Size == "" || !containsStr(matchedVariant.Sizes, it.Size) {
					return apperror.BadRequest(fmt.Sprintf("Selected size for %q is invalid or unavailable.", prod.Name))
				}
			}
		} else if it.VariantID != "" {
			return apperror.BadRequest(fmt.Sprintf("Selected option for %q is no longer available — please remove it from your bag and re-add.", prod.Name))
		}

		if prod.BuyingPrice != nil {
			it.BuyingPrice = *prod.BuyingPrice
		} else {
			it.BuyingPrice = 0
		}
		it.Name = prod.Name
		it.Category = prod.Category
		it.Brand = prod.Brand
		w := prod.Weight
		if w <= 0 {
			w = 1000
		}
		it.Weight = w
		it.Price = round2(prod.SellingPrice)

		if matchedVariant != nil && len(matchedVariant.Images) > 0 && strings.TrimSpace(matchedVariant.Images[0].URL) != "" {
			it.Thumbnail = matchedVariant.Images[0].URL
		} else if strings.TrimSpace(prod.Thumbnail.URL) != "" {
			it.Thumbnail = prod.Thumbnail.URL
		}

		if it.IsComboItem && it.ComboID != "" {
			comboGroups[it.ComboID] = append(comboGroups[it.ComboID], idx)
		} else {
			it.ComboID = ""
			it.ComboName = ""
			it.IsComboItem = false
			if strings.TrimSpace(it.ItemType) == "" {
				it.ItemType = "product"
			}
			lineGross := round2(it.Price * float64(it.Quantity))
			if prod.Discount > 0 {
				disc := math.Round(((prod.Discount/100.0)*it.Price*float64(it.Quantity))/10.0) * 10.0
				it.Discount = round2(math.Min(lineGross, math.Max(0, disc)))
			} else {
				it.Discount = 0
			}
		}
	}

	if len(comboGroups) > 0 && s.mktSvc == nil {
		return apperror.BadRequest("Bundle pricing service is unavailable")
	}

	now := time.Now().UTC()
	for comboID, indices := range comboGroups {
		combo, err := s.mktSvc.GetCombo(ctx, comboID)
		if err != nil {
			return apperror.BadRequest("One of the bundle offers in your bag is no longer available.")
		}
		if combo.IsDeleted || !combo.IsActive {
			return apperror.BadRequest(fmt.Sprintf("Bundle %q is no longer active.", combo.Name))
		}
		if st, ok := parseISOOrDate(combo.StartDate); ok && now.Before(st) {
			return apperror.BadRequest(fmt.Sprintf("Bundle %q is not active yet.", combo.Name))
		}
		if en, ok := parseISOOrDate(combo.EndDate); ok && now.After(endOfDayUTC(en)) {
			return apperror.BadRequest(fmt.Sprintf("Bundle %q has expired.", combo.Name))
		}
		if err := validateComboItemsAndApplyPricing(items, indices, combo); err != nil {
			return err
		}
	}
	return nil
}

func validateComboItemsAndApplyPricing(items []domain.OrderItem, indices []int, combo *domain.ComboProduct) error {
	rulesByProd := make(map[string][]domain.ComboItem, len(combo.Items))
	requiredQtyByProd := make(map[string]int, len(combo.Items))
	allowedQtyByProd := make(map[string]int, len(combo.Items))
	for _, ci := range combo.Items {
		rulesByProd[ci.ProductID] = append(rulesByProd[ci.ProductID], ci)
		slotQty := ci.Quantity
		if slotQty <= 0 {
			slotQty = 1
		}
		allowedQtyByProd[ci.ProductID] += slotQty
		if ci.Required {
			requiredQtyByProd[ci.ProductID] += slotQty
		}
	}

	foundQtyByProd := make(map[string]int, len(indices))
	var groupGross float64
	for _, idx := range indices {
		it := &items[idx]
		rules, ok := rulesByProd[it.ItemID]
		if !ok || len(rules) == 0 {
			return apperror.BadRequest(fmt.Sprintf("Bundle %q does not include %q.", combo.Name, it.Name))
		}
		variantAllowed := false
		for _, rule := range rules {
			if !strings.EqualFold(rule.VariantMode, "SPECIFIC_VARIANTS") || len(rule.VariantIDs) == 0 || containsStr(rule.VariantIDs, it.VariantID) {
				variantAllowed = true
				break
			}
		}
		if !variantAllowed {
			return apperror.BadRequest(fmt.Sprintf("Selected variant for %q is not valid for bundle %q.", it.Name, combo.Name))
		}
		if it.Quantity <= 0 {
			return apperror.BadRequest(fmt.Sprintf("Invalid quantity for bundle item %q.", it.Name))
		}
		foundQtyByProd[it.ItemID] += it.Quantity
		it.ComboID = combo.ID
		it.ComboName = combo.Name
		it.IsComboItem = true
		it.ItemType = "combo"
		groupGross += round2(it.Price * float64(it.Quantity))
	}

	bundleCount := 0
	for pid, reqQty := range requiredQtyByProd {
		got := foundQtyByProd[pid]
		if got < reqQty || got%reqQty != 0 {
			return apperror.BadRequest(fmt.Sprintf("Bundle %q item quantities do not match the bundle offer — please remove it and add the bundle again.", combo.Name))
		}
		b := got / reqQty
		if bundleCount == 0 {
			bundleCount = b
		} else if b != bundleCount {
			return apperror.BadRequest(fmt.Sprintf("Bundle %q item quantities are mismatched — please remove it and add the bundle again.", combo.Name))
		}
	}
	if bundleCount <= 0 {
		bundleCount = 1
	}
	for pid, got := range foundQtyByProd {
		maxAllowed := bundleCount * allowedQtyByProd[pid]
		if got > maxAllowed {
			return apperror.BadRequest(fmt.Sprintf("Bundle %q contains extra items outside the bundle offer.", combo.Name))
		}
	}

	targetNet := round2(combo.ComboPrice * float64(bundleCount))
	if targetNet > groupGross {
		targetNet = groupGross
	}
	totalGroupDiscount := round2(math.Max(0, groupGross-targetNet))
	remainingDisc := totalGroupDiscount
	for i, idx := range indices {
		it := &items[idx]
		lineGross := round2(it.Price * float64(it.Quantity))
		if i == len(indices)-1 {
			it.Discount = round2(math.Min(lineGross, math.Max(0, remainingDisc)))
			break
		}
		var share float64
		if groupGross > 0 {
			share = round2(totalGroupDiscount * (lineGross / groupGross))
		}
		share = math.Min(lineGross, math.Min(remainingDisc, math.Max(0, share)))
		it.Discount = share
		remainingDisc = round2(remainingDisc - share)
	}
	return nil
}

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
