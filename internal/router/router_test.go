package router_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"server/internal/config"
	"server/internal/router"
)

func TestHealthEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	eng := router.New(config.Config{Env: "testing", JWTSecret: "health-secret"}, nil, nil, time.Now())

	for _, ep := range []string{"/health", "/api/v1/health"} {
		req := httptest.NewRequest(http.MethodGet, ep, nil)
		rec := httptest.NewRecorder()
		eng.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("%s expected status 200, got %d", ep, rec.Code)
		}
		var body struct {
			Success  bool              `json:"success"`
			Status   string            `json:"status"`
			Services map[string]string `json:"services"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("%s decode response: %v", ep, err)
		}
		if !body.Success || body.Status != "ok" {
			t.Fatalf("%s unexpected health payload: %+v", ep, body)
		}
		if body.Services["mysql"] != "not_configured" || body.Services["r2"] != "not_configured" {
			t.Fatalf("%s unexpected services map: %+v", ep, body.Services)
		}
	}
}

func TestHealthEndpointWithLiveDB(t *testing.T) {
	env := newTestEnv(t)
	w := env.doReq(http.MethodGet, "/api/v1/health", "", nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on live /health, got %d (%s)", w.Code, w.Body.String())
	}
	var body struct {
		Services map[string]string `json:"services"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if body.Services["mysql"] != "ok" {
		t.Fatalf("expected mysql=ok with live DB, got %+v", body.Services)
	}
}

func TestNotFoundReturnsEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	eng := router.New(config.Config{Env: "testing", JWTSecret: "test"}, nil, nil, time.Now())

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
	}, nil, nil, time.Now())

	for _, origin := range []string{
		"https://neverbe.lk",
		"https://www.neverbe.lk",
		"https://erp.neverbe.lk",
		"https://www.erp.neverbe.lk",
		"https://pos.neverbe.lk",
		"https://www.pos.neverbe.lk",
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
	eng := router.New(config.Config{Env: "testing", JWTSecret: "audit-secret"}, nil, nil, time.Now())

	routes := eng.Routes()
	if len(routes) < 250 {
		t.Fatalf("expected at least 250 registered Gin routes, got %d", len(routes))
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
