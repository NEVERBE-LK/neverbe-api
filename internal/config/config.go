package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Version is the semantic application version (overridden at build time via -ldflags).
var Version = "1.0.0"

// MinProductionSecretLength is the minimum accepted character length for production cryptographic secrets.
const MinProductionSecretLength = 32

// Config holds runtime configuration loaded from environment variables.
type Config struct {
	BindAddr          string
	Port              string
	Env               string
	MySQLDSN          string
	MySQLMaxOpenConns int
	MySQLMaxIdleConns int
	MySQLConnMaxLife  time.Duration
	R2AccountID       string
	R2AccessKeyID     string
	R2SecretAccessKey string
	R2BucketName      string
	R2PublicURL       string
	R2KeyPrefix       string
	AllowedOrigins    []string
	JWTSecret         string
	JWTTTL            time.Duration
	RateLimitDisabled bool

	// External integrations & messaging
	MailtrapAPIKey     string
	MailFrom           string
	MailFromName       string
	TextAPIKey         string
	PayHereMerchantID  string
	PayHereSecret      string
	PayHereURL         string
	PayHereSandbox     bool
	KokoAPIKey         string
	KokoMerchantID     string
	KokoPrivateKey     string
	KokoPublicKey      string
	KokoRedirectURL    string
	GeminiAPIKey       string
	GooglePlacesAPIKey string
	RecaptchaSecretKey string
	EncryptionKey      string
	WebBaseURL          string
	ERPBaseURL          string
	POSBaseURL          string
	APIURL              string
	GeoRestrictEnabled  bool
	GeoAllowedCountries []string
	EdgeGeoBypassToken  string
}

// DefaultGeoAllowedCountries returns ISO 3166-1 alpha-2 codes for Sri Lanka and major Sri Lankan
// overseas employment and diaspora countries.
func DefaultGeoAllowedCountries() []string {
	return []string{
		"LK", // Sri Lanka
		"AE", // United Arab Emirates
		"SA", // Saudi Arabia
		"QA", // Qatar
		"KW", // Kuwait
		"OM", // Oman
		"BH", // Bahrain
		"JO", // Jordan
		"IL", // Israel
		"KR", // South Korea
		"JP", // Japan
		"SG", // Singapore
		"MY", // Malaysia
		"MV", // Maldives
		"GB", // United Kingdom
		"IT", // Italy
		"DE", // Germany
		"FR", // France
		"RO", // Romania
		"CY", // Cyprus
		"CH", // Switzerland
		"AU", // Australia
		"NZ", // New Zealand
		"CA", // Canada
		"US", // United States
	}
}

