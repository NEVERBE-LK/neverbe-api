package middleware

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRequestIDAndSlogAccessLogger(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var buf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(orig) })

	r := gin.New()
	r.Use(RequestID(), SlogAccessLogger(), SlogRecovery())
	r.GET("/ping/:id", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	// 1. Generates X-Request-Id when missing and emits JSON slog entry
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "/ping/42", nil)
	r.ServeHTTP(w1, req1)

	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w1.Code)
	}
	genID := w1.Header().Get(RequestIDHeader)
	if len(genID) != 32 {
		t.Fatalf("expected 32-char generated X-Request-Id, got %q", genID)
	}
	var log1 map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &log1); err != nil {
		t.Fatalf("expected valid JSON slog output, got %q (%v)", buf.String(), err)
	}
	if log1["msg"] != "http access" || log1["request_id"] != genID || log1["route"] != "/ping/:id" || int(log1["status"].(float64)) != 200 {
		t.Fatalf("unexpected access log payload: %+v", log1)
	}

	// 2. Preserves valid caller-supplied X-Request-Id and rejects unsafe header injection
	buf.Reset()
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/ping/99", nil)
	req2.Header.Set(RequestIDHeader, "cf-trace-abc123")
	r.ServeHTTP(w2, req2)
	if got := w2.Header().Get(RequestIDHeader); got != "cf-trace-abc123" {
		t.Fatalf("expected preserved request ID, got %q", got)
	}

	buf.Reset()
	w3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodGet, "/ping/99", nil)
	req3.Header.Set(RequestIDHeader, "bad\nnewline injection")
	r.ServeHTTP(w3, req3)
	if got := w3.Header().Get(RequestIDHeader); strings.ContainsAny(got, "\n ") || len(got) != 32 {
		t.Fatalf("expected injected request ID to be replaced with generated 32-char token, got %q", got)
	}
}

func TestSlogRecoveryLogsJSONPanicAndReturns500(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var buf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(orig) })

	r := gin.New()
	r.Use(RequestID(), SlogAccessLogger(), SlogRecovery())
	r.GET("/boom", func(c *gin.Context) {
		panic("unexpected nil deref")
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/boom", nil)
	req.Header.Set(RequestIDHeader, "panic-trace-1")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected panic + access JSON log lines, got %q", buf.String())
	}
	var panicRec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &panicRec); err != nil {
		t.Fatalf("expected JSON panic log line, got %q", lines[0])
	}
	if panicRec["msg"] != "panic recovered" || panicRec["request_id"] != "panic-trace-1" || panicRec["level"] != "ERROR" {
		t.Fatalf("unexpected panic log payload: %+v", panicRec)
	}
}
