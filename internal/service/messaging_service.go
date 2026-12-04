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
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"

	"server/internal/apperror"
	"server/internal/auth"
	"server/internal/config"
	"server/internal/domain"
	"server/internal/repository"
)

// MessagingService centralizes Email (Mailtrap HTTP), SMS (TextIt.biz HTTP), template rendering, and OTP helpers.
type MessagingService struct {
	cfg          config.Config
	settingsRepo *repository.SettingsRepository
	httpClient   *http.Client
	smsEndpoint  string
}

// NewMessagingService creates a MessagingService.
func NewMessagingService(cfg config.Config, settingsRepo *repository.SettingsRepository) *MessagingService {
	return &MessagingService{
		cfg:          cfg,
		settingsRepo: settingsRepo,
		httpClient:   &http.Client{Timeout: 10 * time.Second},
		smsEndpoint:  "https://api.textit.biz/",
	}
}

// Config returns the active messaging/application configuration.
func (m *MessagingService) Config() config.Config {
	return m.cfg
}

// RenderMultilingualSMS renders non-empty EN/SI/TA blocks joined with blank lines.
func RenderMultilingualSMS(tpl *domain.SMSTemplate, vars map[string]string) string {
	if tpl == nil {
		return ""
	}
	var parts []string
	for _, raw := range []string{tpl.EN, tpl.SI, tpl.TA} {
		if strings.TrimSpace(raw) != "" {
			parts = append(parts, RenderTemplate(raw, vars))
		}
	}
	return strings.Join(parts, "\n\n")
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

// RenderTemplate substitutes `{{varName}}` placeholders across a template string.
func RenderTemplate(tpl string, vars map[string]string) string {
	out := tpl
	for k, v := range vars {
		out = strings.ReplaceAll(out, "{{"+k+"}}", v)
	}
	return out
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

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://send.api.mailtrap.io/api/send", bytes.NewReader(b))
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

// SendTemplateEmail loads a template from mail_templates, renders variables, and delivers via Mailtrap.
func (m *MessagingService) SendTemplateEmail(ctx context.Context, to []string, templateRef string, vars map[string]string) error {
	if m.settingsRepo == nil {
		return apperror.ServiceUnavailable("Database not configured")
	}
	tpl, err := m.settingsRepo.GetMailTemplate(ctx, templateRef)
	if err != nil {
		return err
	}
	subj := RenderTemplate(tpl.Subject, vars)
	html := RenderTemplate(tpl.HTML, vars)
	return m.SendEmail(ctx, to, subj, html)
}

// SendSMS dispatches an SMS via TextIt.biz API (or logs cleanly in dev if TEXT_API_KEY is unset).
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

// IssueOTP checks rate-limit cooldown, creates an OTP hash row, and returns the plaintext code.
func (m *MessagingService) IssueOTP(ctx context.Context, phoneKey, email, purpose string, ttl time.Duration) (string, error) {
	if m.settingsRepo == nil {
		return "", apperror.ServiceUnavailable("Database not configured")
	}
	now := time.Now().UTC()
	last, err := m.settingsRepo.FindLatestOTP(ctx, phoneKey)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", apperror.Internal("Failed to check OTP cooldown", err)
	}
	if err == nil && last != nil {
		since := now.Unix() - last.CreatedTS
		if since < 60 {
			return "", apperror.BadRequest(fmt.Sprintf("Please wait %d seconds before requesting another code.", 60-since))
		}
	}

	code := GenerateNumericOTP()
	ref := auth.NewRef("otp-", 10, true)
	if err := m.settingsRepo.CreateOTP(ctx, ref, phoneKey, email, HashOTP(code), purpose, now.Add(ttl)); err != nil {
		return "", apperror.Internal("Failed to store OTP", err)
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