func resolveGeoAllowedCountries() []string {
	if raw := strings.TrimSpace(os.Getenv("GEO_ALLOWED_COUNTRIES")); raw != "" {
		parts := splitCSV(raw)
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if code := strings.ToUpper(strings.TrimSpace(p)); len(code) == 2 {
				out = append(out, code)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return DefaultGeoAllowedCountries()
}

func resolveGeoRestrictEnabled(env string) bool {
	if raw := strings.TrimSpace(os.Getenv("GEO_RESTRICT_ENABLED")); raw != "" {
		return strings.EqualFold(raw, "true") || raw == "1"
	}
	return strings.EqualFold(env, "production")
}

// ProductionAllowedOrigins returns the production CORS origin whitelist across Storefront, ERP, and POS.
func ProductionAllowedOrigins() []string {
	return []string{
		"https://neverbe.lk",
		"https://www.neverbe.lk",
		"https://erp.neverbe.lk",
		"https://www.erp.neverbe.lk",
		"https://pos.neverbe.lk",
		"https://www.pos.neverbe.lk",
		"tauri://localhost",
		"http://tauri.localhost",
		"https://tauri.localhost",
	}
}

func resolveAllowedOrigins(env string) []string {
	if raw := strings.TrimSpace(os.Getenv("ALLOWED_ORIGINS")); raw != "" {
		return splitCSV(raw)
	}
	if strings.EqualFold(env, "production") {
		return ProductionAllowedOrigins()
	}
	return []string{"*"}
}

// Load reads environment variables into a Config with safe defaults.
func Load() Config {
	env := getEnv("APP_ENV", "testing")
	jwtSecret := strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if jwtSecret == "" && !strings.EqualFold(env, "production") {
		jwtSecret = "neverbe-testing-jwt-secret-change-me"
	}

	mailtrapKey := strings.TrimSpace(os.Getenv("MAILTRAP_API_KEY"))
	if mailtrapKey == "" {
		mailtrapKey = strings.TrimSpace(os.Getenv("MAILTRAP_TOKEN"))
	}

	return Config{
		BindAddr:          strings.TrimSpace(os.Getenv("BIND_ADDR")),
		Port:              getEnv("PORT", "8080"),
		Env:               env,
		MySQLDSN:          os.Getenv("MYSQL_DSN"),
		MySQLMaxOpenConns: getEnvInt("MYSQL_MAX_OPEN_CONNS", 25),
		MySQLMaxIdleConns: getEnvInt("MYSQL_MAX_IDLE_CONNS", 10),
		MySQLConnMaxLife:  time.Duration(getEnvInt("MYSQL_CONN_MAX_LIFETIME_SEC", 300)) * time.Second,
		R2AccountID:       os.Getenv("R2_ACCOUNT_ID"),
		R2AccessKeyID:     os.Getenv("R2_ACCESS_KEY_ID"),
		R2SecretAccessKey: os.Getenv("R2_SECRET_ACCESS_KEY"),
		R2BucketName:      os.Getenv("R2_BUCKET_NAME"),
		R2PublicURL:       strings.TrimRight(os.Getenv("R2_PUBLIC_URL"), "/"),
		R2KeyPrefix:       strings.Trim(os.Getenv("R2_KEY_PREFIX"), "/"),
		AllowedOrigins:    resolveAllowedOrigins(env),
		JWTSecret:         jwtSecret,
		JWTTTL:            time.Duration(getEnvInt("JWT_TTL_HOURS", 24)) * time.Hour,
		RateLimitDisabled: strings.EqualFold(getEnv("RATE_LIMIT_ENABLED", "true"), "false") || strings.EqualFold(getEnv("RATE_LIMIT_DISABLED", "false"), "true"),

		MailtrapAPIKey:     mailtrapKey,
		MailFrom:           getEnv("MAIL_FROM", "orders@neverbe.lk"),
		MailFromName:       getEnv("MAIL_FROM_NAME", "neverbe."),
		TextAPIKey:         strings.TrimSpace(os.Getenv("TEXT_API_KEY")),
		PayHereMerchantID:  strings.TrimSpace(os.Getenv("PAYHERE_MERCHANT_ID")),
		PayHereSecret:      strings.TrimSpace(os.Getenv("PAYHERE_MERCHANT_SECRET")),
		PayHereURL:         firstNonEmptyEnv("PAYHERE_URL", "NEXT_PUBLIC_PAYHERE_URL", "https://www.payhere.lk/pay/checkout"),
		PayHereSandbox:     strings.EqualFold(getEnv("PAYHERE_SANDBOX", ""), "true"),
		KokoAPIKey:         strings.TrimSpace(os.Getenv("KOKO_API_KEY")),
		KokoMerchantID:     strings.TrimSpace(os.Getenv("KOKO_MERCHANT_ID")),
		KokoPrivateKey:     strings.TrimSpace(os.Getenv("KOKO_PRIVATE_KEY")),
		KokoPublicKey:      strings.TrimSpace(os.Getenv("KOKO_PUBLIC_KEY")),
		KokoRedirectURL:    firstNonEmptyEnv("KOKO_REDIRECT_URL", "NEXT_PUBLIC_KOKO_REDIRECT_URL", "https://prodapi.paykoko.com/api/merchants/orderCreate"),
		GeminiAPIKey:       strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GooglePlacesAPIKey: strings.TrimSpace(os.Getenv("GOOGLE_PLACES_API_KEY")),
		RecaptchaSecretKey: strings.TrimSpace(os.Getenv("RECAPTCHA_SECRET_KEY")),
		EncryptionKey:      strings.TrimSpace(os.Getenv("ENCRYPTION_KEY")),
		WebBaseURL:          NormalizeWebBaseURL(getEnv("WEB_BASE_URL", "https://neverbe.lk")),
		ERPBaseURL:          strings.TrimRight(getEnv("ERP_BASE_URL", "https://erp.neverbe.lk"), "/"),
		POSBaseURL:          strings.TrimRight(getEnv("POS_BASE_URL", "https://pos.neverbe.lk"), "/"),
		APIURL:              strings.TrimRight(getEnv("API_URL", "https://api.neverbe.lk"), "/"),
		GeoRestrictEnabled:  resolveGeoRestrictEnabled(env),
		GeoAllowedCountries: resolveGeoAllowedCountries(),
		EdgeGeoBypassToken:  strings.TrimSpace(os.Getenv("EDGE_GEO_BYPASS_TOKEN")),
	}
}

// NormalizeWebBaseURL canonicalizes storefront base URLs to the apex origin (https://neverbe.lk)
// without trailing slashes so generated eBill links avoid misconfigured www redirects.
func NormalizeWebBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "https://neverbe.lk"
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + strings.TrimLeft(trimmed, "/")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "https://neverbe.lk"
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme == "" {
		u.Scheme = "https"
	}
	u.Host = strings.ToLower(u.Host)
	if u.Host == "www.neverbe.lk" {
		u.Host = "neverbe.lk"
	}
	cleanedPath := strings.TrimRight(u.Path, "/")
	if cleanedPath == "/neverbe.lk" || strings.HasPrefix(cleanedPath, "/neverbe.lk/") {
		cleanedPath = strings.TrimPrefix(cleanedPath, "/neverbe.lk")
	}
	u.Path = strings.TrimRight(cleanedPath, "/")
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/")
}

func firstNonEmptyEnv(primary, secondary, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(primary)); v != "" {
		return v
	}
	if secondary != "" {
		if v := strings.TrimSpace(os.Getenv(secondary)); v != "" {
			return v
		}
	}
	return fallback
}

