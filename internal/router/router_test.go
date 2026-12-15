package router_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"server/internal/config"
	"server/internal/router"
)

func TestHealthEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := config.Config{Env: "testing", JWTSecret: "health-secret"}

	db, err := sql.Open("mysql", "unused@tcp(127.0.0.1:3306)/unused")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	withoutDB := router.New(cfg, nil, nil)
	withUnavailableDB := router.New(cfg, db, nil)
	for _, tc := range []struct {
		name       string
		engine     *gin.Engine
		path       string
		statusCode int
		status     string
	}{
		{"liveness with unavailable database", withUnavailableDB, "/livez", http.StatusOK, "ok"},
		{"health without configured database", withoutDB, "/health", http.StatusOK, "ok"},
		{"versioned health without configured database", withoutDB, "/api/v1/health", http.StatusOK, "ok"},
		{"health with unavailable database", withUnavailableDB, "/health", http.StatusServiceUnavailable, "degraded"},
		{"versioned health with unavailable database", withUnavailableDB, "/api/v1/health", http.StatusServiceUnavailable, "degraded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tc.engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if rec.Code != tc.statusCode {
				t.Fatalf("expected status %d, got %d (%s)", tc.statusCode, rec.Code, rec.Body)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("expected Cache-Control no-store, got %q", got)
			}
			var body map[string]any
			if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if len(body) != 3 || body["status"] != tc.status || body["success"] != (tc.statusCode == http.StatusOK) || body["version"] != config.Version {
				t.Fatalf("unexpected health payload: %+v", body)
			}
		})
	}
}

func TestHealthEndpointWithLiveDB(t *testing.T) {
	env := newTestEnv(t)
	w := env.doReq(http.MethodGet, "/api/v1/health", "", nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on live /health, got %d (%s)", w.Code, w.Body.String())
	}
}

func TestNotFoundReturnsEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	eng := router.New(config.Config{Env: "testing", JWTSecret: "test"}, nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/does-not-exist", nil)
	rec := httptest.NewRecorder()
	eng.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
	var env struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Success {
		t.Fatalf("expected JSON failure envelope on 404, got %s", rec.Body.String())
	}
}

func TestProductionCORSAllowedOrigins(t *testing.T) {
	gin.SetMode(gin.TestMode)
	eng := router.New(config.Config{
		Env:            "production",
		JWTSecret:      "cors-test-secret",
		AllowedOrigins: config.ProductionAllowedOrigins(),
	}, nil, nil)

	for _, origin := range []string{
		"https://neverbe.lk",
		"https://www.neverbe.lk",
		"https://erp.neverbe.lk",
		"https://www.erp.neverbe.lk",
		"https://pos.neverbe.lk",
		"https://www.pos.neverbe.lk",
		"tauri://localhost",
		"http://tauri.localhost",
		"https://tauri.localhost",
	} {
		// Preflight check
		pre := httptest.NewRequest(http.MethodOptions, "/api/v1/health", nil)
		pre.Header.Set("Origin", origin)
		pre.Header.Set("Access-Control-Request-Method", "POST")
		pre.Header.Set("Access-Control-Request-Headers", "Authorization, Content-Type, X-Guest-Id")
		preW := httptest.NewRecorder()
		eng.ServeHTTP(preW, pre)

		if preW.Header().Get("Access-Control-Allow-Origin") != origin {
			t.Fatalf("preflight Access-Control-Allow-Origin=%q for %q", preW.Header().Get("Access-Control-Allow-Origin"), origin)
		}
		if preW.Header().Get("Access-Control-Allow-Credentials") != "true" {
			t.Fatalf("preflight Access-Control-Allow-Credentials=%q for %q", preW.Header().Get("Access-Control-Allow-Credentials"), origin)
		}

		// Standard GET check
		get := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
		get.Header.Set("Origin", origin)
		getW := httptest.NewRecorder()
		eng.ServeHTTP(getW, get)
		if getW.Header().Get("Access-Control-Allow-Origin") != origin {
			t.Fatalf("GET Access-Control-Allow-Origin=%q for %q", getW.Header().Get("Access-Control-Allow-Origin"), origin)
		}
	}

	// Untrusted origin must not receive Access-Control-Allow-Origin
	badReq := httptest.NewRequest(http.MethodOptions, "/api/v1/health", nil)
	badReq.Header.Set("Origin", "https://evil.example.com")
	badReq.Header.Set("Access-Control-Request-Method", "GET")
	badW := httptest.NewRecorder()
	eng.ServeHTTP(badW, badReq)
	if got := badW.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("expected untrusted origin to be rejected without CORS header, got %q", got)
	}
}

