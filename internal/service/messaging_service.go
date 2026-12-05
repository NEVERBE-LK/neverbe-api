package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"server/internal/apperror"
	"server/internal/config"
	"server/internal/domain"
	"server/internal/repository"
)

// MessagingService centralizes English-only Email (Mailtrap HTTP), SMS (TextIt.biz HTTP), and OTP helpers.
type MessagingService struct {
	cfg           config.Config
	settingsRepo  *repository.SettingsRepository
	httpClient    *http.Client
	smsEndpoint   string
	emailEndpoint string
}

// NewMessagingService creates a MessagingService.
func NewMessagingService(cfg config.Config, settingsRepo *repository.SettingsRepository) *MessagingService {
	return &MessagingService{
		cfg:           cfg,
		settingsRepo:  settingsRepo,
		httpClient:    &http.Client{Timeout: 10 * time.Second},
		smsEndpoint:   "https://api.textit.biz/",
		emailEndpoint: "https://send.api.mailtrap.io/api/send",
	}
}

// Config returns the active messaging/application configuration.
func (m *MessagingService) Config() config.Config {
	return m.cfg
}

func (m *MessagingService) webBaseURL() string {
	base := strings.TrimRight(strings.TrimSpace(m.cfg.WebBaseURL), "/")
	if base == "" {
		return "https://neverbe.lk"
	}
	return base
}

var nonDigitRegexp = regexp.MustCompile(`\D+`)

// NormalizePhone strips formatting characters (spaces, +, -, parentheses) for comparison.
func NormalizePhone(phone string) string {
	return nonDigitRegexp.ReplaceAllString(strings.TrimSpace(phone), "")
}

// FormatPhoneForSMS normalizes Sri Lankan local numbers to international format (947xxxxxxxx).
func FormatPhoneForSMS(phone string) string {
	digits := NormalizePhone(phone)
	if digits == "" {
		return ""
	}
	if strings.HasPrefix(digits, "0") && len(digits) == 10 {
		return "94" + digits[1:]
	}
	if len(digits) == 9 && strings.HasPrefix(digits, "7") {
		return "94" + digits
	}
	return digits
}

// HashOTP hashes a numeric OTP code using SHA-256.
func HashOTP(otp string) string {
	sum := sha256.Sum256([]byte(otp))
	return hex.EncodeToString(sum[:])
}

// GenerateNumericOTP generates a cryptographically random 6-digit OTP string.
func GenerateNumericOTP() string {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return fmt.Sprintf("%06d", time.Now().UnixNano()%900000+100000)
	}
	return fmt.Sprintf("%06d", n.Int64()+100000)
}