func (c Config) IsProduction() bool {
	return strings.EqualFold(c.Env, "production")
}

// Validate enforces fail-fast configuration checks before booting the server in production.
func (c Config) Validate() error {
	if !c.IsProduction() {
		return nil
	}
	var errs []error
	if strings.TrimSpace(c.MySQLDSN) == "" {
		errs = append(errs, errors.New("MYSQL_DSN is required when APP_ENV=production"))
	}
	if err := validateProdSecret("JWT_SECRET", c.JWTSecret); err != nil {
		errs = append(errs, err)
	}
	if err := validateProdSecret("ENCRYPTION_KEY", c.EncryptionKey); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func validateProdSecret(name, val string) error {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return fmt.Errorf("%s is required when APP_ENV=production", name)
	}
	if len(trimmed) < MinProductionSecretLength {
		return fmt.Errorf("%s must be at least %d characters when APP_ENV=production (got %d)", name, MinProductionSecretLength, len(trimmed))
	}
	lower := strings.ToLower(trimmed)
	for _, marker := range []string{"change_this", "change-me", "neverbe-testing"} {
		if strings.Contains(lower, marker) {
			return fmt.Errorf("%s must not use a placeholder or testing secret in production", name)
		}
	}
	return nil
}

func (c Config) IsTesting() bool {
	return strings.EqualFold(c.Env, "testing")
}

func (c Config) HasR2() bool {
	return c.R2AccountID != "" && c.R2AccessKeyID != "" && c.R2SecretAccessKey != "" && c.R2BucketName != ""
}

func getEnv(key, fallback string) string {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		return val
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(val)
	if err != nil {
		return fallback
	}
	return parsed
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return []string{"*"}
	}
	return out
}
