package middleware

import (
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"server/internal/auth"
	"server/internal/response"
)

const (
	// RequestIDHeader is the HTTP header carrying the distributed correlation ID.
	RequestIDHeader = "X-Request-Id"
	// RequestIDContextKey stores the correlation ID in the Gin context.
	RequestIDContextKey = "request_id"
)

// sanitizeRequestID allows safe, printable ASCII correlation tokens up to 128 bytes.
func sanitizeRequestID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 128 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		isAllowedPunct := c == '-' || c == '_' || c == '.' || c == ':'
		if !isAlphaNum && !isAllowedPunct {
			return ""
		}
	}
	return s
}

// RequestID assigns or preserves a sanitized X-Request-Id on every request and response.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		reqID := sanitizeRequestID(c.GetHeader(RequestIDHeader))
		if reqID == "" {
			if id, err := auth.NewSessionID(); err == nil && id != "" {
				reqID = id
			} else {
				reqID = fmt.Sprintf("req-%d", time.Now().UnixNano())
			}
		}
		c.Set(RequestIDContextKey, reqID)
		c.Writer.Header().Set(RequestIDHeader, reqID)
		c.Next()
	}
}

// SlogAccessLogger emits one structured JSON slog record per HTTP request with correlation metadata.
func SlogAccessLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		status := c.Writer.Status()
		latencyMs := math.Round(float64(time.Since(start).Microseconds())/10.0) / 100.0
		bytesOut := c.Writer.Size()
		if bytesOut < 0 {
			bytesOut = 0
		}

		level := slog.LevelInfo
		if status >= 500 {
			level = slog.LevelError
		} else if status >= 400 {
			level = slog.LevelWarn
		}

		attrs := []slog.Attr{
			slog.String("request_id", c.GetString(RequestIDContextKey)),
			slog.String("method", c.Request.Method),
			slog.String("path", c.Request.URL.Path),
			slog.String("route", c.FullPath()),
			slog.Int("status", status),
			slog.Float64("latency_ms", latencyMs),
			slog.String("client_ip", c.ClientIP()),
			slog.Int("bytes_out", bytesOut),
		}
		if len(c.Errors) > 0 {
			attrs = append(attrs, slog.String("errors", c.Errors.String()))
		}

		slog.Default().LogAttrs(c.Request.Context(), level, "http access", attrs...)
	}
}

// SlogRecovery intercepts handler panics, logs structured JSON slog error details + stack, and returns 500 JSON.
func SlogRecovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Default().Error(
					"panic recovered",
					"request_id", c.GetString(RequestIDContextKey),
					"method", c.Request.Method,
					"path", c.Request.URL.Path,
					"client_ip", c.ClientIP(),
					"panic", fmt.Sprint(rec),
					"stack", string(debug.Stack()),
				)
				if !c.Writer.Written() {
					response.Error(c, http.StatusInternalServerError, "Internal Server Error", nil)
				}
				c.Abort()
			}
		}()
		c.Next()
	}
}
