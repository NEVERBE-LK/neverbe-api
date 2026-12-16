package service

import (
	"context"
	"crypto"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"server/internal/apperror"
	"server/internal/config"
)

// IPGService handles PayHere and Koko payment gateway payload signing and webhook signature verification.
type IPGService struct {
	cfg config.Config
}

// NewIPGService creates an IPGService.
func NewIPGService(cfg config.Config) *IPGService {
	return &IPGService{cfg: cfg}
}

// KokoInitiateRequest represents fields sent from web checkout to /web/ipg/koko/initiate.
type KokoInitiateRequest struct {
	OrderID     string  `json:"orderId"`
	Amount      any     `json:"amount"`
	FirstName   string  `json:"firstName"`
	LastName    string  `json:"lastName"`
	Email       string  `json:"email"`
	Description string  `json:"description"`
}

func (s *IPGService) GenerateKokoPayload(req KokoInitiateRequest) (map[string]any, error) {
	if s.cfg.KokoMerchantID == "" || s.cfg.KokoAPIKey == "" || s.cfg.KokoPrivateKey == "" {
		return nil, apperror.ServiceUnavailable("Koko credentials or base URL missing in environment.")
	}
	amountStr := formatGatewayAmount(req.Amount)
	returnURL := s.cfg.WebBaseURL + "/checkout/success/" + req.OrderID
	cancelURL := s.cfg.WebBaseURL + "/checkout"
	responseURL := s.cfg.APIURL + "/api/v1/web/ipg/koko/notify"

	dataString := s.cfg.KokoMerchantID +
		amountStr +
		"LKR" +
		"customapi" +
		"1.0.1" +
		returnURL +
		cancelURL +
		req.OrderID +
		req.OrderID +
		req.FirstName +
		req.LastName +
		req.Email +
		req.Description +
		s.cfg.KokoAPIKey +
		responseURL

	privKey, err := parseRSAPrivateKey(s.cfg.KokoPrivateKey)
	if err != nil {
		return nil, apperror.Internal("Failed to parse Koko RSA private key", err)
	}
	sum := sha256.Sum256([]byte(dataString))
	sigBytes, err := rsa.SignPKCS1v15(rand.Reader, privKey, crypto.SHA256, sum[:])
	if err != nil {
		return nil, apperror.Internal("Failed to sign Koko payload", err)
	}
	sigB64 := base64.StdEncoding.EncodeToString(sigBytes)

	return map[string]any{
		"actionUrl": s.cfg.KokoRedirectURL,
		"payload": map[string]any{
			"_mId":           s.cfg.KokoMerchantID,
			"api_key":        s.cfg.KokoAPIKey,
			"_returnUrl":     returnURL,
			"_cancelUrl":     cancelURL,
			"_responseUrl":   responseURL,
			"_amount":        amountStr,
			"_currency":      "LKR",
			"_reference":     req.OrderID,
			"_orderId":       req.OrderID,
			"_pluginName":    "customapi",
			"_pluginVersion": "1.0.1",
			"_description":   req.Description,
			"_firstName":     req.FirstName,
			"_lastName":      req.LastName,
			"_email":         req.Email,
			"dataString":     dataString,
			"signature":      sigB64,
		},
	}, nil
}

func (s *IPGService) VerifyKokoNotification(orderID, trnID, status, sigB64 string) (bool, error) {
	if s.cfg.KokoPublicKey == "" {
		return false, apperror.ServiceUnavailable("Koko public key not found in environment.")
	}
	pubKey, err := parseRSAPublicKey(s.cfg.KokoPublicKey)
	if err != nil {
		return false, apperror.Internal("Invalid Koko public key format", err)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil {
		return false, nil
	}
	dataToVerify := orderID + trnID + status
	sum := sha256.Sum256([]byte(dataToVerify))
	if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, sum[:], sigBytes); err != nil {
		return false, nil
	}
	return true, nil
}

// KokoOrderViewResult holds the verified order status returned by Koko's orderView API.
type KokoOrderViewResult struct {
	OrderID   string `json:"orderId"`
	TrnID     string `json:"trnId"`
	Status    string `json:"status"`
	Desc      string `json:"desc"`
	Signature string `json:"signature"`
}

