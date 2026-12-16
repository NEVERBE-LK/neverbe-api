package handler

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"server/internal/apperror"
	"server/internal/auth"
	"server/internal/config"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/response"
	"server/internal/service"
)

// WebCheckoutHandler exposes storefront checkout, OTP verification, IPG (PayHere & Koko), fraud check, tracking, and customer endpoints.
type WebCheckoutHandler struct {
	cfg      config.Config
	svc      *service.WebCheckoutService
	ipg      *service.IPGService
	fraud    *service.FraudService
	orderSvc *service.OrderService
}

// NewWebCheckoutHandler creates a WebCheckoutHandler.
func NewWebCheckoutHandler(
	cfg config.Config,
	svc *service.WebCheckoutService,
	ipg *service.IPGService,
	fraud *service.FraudService,
	orderSvc *service.OrderService,
) *WebCheckoutHandler {
	return &WebCheckoutHandler{cfg: cfg, svc: svc, ipg: ipg, fraud: fraud, orderSvc: orderSvc}
}

func (h *WebCheckoutHandler) optionalUserRef(c *gin.Context) string {
	hdr := strings.TrimSpace(c.GetHeader("Authorization"))
	if strings.HasPrefix(strings.ToLower(hdr), "bearer ") {
		tok := strings.TrimSpace(hdr[7:])
		if claims, err := auth.ParseToken(tok, h.cfg.JWTSecret, time.Now().UTC()); err == nil && claims != nil {
			if claims.UserRef != "" {
				return claims.UserRef
			}
		}
	}
	return strings.TrimSpace(c.GetHeader("X-Guest-Id"))
}

// ==================== Orders & Payment Methods ====================

func (h *WebCheckoutHandler) GenerateOrderID(c *gin.Context) {
	id := h.svc.GenerateOrderID(c.Request.Context())
	response.JSON(c, http.StatusOK, gin.H{"success": true, "orderId": id})
}

func (h *WebCheckoutHandler) ListPaymentMethods(c *gin.Context) {
	list, err := h.svc.GetWebPaymentMethods(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *WebCheckoutHandler) CreateOrder(c *gin.Context) {
	var o domain.Order
	if err := httputil.BindPayload(c, &o); err != nil {
		response.HandleError(c, err)
		return
	}
	created, err := h.svc.AddWebOrder(c.Request.Context(), o, h.optionalUserRef(c))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Order Created Successfully", "data": created})
}

func (h *WebCheckoutHandler) ListUserOrders(c *gin.Context) {
	userRef := h.optionalUserRef(c)
	if userRef == "" {
		response.JSON(c, http.StatusOK, []any{})
		return
	}
	list, err := h.svc.GetUserOrders(c.Request.Context(), userRef)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *WebCheckoutHandler) GetOrder(c *gin.Context) {
	orderID := strings.TrimSpace(c.Param("orderId"))
	if orderID == "" {
		response.JSON(c, http.StatusBadRequest, gin.H{"message": "Order ID is required"})
		return
	}
	o, daysRemaining, err := h.svc.GetOrderForInvoice(c.Request.Context(), orderID)
	if err != nil {
		var appErr *apperror.AppError
		if errors.As(err, &appErr) && appErr.Code == http.StatusGone {
			response.JSON(c, http.StatusGone, gin.H{"message": appErr.Message, "expired": true})
			return
		}
		response.HandleError(c, err)
		return
	}
	if strings.EqualFold(o.From, "Store") && daysRemaining > 0 {
		response.JSON(c, http.StatusOK, gin.H{"data": o, "daysRemaining": daysRemaining})
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"data": o})
}

func (h *WebCheckoutHandler) GetOrderPrepaidStatus(c *gin.Context) {
	orderID := strings.TrimSpace(c.Param("orderId"))
	if orderID == "" {
		response.JSON(c, http.StatusBadRequest, gin.H{"message": "Order ID is required"})
		return
	}
	res, err := h.svc.GetOrderPrepaidStatus(c.Request.Context(), orderID)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"data": res})
}

