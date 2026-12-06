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