// IsKokoSuccessStatus returns true if Koko reports a completed payment status.
func IsKokoSuccessStatus(status string) bool {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "SUCCESS", "APPROVED", "COMPLETED":
		return true
	default:
		return false
	}
}

// IsKokoFailedStatus returns true if Koko reports a failed or cancelled payment status.
func IsKokoFailedStatus(status string) bool {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "FAILURE", "FAILED", "CANCELLED", "CANCELED":
		return true
	default:
		return false
	}
}

func kokoOrderViewURL(redirectURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(redirectURL), "/")
	if trimmed == "" {
		return "https://prodapi.paykoko.com/api/merchants/orderView"
	}
	if strings.HasSuffix(trimmed, "/orderCreate") {
		return strings.TrimSuffix(trimmed, "/orderCreate") + "/orderView"
	}
	return trimmed + "/orderView"
}

// VerifyKokoOrderViaAPI queries Koko's orderView endpoint directly to verify an order's
// live payment status when the asynchronous _responseUrl webhook is missed or delayed.
func (s *IPGService) VerifyKokoOrderViaAPI(ctx context.Context, orderID string) (*KokoOrderViewResult, error) {
	if s.cfg.KokoMerchantID == "" || s.cfg.KokoAPIKey == "" || s.cfg.KokoPrivateKey == "" {
		return nil, apperror.ServiceUnavailable("Koko credentials missing in environment.")
	}
	orderID = strings.TrimSpace(orderID)
	if orderID == "" {
		return nil, apperror.BadRequest("Order ID is required")
	}

	const pluginName = "customapi"
	const pluginVersion = "1.0.1"
	dataString := s.cfg.KokoMerchantID + pluginName + pluginVersion + orderID + s.cfg.KokoAPIKey

	privKey, err := parseRSAPrivateKey(s.cfg.KokoPrivateKey)
	if err != nil {
		return nil, apperror.Internal("Failed to parse Koko RSA private key", err)
	}
	sum := sha256.Sum256([]byte(dataString))
	sigBytes, err := rsa.SignPKCS1v15(rand.Reader, privKey, crypto.SHA256, sum[:])
	if err != nil {
		return nil, apperror.Internal("Failed to sign Koko orderView request", err)
	}
	sigB64 := base64.StdEncoding.EncodeToString(sigBytes)

	form := url.Values{}
	form.Set("_mId", s.cfg.KokoMerchantID)
	form.Set("api_key", s.cfg.KokoAPIKey)
	form.Set("_orderId", orderID)
	form.Set("_pluginName", pluginName)
	form.Set("_pluginVersion", pluginVersion)
	form.Set("signature", sigB64)

	reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, kokoOrderViewURL(s.cfg.KokoRedirectURL), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, apperror.Internal("Failed to construct Koko orderView request", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := (&http.Client{Timeout: 12 * time.Second}).Do(req)
	if err != nil {
		return nil, apperror.ServiceUnavailable("Unable to reach Koko orderView API")
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, apperror.Internal("Failed reading Koko orderView response", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, apperror.BadRequest(fmt.Sprintf("Koko orderView returned HTTP %d", resp.StatusCode))
	}

	var parsed struct {
		Status     string              `json:"status"`
		StatusCode int                 `json:"statusCode"`
		Content    KokoOrderViewResult `json:"content"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return nil, apperror.Internal("Invalid JSON from Koko orderView", err)
	}
	if strings.TrimSpace(parsed.Content.Status) == "" {
		return nil, apperror.BadRequest("Koko orderView response missing status")
	}
	if parsed.Content.OrderID != "" && !strings.EqualFold(strings.TrimSpace(parsed.Content.OrderID), orderID) {
		return nil, apperror.BadRequest("Koko orderView orderId mismatch")
	}
	if sig := strings.TrimSpace(parsed.Content.Signature); sig != "" {
		ok, err := s.VerifyKokoNotification(
			firstNonEmptyStr(parsed.Content.OrderID, orderID),
			parsed.Content.TrnID,
			parsed.Content.Status,
			sig,
		)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, apperror.Unauthorized("Koko orderView signature verification failed")
		}
	}
	return &parsed.Content, nil
}

func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// PayHereInitiateRequest represents fields sent to /web/ipg/payhere/initiate and /initiate-shipping-prepaid.
type PayHereInitiateRequest struct {
	OrderID   string `json:"orderId"`
	Amount    any    `json:"amount"`
	FirstName string `json:"firstName"`
	LastName  string `json:"lastName"`
	Email     string `json:"email"`
	Phone     string `json:"phone"`
	Address   string `json:"address"`
	City      string `json:"city"`
	Items     string `json:"items"`
}

func (s *IPGService) GeneratePayHerePayload(req PayHereInitiateRequest) (map[string]any, error) {
	if s.cfg.PayHereMerchantID == "" || s.cfg.PayHereSecret == "" {
		return nil, apperror.ServiceUnavailable("PayHere credentials or base URL missing in environment.")
	}
	currency := "LKR"
	isFee := strings.HasSuffix(req.OrderID, "-FEE")
	returnOrderID := strings.TrimSuffix(req.OrderID, "-FEE")
	returnURL := s.cfg.WebBaseURL + "/checkout/success/" + returnOrderID
	cancelURL := s.cfg.WebBaseURL + "/checkout"
	if isFee {
		cancelURL = returnURL
	}
	notifyURL := s.cfg.APIURL + "/api/v1/web/ipg/payhere/notify"

	amtFormatted := formatPayHereAmount(req.Amount)
	hashedSecret := strings.ToUpper(md5Hex(s.cfg.PayHereSecret))
	hash := strings.ToUpper(md5Hex(s.cfg.PayHereMerchantID + req.OrderID + amtFormatted + currency + hashedSecret))

	return map[string]any{
		"actionUrl": s.cfg.PayHereURL,
		"payload": map[string]any{
			"merchant_id": s.cfg.PayHereMerchantID,
			"return_url":  returnURL,
			"cancel_url":  cancelURL,
			"notify_url":  notifyURL,
			"order_id":    req.OrderID,
			"items":       req.Items,
			"amount":      amtFormatted,
			"currency":    currency,
			"first_name":  req.FirstName,
			"last_name":   req.LastName,
			"email":       req.Email,
			"phone":       req.Phone,
			"address":     req.Address,
			"city":        req.City,
			"country":     "Sri Lanka",
			"hash":        hash,
		},
	}, nil
}

func (s *IPGService) VerifyPayHereNotification(merchantID, orderID, amount, currency, statusCode, md5Sig string) (bool, error) {
	if s.cfg.PayHereSecret == "" {
		return false, apperror.ServiceUnavailable("PayHere merchant secret missing in environment")
	}
	if s.cfg.PayHereMerchantID != "" && strings.TrimSpace(merchantID) != strings.TrimSpace(s.cfg.PayHereMerchantID) {
		return false, nil
	}
	hashedSecret := strings.ToUpper(md5Hex(s.cfg.PayHereSecret))
	expected := strings.ToUpper(md5Hex(merchantID + orderID + amount + currency + statusCode + hashedSecret))
	return strings.EqualFold(expected, strings.TrimSpace(md5Sig)), nil
}

func md5Hex(in string) string {
	sum := md5.Sum([]byte(in))
	return hex.EncodeToString(sum[:])
}

func formatGatewayAmount(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		return fmt.Sprintf("%v", x)
	case int:
		return fmt.Sprintf("%d", x)
	default:
		return fmt.Sprintf("%v", v)
	}
}

func formatPayHereAmount(v any) string {
	f := asFloat(v)
	return fmt.Sprintf("%.2f", f)
}

func parseRSAPrivateKey(raw string) (*rsa.PrivateKey, error) {
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), `\n`, "\n")
	block, _ := pem.Decode([]byte(normalized))
	if block == nil {
		return nil, errors.New("failed to decode PEM private key")
	}
	if pkcs8, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if rsaKey, ok := pkcs8.(*rsa.PrivateKey); ok {
			return rsaKey, nil
		}
		return nil, errors.New("not an RSA private key")
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

func parseRSAPublicKey(raw string) (*rsa.PublicKey, error) {
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), `\n`, "\n")
	block, _ := pem.Decode([]byte(normalized))
	if block == nil {
		return nil, errors.New("failed to decode PEM public key")
	}
	if pubAny, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		if rsaPub, ok := pubAny.(*rsa.PublicKey); ok {
			return rsaPub, nil
		}
		return nil, errors.New("not an RSA public key")
	}
	return x509.ParsePKCS1PublicKey(block.Bytes)
}