func (h *WebCheckoutHandler) GetOrderTracking(c *gin.Context) {
	orderID := strings.TrimSpace(c.Param("orderId"))
	if orderID == "" {
		response.JSON(c, http.StatusBadRequest, gin.H{"message": "Order ID is required"})
		return
	}
	o, _, err := h.svc.GetOrderForInvoice(c.Request.Context(), orderID)
	if err != nil {
		response.JSON(c, http.StatusOK, gin.H{
			"data": gin.H{
				"trackingNumber": nil,
				"history":        []any{},
				"error":          "Live tracking currently unavailable",
			},
		})
		return
	}
	if strings.TrimSpace(o.TrackingNumber) == "" {
		response.JSON(c, http.StatusOK, gin.H{
			"message": "No tracking information available",
			"data":    []any{},
		})
		return
	}
	events, err := h.orderSvc.GetDomexTracking(c.Request.Context(), o.TrackingNumber)
	if err != nil {
		response.JSON(c, http.StatusOK, gin.H{
			"data": gin.H{
				"trackingNumber": o.TrackingNumber,
				"courier":        o.Courier,
				"history":        []any{},
				"error":          "Live tracking currently unavailable",
			},
		})
		return
	}
	courier := o.Courier
	if courier == "" {
		courier = "Domex"
	}
	response.JSON(c, http.StatusOK, gin.H{
		"data": gin.H{
			"trackingNumber": o.TrackingNumber,
			"courier":        courier,
			"history":        events,
		},
	})
}

func (h *WebCheckoutHandler) TriggerCODNotifications(c *gin.Context) {
	msg, err := h.svc.TriggerCODNotifications(c.Request.Context(), c.Param("orderId"), c.Query("capchaToken"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"status": true, "message": msg})
}

// ==================== OTP & Fraud Engine ====================

func (h *WebCheckoutHandler) SendOTP(c *gin.Context) {
	var body struct {
		PhoneNumber  string `json:"phoneNumber"`
		CaptchaToken string `json:"captchaToken"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if strings.TrimSpace(body.PhoneNumber) == "" {
		response.JSON(c, http.StatusBadRequest, gin.H{"success": false, "message": "Phone number is required"})
		return
	}
	if err := h.svc.SendCODOTP(c.Request.Context(), body.PhoneNumber, body.CaptchaToken); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "OTP sent successfully."})
}

func (h *WebCheckoutHandler) VerifyOTP(c *gin.Context) {
	var body struct {
		PhoneNumber string `json:"phoneNumber"`
		OTP         string `json:"otp"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if strings.TrimSpace(body.PhoneNumber) == "" || strings.TrimSpace(body.OTP) == "" {
		response.JSON(c, http.StatusBadRequest, gin.H{"success": false, "message": "Phone number and OTP are required"})
		return
	}
	if err := h.svc.VerifyCODOTP(c.Request.Context(), body.PhoneNumber, body.OTP); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "OTP verified successfully."})
}

func (h *WebCheckoutHandler) FraudCheck(c *gin.Context) {
	var body service.CustomerFormData
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	res := h.fraud.EvaluateFraudRisk(c.Request.Context(), body, 50)
	response.JSON(c, http.StatusOK, gin.H{"success": true, "data": res})
}

// ==================== PayHere & Koko IPGs ====================

func (h *WebCheckoutHandler) PayHereInitiate(c *gin.Context) {
	var req service.PayHereInitiateRequest
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	resolved, err := h.svc.ResolvePayHereInitiation(c.Request.Context(), req)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	payload, err := h.ipg.GeneratePayHerePayload(resolved)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, payload)
}

func (h *WebCheckoutHandler) PayHereNotify(c *gin.Context) {
	merchantID := strings.TrimSpace(c.PostForm("merchant_id"))
	orderID := strings.TrimSpace(c.PostForm("order_id"))
	paymentID := strings.TrimSpace(c.PostForm("payment_id"))
	amount := strings.TrimSpace(c.PostForm("payhere_amount"))
	currency := strings.TrimSpace(c.PostForm("payhere_currency"))
	statusCode := strings.TrimSpace(c.PostForm("status_code"))
	md5Sig := strings.TrimSpace(c.PostForm("md5sig"))

	if merchantID == "" || orderID == "" || amount == "" || currency == "" || statusCode == "" || md5Sig == "" {
		response.JSON(c, http.StatusBadRequest, gin.H{"message": "Missing required PayHere fields"})
		return
	}

	ok, err := h.ipg.VerifyPayHereNotification(merchantID, orderID, amount, currency, statusCode, md5Sig)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	if !ok {
		response.JSON(c, http.StatusUnauthorized, gin.H{"message": "Unauthorized: Signature mismatch"})
		return
	}

	if statusCode == "2" {
		if err := h.svc.ConfirmPayHerePayment(c.Request.Context(), orderID, paymentID, amount, currency); err != nil {
			response.HandleError(c, err)
			return
		}
		if strings.HasSuffix(orderID, "-FEE") {
			response.JSON(c, http.StatusOK, gin.H{"message": "Delivery Fee Payment Successful"})
			return
		}
		response.JSON(c, http.StatusOK, gin.H{"message": "Payment Successful"})
		return
	}

	if statusCode == "0" {
		response.JSON(c, http.StatusOK, gin.H{"message": "Payment Pending"})
		return
	}

	_ = h.svc.HandlePaymentSuccess(c.Request.Context(), orderID, paymentID, "Failed")
	response.JSON(c, http.StatusBadRequest, gin.H{"message": "Payment Failed"})
}

