package middleware

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"server/internal/config"
)

var knownCrawlerSubstrings = []string{
	"googlebot",
	"google-inspectiontool",
	"googleother",
	"storebot-google",
	"adsbot-google",
	"mediapartners-google",
	"apis-google",
	"bingbot",
	"bingpreview",
	"msnbot",
	"slurp",
	"duckduckbot",
	"baiduspider",
	"yandexbot",
	"applebot",
	"facebookexternalhit",
	"facebot",
	"whatsapp",
	"twitterbot",
	"linkedinbot",
	"pinterest",
	"telegrambot",
	"slackbot",
	"discordbot",
	"ahrefsbot",
	"semrushbot",
	"gptbot",
	"claudebot",
	"oai-searchbot",
	"perplexitybot",
	"bytespider",
}

// IsSearchOrSocialCrawler returns true if the User-Agent identifies a known search, SEO, AI-search,
// or social link-preview crawler.
func IsSearchOrSocialCrawler(ua string) bool {
	lower := strings.ToLower(strings.TrimSpace(ua))
	if lower == "" {
		return false
	}
	for _, token := range knownCrawlerSubstrings {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

func isGeoExemptPath(path string) bool {
	switch path {
	case "/livez",
		"/health",
		"/api/v1/health",
		"/api/v1/web/ipg/payhere/notify",
		"/api/v1/web/ipg/koko/notify":
		return true
	default:
		return false
	}
}

// GeoRestrict restricts origin traffic to allowed countries (Sri Lanka and major Sri Lankan
// overseas employment/diaspora countries) while always allowing health checks, IPN webhooks,
// verified edge worker SEO subrequests, and public GET/HEAD requests from search/social crawlers.
func GeoRestrict(cfg config.Config) gin.HandlerFunc {
	if !cfg.GeoRestrictEnabled {
		return func(c *gin.Context) { c.Next() }
	}

	allowed := make(map[string]struct{}, len(cfg.GeoAllowedCountries))
	for _, code := range cfg.GeoAllowedCountries {
		if c := strings.ToUpper(strings.TrimSpace(code)); c != "" {
			allowed[c] = struct{}{}
		}
	}
	bypassToken := strings.TrimSpace(cfg.EdgeGeoBypassToken)

	return func(c *gin.Context) {
		// Always allow CORS preflight so browser receives proper CORS headers or let non-preflight carry geo check.
		if c.Request.Method == http.MethodOptions {
			c.Next()
			return
		}

		if isGeoExemptPath(c.Request.URL.Path) {
			c.Next()
			return
		}

		// Local / direct loopback or test requests without Cloudflare CF-IPCountry pass through.
		country := strings.ToUpper(strings.TrimSpace(c.GetHeader("CF-IPCountry")))
		if country == "" {
			c.Next()
			return
		}

		if _, ok := allowed[country]; ok {
			c.Next()
			return
		}

		// Allow Cloudflare Worker subrequests carrying the shared edge bypass token.
		if bypassToken != "" {
			got := strings.TrimSpace(c.GetHeader("X-Edge-Geo-Bypass"))
			if len(got) == len(bypassToken) && subtle.ConstantTimeCompare([]byte(got), []byte(bypassToken)) == 1 {
				c.Next()
				return
			}
		}

		// Allow SEO, search, and social crawlers only on read-only public storefront endpoints.
		if (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) &&
			strings.HasPrefix(c.Request.URL.Path, "/api/v1/web/") &&
			IsSearchOrSocialCrawler(c.Request.UserAgent()) {
			c.Next()
			return
		}

		c.Header("Cache-Control", "no-store")
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"success": false,
			"code":    "REGION_BLOCKED",
			"message": "Service is currently available only in Sri Lanka and supported overseas regions.",
			"country": country,
		})
	}
}