// SendEmail sends an HTML email via Mailtrap's REST API (or logs cleanly in dev if no token is configured).
func (m *MessagingService) SendEmail(ctx context.Context, to []string, subject, html string) error {
	if len(to) == 0 {
		return nil
	}
	if m.cfg.MailtrapAPIKey == "" {
		slog.Warn("MAILTRAP_API_KEY not set; skipping email dispatch", "to", to, "subject", subject)
		return nil
	}

	recipients := make([]map[string]string, 0, len(to))
	for _, addr := range to {
		if t := strings.TrimSpace(addr); t != "" {
			recipients = append(recipients, map[string]string{"email": t})
		}
	}
	if len(recipients) == 0 {
		return nil
	}

	payload := map[string]any{
		"from": map[string]string{
			"email": m.cfg.MailFrom,
			"name":  m.cfg.MailFromName,
		},
		"to":       recipients,
		"subject":  subject,
		"html":     html,
		"category": "Notification",
	}
	b, _ := json.Marshal(payload)

	endpoint := m.emailEndpoint
	if endpoint == "" {
		endpoint = "https://send.api.mailtrap.io/api/send"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.cfg.MailtrapAPIKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("mailtrap status %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

// SendSMS dispatches an English SMS via TextIt.biz API (or logs cleanly in dev if TEXT_API_KEY is unset).
func (m *MessagingService) SendSMS(ctx context.Context, to, text string) error {
	dest := strings.TrimSpace(to)
	if dest == "" || strings.TrimSpace(text) == "" {
		return nil
	}
	if m.cfg.TextAPIKey == "" {
		slog.Warn("TEXT_API_KEY not set; skipping SMS dispatch", "to", dest)
		return nil
	}

	endpoint := m.smsEndpoint
	if endpoint == "" {
		endpoint = "https://api.textit.biz/"
	}
	b, _ := json.Marshal(map[string]string{"to": dest, "text": text})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Basic "+m.cfg.TextAPIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("X-API-VERSION", "v1")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	bodyStr := strings.TrimSpace(string(body))
	if resp.StatusCode >= 300 {
		slog.Warn("SMS gateway HTTP error", "to", dest, "status", resp.StatusCode, "response", bodyStr)
		return fmt.Errorf("textit status %d: %s", resp.StatusCode, bodyStr)
	}
	if strings.HasPrefix(strings.ToLower(bodyStr), "err") {
		slog.Warn("SMS gateway rejected message", "to", dest, "response", bodyStr)
		return fmt.Errorf("textit error: %s", bodyStr)
	}
	slog.Info("SMS dispatched via TextIt", "to", dest, "response", bodyStr)
	return nil
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// IssueOTP checks rate-limit cooldown atomically, creates an OTP hash row, and returns the plaintext code.
func (m *MessagingService) IssueOTP(ctx context.Context, phoneKey, email, purpose string, ttl time.Duration) (string, error) {
	if m.settingsRepo == nil {
		return "", apperror.ServiceUnavailable("Database not configured")
	}
	now := time.Now().UTC()
	code := GenerateNumericOTP()
	retryAfter, err := m.settingsRepo.IssueOTPWithCooldown(
		ctx, phoneKey, email, HashOTP(code), purpose, now.Add(ttl), 60*time.Second,
	)
	if err != nil {
		return "", apperror.Internal("Failed to store OTP", err)
	}
	if retryAfter > 0 {
		return "", apperror.BadRequest(fmt.Sprintf("Please wait %d seconds before requesting another code.", retryAfter))
	}
	return code, nil
}

// RollbackLatestUnverifiedOTP cleans up an unverified OTP row when SMS delivery fails so the user can retry cleanly.
func (m *MessagingService) RollbackLatestUnverifiedOTP(ctx context.Context, phoneKey string) {
	if m.settingsRepo == nil || strings.TrimSpace(phoneKey) == "" {
		return
	}
	_ = m.settingsRepo.DeleteLatestUnverifiedOTP(ctx, phoneKey)
}

// VerifyStoredOTP validates a submitted OTP code against the latest unverified record and marks it verified.
func (m *MessagingService) VerifyStoredOTP(ctx context.Context, phoneKey, code string, consume bool) error {
	if m.settingsRepo == nil {
		return apperror.ServiceUnavailable("Database not configured")
	}
	last, err := m.settingsRepo.FindLatestOTP(ctx, phoneKey)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.BadRequest("No OTP found.")
	}
	if err != nil {
		return apperror.Internal("Failed to look up OTP", err)
	}
	if last.Verified {
		return apperror.BadRequest("OTP already verified.")
	}
	if time.Now().UTC().Unix() > last.ExpiresTS {
		return apperror.BadRequest("OTP expired.")
	}
	if last.Attempts >= 3 {
		return apperror.BadRequest("Too many failed attempts. Please request a new verification code.")
	}
	if last.OTPHash != HashOTP(strings.TrimSpace(code)) {
		_ = m.settingsRepo.IncrementOTPAttempts(ctx, last.ID, last.Attempts+1)
		return apperror.BadRequest("Invalid verification code.")
	}
	if err := m.settingsRepo.MarkOTPVerified(ctx, last.ID, consume); err != nil {
		return apperror.Internal("Failed to finalize OTP", err)
	}
	return nil
}

// ==================== Centralized English SMS Builders & Senders ====================

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func formatOrderDisplayID(id string) string {
	return strings.ToUpper(strings.TrimSpace(id))
}

func resolveCustomerName(c *domain.Customer) string {
	if c == nil {
		return "Customer"
	}
	return firstNonEmpty(c.Name, c.ShippingName, "Customer")
}

func resolveCustomerFirstName(c *domain.Customer) string {
	name := resolveCustomerName(c)
	parts := strings.Fields(name)
	if len(parts) > 0 {
		return parts[0]
	}
	return "Customer"
}

func formatLKR(amount float64) string {
	return fmt.Sprintf("LKR %.2f", amount)
}

// BuildOrderConfirmationSMS returns the single-language English order confirmation SMS.
func BuildOrderConfirmationSMS(o domain.Order) string {
	return fmt.Sprintf(
		"NEVERBE: Got it, %s. Order #%s is confirmed (Total: %s). We'll update you once it ships.",
		resolveCustomerName(o.Customer),
		formatOrderDisplayID(o.OrderID),
		formatLKR(o.Total),
	)
}

// SendOrderConfirmationSMS dispatches the order confirmation SMS and returns the rendered text.
func (m *MessagingService) SendOrderConfirmationSMS(ctx context.Context, o domain.Order) (string, error) {
	if o.Customer == nil {
		return "", nil
	}
	phone := FormatPhoneForSMS(firstNonEmpty(o.Customer.Phone, o.Customer.ShippingPhone))
	if phone == "" {
		return "", nil
	}
	body := BuildOrderConfirmationSMS(o)
	return body, m.SendSMS(ctx, phone, body)
}

// BuildOrderStatusSMS returns the single-language English order status SMS.
func BuildOrderStatusSMS(o domain.Order, newStatus string) string {
	name := resolveCustomerFirstName(o.Customer)
	orderID := formatOrderDisplayID(o.OrderID)
	statusUpper := strings.ToUpper(strings.TrimSpace(newStatus))

	switch statusUpper {
	case "COMPLETED":
		msg := fmt.Sprintf("NEVERBE: Great news %s! Your order #%s has been completed & shipped.", name, orderID)
		tracking := strings.TrimSpace(o.TrackingNumber)
		courier := strings.TrimSpace(o.Courier)
		if tracking != "" && courier != "" {
			msg += fmt.Sprintf(" %s Tracking: %s.", courier, tracking)
		} else if tracking != "" {
			msg += fmt.Sprintf(" Tracking: %s.", tracking)
		}
		return msg
	case "CANCELLED":
		return fmt.Sprintf("NEVERBE: Hi %s, your order #%s has been cancelled. For details or assistance, call 070 520 8990.", name, orderID)
	case "PROCESSING":
		return fmt.Sprintf("NEVERBE: Hi %s, your order #%s is now being processed and packed.", name, orderID)
	default:
		return fmt.Sprintf("NEVERBE: Hi %s, your order #%s status has been updated to %s.", name, orderID, statusUpper)
	}
}

// SendOrderStatusSMS dispatches the order status SMS and returns the rendered text.
func (m *MessagingService) SendOrderStatusSMS(ctx context.Context, o domain.Order, newStatus string) (string, error) {
	if o.Customer == nil {
		return "", nil
	}
	phone := FormatPhoneForSMS(firstNonEmpty(o.Customer.Phone, o.Customer.ShippingPhone))
	if phone == "" {
		return "", nil
	}
	body := BuildOrderStatusSMS(o, newStatus)
	return body, m.SendSMS(ctx, phone, body)
}

// BuildEBillSMS returns the single-language English eBill SMS.
func BuildEBillSMS(o domain.Order, ebillURL string) string {
	return fmt.Sprintf(
		"NEVERBE: Thank you for shopping with us! Order #%s (%s). View your eBill: %s",
		formatOrderDisplayID(o.OrderID),
		formatLKR(o.Total),
		strings.TrimSpace(ebillURL),
	)
}

// SendEBillSMS dispatches the POS eBill SMS and returns the rendered text.
func (m *MessagingService) SendEBillSMS(ctx context.Context, phone string, o domain.Order, ebillURL string) (string, error) {
	dest := FormatPhoneForSMS(phone)
	if dest == "" {
		return "", apperror.BadRequest("Valid phone number is required")
	}
	body := BuildEBillSMS(o, ebillURL)
	return body, m.SendSMS(ctx, dest, body)
}

// SendCheckoutOTPSMS dispatches a checkout verification code via SMS.
func (m *MessagingService) SendCheckoutOTPSMS(ctx context.Context, phone, code string) error {
	dest := FormatPhoneForSMS(phone)
	if dest == "" {
		return apperror.BadRequest("Invalid phone number")
	}
	return m.SendSMS(ctx, dest, fmt.Sprintf("NEVERBE: Your verification code is %s. Valid for 5 minutes.", strings.TrimSpace(code)))
}

// SendPasswordResetOTPSMS dispatches an admin/staff password reset code via SMS.
func (m *MessagingService) SendPasswordResetOTPSMS(ctx context.Context, phone, code string) error {
	dest := FormatPhoneForSMS(phone)
	if dest == "" {
		return apperror.BadRequest("Invalid phone number")
	}
	return m.SendSMS(ctx, dest, fmt.Sprintf("NEVERBE: Your password reset verification code is %s. Valid for 5 minutes.", strings.TrimSpace(code)))
}

// ==================== Centralized English HTML Email Builders & Senders ====================

type orderConfirmItemVM struct {
	Name        string
	VariantName string
	Size        string
	Quantity    int
	PriceLabel  string
	Thumbnail   string
}

type orderConfirmEmailData struct {
	OrderID         string
	CustomerName    string
	Items           []orderConfirmItemVM
	Subtotal        string
	ShippingFee     string
	HasDiscount     bool
	Discount        string
	HasFee          bool
	Fee             string
	Total           string
	ShippingAddress string
	ShippingCity    string
	ShippingZip     string
	ShippingPhone   string
	PaymentMethod   string
	PaymentStatus   string
	ReceiptURL      string
	HelpURL         string
	ReturnsURL      string
}

type orderStatusEmailData struct {
	OrderID        string
	Status         string
	Headline       string
	CustomerName   string
	Message        string
	Courier        string
	TrackingNumber string
	ActionURL      string
	ActionLabel    string
	HelpURL        string
	ReturnsURL     string
}

type passwordResetEmailData struct {
	Code       string
	HelpURL    string
	ReturnsURL string
}

type notificationEmailData struct {
	Subject    string
	Paragraphs []string
	HelpURL    string
	ReturnsURL string
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

const emailHeaderHTML = `
<div style="background-color:#0e331c;padding:22px 24px;text-align:center;">
  <span style="font-family:'Inter',ui-sans-serif,system-ui,-apple-system,'Segoe UI',Roboto,Arial,sans-serif;font-size:26px;font-weight:900;letter-spacing:-0.04em;color:#ffffff;line-height:1;">neverbe<span style="color:#4ade80;">.</span></span>
</div>`

const emailFooterHTML = `
<div style="background-color:#0e331c;padding:26px 24px;text-align:center;color:#ffffff;">
  <p style="margin:0 0 16px 0;">
    <a href="{{.HelpURL}}" style="color:#ffffff;text-decoration:none;margin:0 12px;font-size:12px;font-weight:700;text-transform:uppercase;letter-spacing:0.05em;">Get Help</a>
    <a href="{{.ReturnsURL}}" style="color:#ffffff;text-decoration:none;margin:0 12px;font-size:12px;font-weight:700;text-transform:uppercase;letter-spacing:0.05em;">Returns</a>
  </p>
  <div style="font-size:11px;color:#a1ceb4;line-height:1.8;font-weight:400;">
    <strong style="color:#ffffff;font-size:13px;display:block;margin-bottom:6px;">NEVERBE, Inc.</strong>
    330/4/10 New Kandy Road, Delgoda<br />
    Hotline: 070 520 8990 | 072 924 9999
  </div>
</div>`

var (
	orderConfirmTpl = htmltemplate.Must(htmltemplate.New("order_confirmation").Parse(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8" /><meta name="viewport" content="width=device-width,initial-scale=1.0" /></head>
<body style="margin:0;padding:0;background-color:#f8faf5;font-family:'Inter',ui-sans-serif,system-ui,-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Arial,sans-serif;color:#111827;">
  <div style="padding:16px 8px;width:100%;box-sizing:border-box;">
    <div style="max-width:640px;margin:0 auto;background-color:#ffffff;border-radius:16px;overflow:hidden;box-shadow:0 4px 24px rgba(46,158,91,0.08);border:1px solid #e0e8d8;">` + emailHeaderHTML + `
      <div style="padding:28px 24px 0 24px;text-align:center;">
        <h1 style="font-size:26px;font-weight:800;text-transform:uppercase;letter-spacing:-0.03em;margin:0 0 8px 0;color:#0e331c;line-height:1.15;">
          Got It. Thanks, {{.CustomerName}}.
        </h1>
        <p style="color:#2e9e5b;font-size:12px;font-weight:700;text-transform:uppercase;letter-spacing:0.1em;margin:0 0 18px 0;">
          ORDER #{{.OrderID}}
        </p>
        <p style="font-size:15px;line-height:1.6;color:#374151;margin:0 auto 24px auto;">
          We've received your order and are working on it now. We'll notify you as soon as it ships.
        </p>
      </div>

      <div style="padding:0 24px 24px 24px;">
        <div style="font-size:13px;font-weight:800;text-transform:uppercase;letter-spacing:0.05em;border-bottom:2px solid #f0f5eb;padding-bottom:10px;margin-bottom:18px;color:#0e331c;">
          Items Ordered
        </div>

        <table width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse;">
          {{range .Items}}
          <tr>
            <td width="76" style="padding-bottom:18px;vertical-align:top;">
              {{if .Thumbnail}}
              <div style="width:72px;height:72px;border-radius:10px;overflow:hidden;background-color:#f8faf5;border:1px solid #e0e8d8;">
                <img src="{{.Thumbnail}}" alt="{{.Name}}" width="72" height="72" style="width:72px;height:72px;object-fit:cover;display:block;" />
              </div>
              {{else}}
              <div style="width:72px;height:72px;border-radius:10px;background-color:#0e331c;color:#ffffff;font-weight:800;font-size:18px;line-height:72px;text-align:center;">
                N.
              </div>
              {{end}}
            </td>
            <td style="padding-left:14px;padding-bottom:18px;vertical-align:top;">
              <span style="display:block;font-weight:700;font-size:15px;margin-bottom:4px;color:#111827;line-height:1.3;">{{.Name}}</span>
              <div style="font-size:13px;color:#6b7280;line-height:1.5;font-weight:500;">
                {{if .VariantName}}<span style="color:#374151;">Variant:</span> {{.VariantName}}<br />{{end}}
                {{if .Size}}<span style="color:#374151;">Size:</span> {{.Size}} &nbsp;|&nbsp; {{end}}<span style="color:#374151;">Qty:</span> {{.Quantity}}<br />
                <span style="display:block;margin-top:6px;font-weight:700;color:#111827;font-size:14px;">{{.PriceLabel}}</span>
              </div>
            </td>
          </tr>
          {{end}}
        </table>

        <div style="background-color:#f8faf5;border-radius:12px;padding:16px;margin-top:4px;border:1px solid #e0e8d8;">
          <table width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse;">
            <tr>
              <td style="padding:4px 0;font-size:13px;color:#4b5563;font-weight:500;">Subtotal</td>
              <td align="right" style="padding:4px 0;font-size:13px;color:#111827;font-weight:600;">{{.Subtotal}}</td>
            </tr>
            <tr>
              <td style="padding:4px 0;font-size:13px;color:#4b5563;font-weight:500;">Shipping</td>
              <td align="right" style="padding:4px 0;font-size:13px;color:#111827;font-weight:600;">{{.ShippingFee}}</td>
            </tr>
            {{if .HasDiscount}}
            <tr>
              <td style="padding:4px 0;font-size:13px;color:#16a34a;font-weight:600;">Discount</td>
              <td align="right" style="padding:4px 0;font-size:13px;color:#16a34a;font-weight:600;">-{{.Discount}}</td>
            </tr>
            {{end}}
            {{if .HasFee}}
            <tr>
              <td style="padding:4px 0;font-size:13px;color:#4b5563;font-weight:500;">Payment Fee</td>
              <td align="right" style="padding:4px 0;font-size:13px;color:#111827;font-weight:600;">{{.Fee}}</td>
            </tr>
            {{end}}
            <tr>
              <td style="padding-top:14px;font-weight:800;font-size:18px;color:#0e331c;border-top:1px solid #cbd5e1;">Total</td>
              <td align="right" style="padding-top:14px;font-weight:800;font-size:18px;color:#0e331c;border-top:1px solid #cbd5e1;">{{.Total}}</td>
            </tr>
          </table>
        </div>

        <div style="text-align:center;margin-top:22px;">
          <a href="{{.ReceiptURL}}" style="display:inline-block;background-color:#0e331c;color:#ffffff;padding:12px 26px;border-radius:99px;text-decoration:none;font-weight:700;font-size:13px;text-transform:uppercase;letter-spacing:0.06em;">
            View Order Receipt
          </a>
        </div>
      </div>

      <div style="background-color:#fdfdfd;padding:24px;border-top:1px solid #e0e8d8;">
        <div style="font-size:13px;font-weight:800;text-transform:uppercase;letter-spacing:0.05em;border-bottom:2px solid #f0f5eb;padding-bottom:10px;margin-bottom:18px;color:#0e331c;">
          Delivery Details
        </div>
        <table width="100%" cellpadding="0" cellspacing="0" border="0">
          <tr>
            <td width="50%" valign="top" style="padding-right:12px;">
              <strong style="font-size:12px;text-transform:uppercase;color:#2e9e5b;letter-spacing:0.05em;">Shipping Address</strong>
              <div style="font-size:13px;color:#4b5563;line-height:1.6;margin-top:8px;font-weight:500;">
                {{if .ShippingAddress}}{{.ShippingAddress}}<br />{{end}}
                {{if .ShippingCity}}{{.ShippingCity}}{{if .ShippingZip}}, {{.ShippingZip}}{{end}}<br />{{end}}
                {{if .ShippingPhone}}{{.ShippingPhone}}{{end}}
              </div>
            </td>
            <td width="50%" valign="top">
              <strong style="font-size:12px;text-transform:uppercase;color:#2e9e5b;letter-spacing:0.05em;">Payment Info</strong>
              <div style="font-size:13px;color:#4b5563;line-height:1.6;margin-top:8px;font-weight:500;">
                {{.PaymentMethod}}<br />
                <span style="color:#0e331c;font-weight:700;">{{.PaymentStatus}}</span>
              </div>
            </td>
          </tr>
        </table>
      </div>
` + emailFooterHTML + `
    </div>
  </div>
</body>
</html>`))

	orderStatusTpl = htmltemplate.Must(htmltemplate.New("order_status_update").Parse(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8" /><meta name="viewport" content="width=device-width,initial-scale=1.0" /></head>
<body style="margin:0;padding:0;background-color:#f8fafc;font-family:'Inter',ui-sans-serif,system-ui,-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Arial,sans-serif;color:#111827;">
  <div style="padding:20px 8px;width:100%;box-sizing:border-box;">
    <div style="max-width:600px;margin:0 auto;background-color:#ffffff;border-radius:16px;overflow:hidden;box-shadow:0 4px 12px rgba(0,0,0,0.05);border:1px solid #e2e8f0;">` + emailHeaderHTML + `
      <div style="padding:28px 28px 0 28px;text-align:center;">
        {{if eq .Status "CANCELLED"}}
        <div style="display:inline-block;padding:6px 16px;background-color:#fef2f2;color:#dc2626;border-radius:99px;font-size:13px;font-weight:700;text-transform:uppercase;letter-spacing:0.06em;margin-bottom:16px;border:1px solid #fecaca;">
          {{.Status}}
        </div>
        {{else if eq .Status "COMPLETED"}}
        <div style="display:inline-block;padding:6px 16px;background-color:#f0fdf4;color:#16a34a;border-radius:99px;font-size:13px;font-weight:700;text-transform:uppercase;letter-spacing:0.06em;margin-bottom:16px;border:1px solid #bbf7d0;">
          {{.Status}}
        </div>
        {{else}}
        <div style="display:inline-block;padding:6px 16px;background-color:#fffbeb;color:#d97706;border-radius:99px;font-size:13px;font-weight:700;text-transform:uppercase;letter-spacing:0.06em;margin-bottom:16px;border:1px solid #fde68a;">
          {{.Status}}
        </div>
        {{end}}
        <h1 style="font-size:24px;font-weight:800;color:#0f172a;margin:0 0 10px 0;letter-spacing:-0.02em;">{{.Headline}}</h1>
        <p style="font-size:15px;line-height:1.6;color:#475569;margin:0 0 22px 0;">
          Hi {{.CustomerName}}, your order <strong>#{{.OrderID}}</strong> has been updated.
        </p>
      </div>

      <div style="padding:0 28px 28px 28px;">
        <div style="background-color:#f8fafc;border-radius:12px;padding:18px;border:1px solid #e2e8f0;margin-bottom:22px;">
          <p style="font-size:15px;line-height:1.6;color:#334155;margin:0;">
            {{.Message}}
          </p>
          {{if or .Courier .TrackingNumber}}
          <div style="margin-top:12px;padding-top:12px;border-top:1px solid #e2e8f0;font-size:13px;color:#475569;line-height:1.6;">
            {{if .Courier}}<strong>Courier:</strong> {{.Courier}}<br />{{end}}
            {{if .TrackingNumber}}<strong>Tracking Number:</strong> <span style="font-family:monospace;font-weight:700;color:#0f172a;">{{.TrackingNumber}}</span>{{end}}
          </div>
          {{end}}
        </div>

        <div style="text-align:center;">
          <a href="{{.ActionURL}}" style="display:inline-block;background-color:#0e331c;color:#ffffff;padding:13px 28px;border-radius:99px;text-decoration:none;font-weight:700;font-size:14px;text-transform:uppercase;letter-spacing:0.05em;">
            {{.ActionLabel}}
          </a>
        </div>
      </div>
` + emailFooterHTML + `
    </div>
  </div>
</body>
</html>`))

	passwordResetTpl = htmltemplate.Must(htmltemplate.New("password_reset_otp").Parse(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8" /><meta name="viewport" content="width=device-width,initial-scale=1.0" /></head>
<body style="margin:0;padding:0;background-color:#f8faf5;font-family:'Inter',ui-sans-serif,system-ui,-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Arial,sans-serif;color:#111827;">
  <div style="padding:16px 8px;width:100%;box-sizing:border-box;">
    <div style="max-width:600px;margin:0 auto;background-color:#ffffff;border-radius:16px;overflow:hidden;box-shadow:0 4px 24px rgba(46,158,91,0.08);border:1px solid #e0e8d8;">` + emailHeaderHTML + `
      <div style="padding:28px 24px;text-align:center;">
        <h1 style="font-size:24px;font-weight:800;text-transform:uppercase;letter-spacing:-0.03em;margin:0 0 8px 0;color:#0e331c;line-height:1.1;">
          Security Verification
        </h1>
        <p style="color:#2e9e5b;font-size:12px;font-weight:700;text-transform:uppercase;letter-spacing:0.1em;margin:0 0 20px 0;">
          PASSWORD RESET CODE
        </p>
        <p style="font-size:15px;line-height:1.6;color:#374151;margin:0 auto 20px auto;">
          We received a request to reset your NEVERBE ERP password. Use the verification code below to proceed:
        </p>
        <div style="background-color:#f8faf5;border-radius:12px;padding:18px;text-align:center;margin:20px 0;border:1px solid #e0e8d8;">
          <span style="font-size:32px;font-weight:800;letter-spacing:6px;color:#0e331c;">{{.Code}}</span>
        </div>
        <p style="font-size:13px;color:#6b7280;line-height:1.5;margin:0;">
          This code is valid for 5 minutes. If you did not request a password reset, please ignore this email.
        </p>
      </div>
` + emailFooterHTML + `
    </div>
  </div>
</body>
</html>`))

	notificationTpl = htmltemplate.Must(htmltemplate.New("generic_notification").Parse(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8" /><meta name="viewport" content="width=device-width,initial-scale=1.0" /></head>
<body style="margin:0;padding:0;background-color:#f8fafc;font-family:'Inter',ui-sans-serif,system-ui,-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Arial,sans-serif;color:#111827;">
  <div style="padding:20px 8px;width:100%;box-sizing:border-box;">
    <div style="max-width:600px;margin:0 auto;background-color:#ffffff;border-radius:16px;overflow:hidden;box-shadow:0 4px 12px rgba(0,0,0,0.05);border:1px solid #e2e8f0;">` + emailHeaderHTML + `
      <div style="padding:28px;">
        <h2 style="font-size:20px;font-weight:800;color:#0e331c;margin:0 0 16px 0;">{{.Subject}}</h2>
        <div style="font-size:15px;line-height:1.7;color:#334155;">
          {{range .Paragraphs}}
          <p style="margin:0 0 12px 0;">{{.}}</p>
          {{end}}
        </div>
      </div>
` + emailFooterHTML + `
    </div>
  </div>
</body>
</html>`))
)

// RenderOrderConfirmationEmail builds the English subject and sanitized HTML for an order confirmation email.
func (m *MessagingService) RenderOrderConfirmationEmail(o domain.Order) (string, string, error) {
	orderID := formatOrderDisplayID(o.OrderID)
	custName := resolveCustomerName(o.Customer)
	baseURL := m.webBaseURL()

	items := make([]orderConfirmItemVM, 0, len(o.Items))
	var subtotal float64
	for _, it := range o.Items {
		qty := it.Quantity
		if qty <= 0 {
			qty = 1
		}
		lineTotal := it.Price * float64(qty)
		subtotal += lineTotal
		thumb := ""
		if isHTTPURL(it.Thumbnail) {
			thumb = strings.TrimSpace(it.Thumbnail)
		}
		items = append(items, orderConfirmItemVM{
			Name:        firstNonEmpty(it.Name, "Product"),
			VariantName: strings.TrimSpace(it.VariantName),
			Size:        strings.TrimSpace(it.Size),
			Quantity:    qty,
			PriceLabel:  formatLKR(lineTotal),
			Thumbnail:   thumb,
		})
	}

	var shipAddr, shipCity, shipZip, shipPhone string
	if o.Customer != nil {
		shipAddr = firstNonEmpty(o.Customer.ShippingAddress, o.Customer.Address)
		shipCity = firstNonEmpty(o.Customer.ShippingCity, o.Customer.City)
		shipZip = firstNonEmpty(o.Customer.ShippingZip, o.Customer.Zip)
		shipPhone = firstNonEmpty(o.Customer.ShippingPhone, o.Customer.Phone)
	}

	data := orderConfirmEmailData{
		OrderID:         orderID,
		CustomerName:    custName,
		Items:           items,
		Subtotal:        formatLKR(subtotal),
		ShippingFee:     formatLKR(o.ShippingFee),
		HasDiscount:     o.Discount > 0,
		Discount:        formatLKR(o.Discount),
		HasFee:          o.Fee > 0,
		Fee:             formatLKR(o.Fee),
		Total:           formatLKR(o.Total),
		ShippingAddress: shipAddr,
		ShippingCity:    shipCity,
		ShippingZip:     shipZip,
		ShippingPhone:   shipPhone,
		PaymentMethod:   firstNonEmpty(o.PaymentMethod, "Online / Cash"),
		PaymentStatus:   firstNonEmpty(o.PaymentStatus, "Pending"),
		ReceiptURL:      baseURL + "/ebill/" + url.PathEscape(o.OrderID),
		HelpURL:         baseURL + "/contact",
		ReturnsURL:      baseURL + "/policies/shipping-return-policy",
	}

	var buf bytes.Buffer
	if err := orderConfirmTpl.Execute(&buf, data); err != nil {
		return "", "", err
	}
	return fmt.Sprintf("Got it. Order #%s", orderID), buf.String(), nil
}

// SendOrderConfirmationEmail sends the rendered English order confirmation email to the customer.
func (m *MessagingService) SendOrderConfirmationEmail(ctx context.Context, o domain.Order) error {
	if o.Customer == nil {
		return nil
	}
	email := strings.TrimSpace(o.Customer.Email)
	if email == "" {
		return nil
	}
	subject, html, err := m.RenderOrderConfirmationEmail(o)
	if err != nil {
		return err
	}
	return m.SendEmail(ctx, []string{email}, subject, html)
}

// RenderOrderStatusEmail builds the English subject and sanitized HTML for an order status notification email.
func (m *MessagingService) RenderOrderStatusEmail(o domain.Order, newStatus string) (string, string, error) {
	orderID := formatOrderDisplayID(o.OrderID)
	statusUpper := strings.ToUpper(strings.TrimSpace(newStatus))
	if statusUpper == "" {
		statusUpper = strings.ToUpper(firstNonEmpty(o.Status, "UPDATED"))
	}
	baseURL := m.webBaseURL()

	headline := "Order Update"
	message := fmt.Sprintf("Your order #%s status has been updated to %s.", orderID, statusUpper)
	actionURL := baseURL + "/ebill/" + url.PathEscape(o.OrderID)
	actionLabel := "View Order Receipt"

	switch statusUpper {
	case "COMPLETED":
		headline = "Order Shipped & Completed"
		if strings.TrimSpace(o.TrackingNumber) != "" {
			message = fmt.Sprintf("Great news! Your order #%s has been completed and handed over for delivery.", orderID)
		} else {
			message = fmt.Sprintf("Great news! Your order #%s has been completed and dispatched.", orderID)
		}
	case "CANCELLED":
		headline = "Order Cancelled"
		message = fmt.Sprintf("Your order #%s has been cancelled. If you have already completed an online payment or need further details, please reach out to our team.", orderID)
		actionURL = baseURL + "/contact"
		actionLabel = "Contact Support"
	case "PROCESSING":
		headline = "Order Is Being Prepared"
		message = fmt.Sprintf("Your order #%s is currently being processed and packed by our team. We'll notify you as soon as it ships.", orderID)
	}

	data := orderStatusEmailData{
		OrderID:        orderID,
		Status:         statusUpper,
		Headline:       headline,
		CustomerName:   resolveCustomerName(o.Customer),
		Message:        message,
		Courier:        strings.TrimSpace(o.Courier),
		TrackingNumber: strings.TrimSpace(o.TrackingNumber),
		ActionURL:      actionURL,
		ActionLabel:    actionLabel,
		HelpURL:        baseURL + "/contact",
		ReturnsURL:     baseURL + "/policies/shipping-return-policy",
	}

	var buf bytes.Buffer
	if err := orderStatusTpl.Execute(&buf, data); err != nil {
		return "", "", err
	}
	return fmt.Sprintf("Order Update: #%s - %s", orderID, statusUpper), buf.String(), nil
}

// SendOrderStatusEmail sends the rendered English status update email to the customer.
func (m *MessagingService) SendOrderStatusEmail(ctx context.Context, o domain.Order, newStatus string) error {
	if o.Customer == nil {
		return nil
	}
	email := strings.TrimSpace(o.Customer.Email)
	if email == "" {
		return nil
	}
	subject, html, err := m.RenderOrderStatusEmail(o, newStatus)
	if err != nil {
		return err
	}
	return m.SendEmail(ctx, []string{email}, subject, html)
}

// RenderPasswordResetOTPEmail builds the English subject and HTML for a password recovery OTP email.
func (m *MessagingService) RenderPasswordResetOTPEmail(code string) (string, string, error) {
	baseURL := m.webBaseURL()
	data := passwordResetEmailData{
		Code:       strings.TrimSpace(code),
		HelpURL:    baseURL + "/contact",
		ReturnsURL: baseURL + "/policies/shipping-return-policy",
	}
	var buf bytes.Buffer
	if err := passwordResetTpl.Execute(&buf, data); err != nil {
		return "", "", err
	}
	return "NEVERBE: Password Recovery Verification Code", buf.String(), nil
}

// SendPasswordResetOTPEmail dispatches a password reset OTP email to an ERP user.
func (m *MessagingService) SendPasswordResetOTPEmail(ctx context.Context, to, code string) error {
	dest := strings.TrimSpace(to)
	if dest == "" {
		return nil
	}
	subject, html, err := m.RenderPasswordResetOTPEmail(code)
	if err != nil {
		return err
	}
	return m.SendEmail(ctx, []string{dest}, subject, html)
}

// RenderNotificationEmail builds an HTML-escaped English branded email for manual ERP notifications.
func (m *MessagingService) RenderNotificationEmail(subject, plainTextBody string) (string, string, error) {
	subj := firstNonEmpty(subject, "Update from NEVERBE")
	normalized := strings.ReplaceAll(strings.TrimSpace(plainTextBody), "\r\n", "\n")
	rawLines := strings.Split(normalized, "\n")
	paragraphs := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			paragraphs = append(paragraphs, trimmed)
		}
	}
	if len(paragraphs) == 0 {
		paragraphs = append(paragraphs, "")
	}

	baseURL := m.webBaseURL()
	data := notificationEmailData{
		Subject:    subj,
		Paragraphs: paragraphs,
		HelpURL:    baseURL + "/contact",
		ReturnsURL: baseURL + "/policies/shipping-return-policy",
	}
	var buf bytes.Buffer
	if err := notificationTpl.Execute(&buf, data); err != nil {
		return "", "", err
	}
	return subj, buf.String(), nil
}

// SendNotificationEmail dispatches an English branded email for manual ERP notifications.
func (m *MessagingService) SendNotificationEmail(ctx context.Context, to, subject, plainTextBody string) error {
	dest := strings.TrimSpace(to)
	if dest == "" {
		return nil
	}
	subj, html, err := m.RenderNotificationEmail(subject, plainTextBody)
	if err != nil {
		return err
	}
	return m.SendEmail(ctx, []string{dest}, subj, html)
}