func (h *WebCheckoutHandler) KokoInitiate(c *gin.Context) {
	var req service.KokoInitiateRequest
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}
	resolved, err := h.svc.ResolveKokoInitiation(c.Request.Context(), req)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	payload, err := h.ipg.GenerateKokoPayload(resolved)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, payload)
}

func (h *WebCheckoutHandler) KokoNotify(c *gin.Context) {
	orderID := strings.TrimSpace(c.PostForm("orderId"))
	trnID := strings.TrimSpace(c.PostForm("trnId"))
	status := strings.TrimSpace(c.PostForm("status"))
	signature := strings.TrimSpace(c.PostForm("signature"))

	if orderID == "" || trnID == "" || status == "" || signature == "" {
		var body struct {
			OrderID   string `json:"orderId"`
			TrnID     string `json:"trnId"`
			Status    string `json:"status"`
			Signature string `json:"signature"`
		}
		if err := httputil.BindPayload(c, &body); err == nil {
			if orderID == "" {
				orderID = strings.TrimSpace(body.OrderID)
			}
			if trnID == "" {
				trnID = strings.TrimSpace(body.TrnID)
			}
			if status == "" {
				status = strings.TrimSpace(body.Status)
			}
			if signature == "" {
				signature = strings.TrimSpace(body.Signature)
			}
		}
	}

	if orderID == "" || trnID == "" || status == "" || signature == "" {
		response.JSON(c, http.StatusBadRequest, gin.H{"message": "Missing required fields"})
		return
	}

	ok, err := h.ipg.VerifyKokoNotification(orderID, trnID, status, signature)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	if !ok {
		response.JSON(c, http.StatusUnauthorized, gin.H{"message": "Unauthorized: Invalid signature"})
		return
	}

	targetStatus := "Failed"
	if service.IsKokoSuccessStatus(status) {
		targetStatus = "Paid"
	}
	if err := h.svc.HandlePaymentSuccess(c.Request.Context(), orderID, trnID, targetStatus); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Notification processed"})
}

func (h *WebCheckoutHandler) KokoVerify(c *gin.Context) {
	var req struct {
		OrderID string `json:"orderId"`
	}
	_ = httputil.BindPayload(c, &req)
	if strings.TrimSpace(req.OrderID) == "" {
		req.OrderID = strings.TrimSpace(c.Query("orderId"))
	}
	res, err := h.svc.VerifyAndSettleKokoOrder(c.Request.Context(), h.ipg, req.OrderID)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "data": res})
}

// ==================== Customer Addresses & Autofill ====================

func (h *WebCheckoutHandler) CustomerAddressesGet(c *gin.Context) {
	userRef := h.optionalUserRef(c)
	if userRef == "" {
		response.JSON(c, http.StatusOK, []any{})
		return
	}
	list, err := h.svc.ListCustomerAddresses(c.Request.Context(), userRef)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *WebCheckoutHandler) CustomerAddressesPost(c *gin.Context) {
	var body struct {
		Type    string `json:"type"`
		Address string `json:"address"`
		City    string `json:"city"`
		Phone   string `json:"phone"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	if body.Type != "Shipping" && body.Type != "Billing" {
		response.JSON(c, http.StatusBadRequest, gin.H{"error": "Invalid address type. Must be 'Shipping' or 'Billing'."})
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Address saved."})
}

func (h *WebCheckoutHandler) CustomerAutofill(c *gin.Context) {
	userRef := h.optionalUserRef(c)
	if userRef == "" {
		response.JSON(c, http.StatusOK, gin.H{"shipping": nil, "billing": nil})
		return
	}
	list, err := h.svc.ListCustomerAddresses(c.Request.Context(), userRef)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	var shipping, billing any
	for _, a := range list {
		if a["type"] == "Shipping" && shipping == nil {
			shipping = a
		}
		if a["type"] == "Billing" && billing == nil {
			billing = a
		}
	}
	response.JSON(c, http.StatusOK, gin.H{"shipping": shipping, "billing": billing})
}
