package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"server/internal/config"
)

func TestGeoRestrict(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := config.Config{
		GeoRestrictEnabled:  true,
		GeoAllowedCountries: []string{"LK", "AE", "SA", "GB", "AU"},
		EdgeGeoBypassToken:  "edge-secret-123",
	}

	r := gin.New()
	r.Use(GeoRestrict(cfg))
	r.GET("/health", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/api/v1/web/products", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.POST("/api/v1/web/orders", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.POST("/api/v1/web/ipg/payhere/notify", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/api/v1/erp/dashboard/summary", func(c *gin.Context) { c.Status(http.StatusOK) })

	cases := []struct {
		name    string
		method  string
		path    string
		country string
		ua      string
		bypass  string
		want    int
	}{
		{"no header (local/tests)", http.MethodGet, "/api/v1/web/products", "", "Mozilla/5.0", "", http.StatusOK},
		{"Sri Lanka allowed", http.MethodGet, "/api/v1/web/products", "LK", "Mozilla/5.0", "", http.StatusOK},
		{"UAE allowed", http.MethodGet, "/api/v1/web/products", "ae", "Mozilla/5.0", "", http.StatusOK},
		{"blocked country human", http.MethodGet, "/api/v1/web/products", "RU", "Mozilla/5.0", "", http.StatusForbidden},
		{"blocked country Tor", http.MethodGet, "/api/v1/web/products", "T1", "Mozilla/5.0", "", http.StatusForbidden},
		{"blocked country Googlebot GET web allowed", http.MethodGet, "/api/v1/web/products", "IE", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)", "", http.StatusOK},
		{"blocked country WhatsApp GET web allowed", http.MethodGet, "/api/v1/web/products", "BR", "WhatsApp/2.23.20.0", "", http.StatusOK},
		{"blocked country Googlebot POST orders blocked", http.MethodPost, "/api/v1/web/orders", "IE", "Googlebot/2.1", "", http.StatusForbidden},
		{"blocked country Googlebot ERP blocked", http.MethodGet, "/api/v1/erp/dashboard/summary", "IE", "Googlebot/2.1", "", http.StatusForbidden},
		{"blocked country health check allowed", http.MethodGet, "/health", "US", "curl/8.0", "", http.StatusOK},
		{"blocked country PayHere IPN allowed", http.MethodPost, "/api/v1/web/ipg/payhere/notify", "SG", "PayHere", "", http.StatusOK},
		{"blocked country edge worker bypass allowed", http.MethodGet, "/api/v1/web/products", "IN", "Cloudflare-Workers", "edge-secret-123", http.StatusOK},
		{"blocked country wrong edge bypass rejected", http.MethodGet, "/api/v1/web/products", "IN", "Cloudflare-Workers", "wrong", http.StatusForbidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.country != "" {
				req.Header.Set("CF-IPCountry", tc.country)
			}
			if tc.ua != "" {
				req.Header.Set("User-Agent", tc.ua)
			}
			if tc.bypass != "" {
				req.Header.Set("X-Edge-Geo-Bypass", tc.bypass)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d (body=%s)", w.Code, tc.want, w.Body.String())
			}
		})
	}
}