func TestGinRouteRegistryIntegrity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	eng := router.New(config.Config{Env: "testing", JWTSecret: "audit-secret"}, nil, nil)

	routes := eng.Routes()
	if len(routes) < 230 {
		t.Fatalf("expected at least 230 registered Gin routes, got %d", len(routes))
	}

	ginSet := make(map[string]bool, len(routes))
	for _, rt := range routes {
		ginSet[rt.Method+" "+rt.Path] = true
	}

	required := []string{
		"POST /api/v1/auth/login",
		"POST /api/v1/auth/logout",
		"GET /api/v1/auth/me",
		"GET /api/v1/erp/dashboard/summary",
		"GET /api/v1/erp/reports/pnl",
		"GET /api/v1/erp/reports/sales/daily-summary",
		"POST /api/v1/erp/ai/generate-description",
		"GET /api/v1/erp/orders",
		"GET /api/v1/erp/finance/dashboard",
		"GET /api/v1/erp/inventory",
		"GET /api/v1/pos/stocks",
		"POST /api/v1/pos/orders",
		"POST /api/v1/pos/exchange",
		"GET /api/v1/web/products",
		"POST /api/v1/web/orders",
		"POST /api/v1/web/fraud-check",
		"POST /api/v1/web/ipg/payhere/notify",
		"POST /api/v1/web/ipg/koko/notify",
	}
	for _, ep := range required {
		if !ginSet[ep] {
			t.Fatalf("missing required Gin route %q", ep)
		}
	}
}

func TestPublicRateLimitingAndExemptions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	eng := router.New(config.Config{Env: "testing", JWTSecret: "rate-limit-secret"}, nil, nil)

	// 1. Public login endpoint throttles after burst (10) per trusted Cloudflare client IP,
	//    while separating distinct CF-Connecting-IP visitors arriving via loopback Caddy (127.0.0.1).
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
		req.RemoteAddr = "127.0.0.1:4321"
		req.Header.Set("CF-Connecting-IP", "203.0.113.50")
		rec := httptest.NewRecorder()
		eng.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("unexpected 429 within auth burst at request %d", i)
		}
	}
	blockedReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	blockedReq.RemoteAddr = "127.0.0.1:4321"
	blockedReq.Header.Set("CF-Connecting-IP", "203.0.113.50")
	blockedRec := httptest.NewRecorder()
	eng.ServeHTTP(blockedRec, blockedReq)
	if blockedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after exceeding auth burst, got %d", blockedRec.Code)
	}

	// Another visitor behind the same loopback Caddy proxy gets a fresh bucket.
	otherReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	otherReq.RemoteAddr = "127.0.0.1:4321"
	otherReq.Header.Set("CF-Connecting-IP", "203.0.113.51")
	otherRec := httptest.NewRecorder()
	eng.ServeHTTP(otherRec, otherReq)
	if otherRec.Code == http.StatusTooManyRequests {
		t.Fatal("expected distinct CF-Connecting-IP visitor not to share rate limit bucket")
	}

	// 2. Non-public / authenticated routes (ERP/POS) must NOT be rate limited.
	for i := 0; i < 75; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/erp/notifications", nil)
		req.RemoteAddr = "127.0.0.1:4321"
		req.Header.Set("CF-Connecting-IP", "203.0.113.99")
		rec := httptest.NewRecorder()
		eng.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("expected non-public ERP route never to return 429 (hit at %d)", i)
		}
	}

	// 3. Public storefront /web routes allow burst up to 60 and throttle on 61st rapid request.
	for i := 0; i < 60; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/web/products", nil)
		req.RemoteAddr = "127.0.0.1:4321"
		req.Header.Set("CF-Connecting-IP", "203.0.113.88")
		rec := httptest.NewRecorder()
		eng.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("unexpected 429 within public web burst at request %d", i)
		}
	}
	webBlocked := httptest.NewRequest(http.MethodGet, "/api/v1/web/products", nil)
	webBlocked.RemoteAddr = "127.0.0.1:4321"
	webBlocked.Header.Set("CF-Connecting-IP", "203.0.113.88")
	webBlockedRec := httptest.NewRecorder()
	eng.ServeHTTP(webBlockedRec, webBlocked)
	if webBlockedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after exceeding public web burst, got %d", webBlockedRec.Code)
	}

	// 4. Payment gateway IPN notify callbacks on /web/ipg/*/notify must remain exempt past global burst (60).
	for i := 0; i < 75; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/web/ipg/payhere/notify", nil)
		req.RemoteAddr = "127.0.0.1:4321"
		req.Header.Set("CF-Connecting-IP", "198.51.100.77")
		rec := httptest.NewRecorder()
		eng.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("expected IPG notify webhook never to return 429 (hit at %d)", i)
		}
	}
}
