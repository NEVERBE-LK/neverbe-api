package handler

import (
	"context"
	"database/sql"
	"net/http"
	"runtime"
	"time"

	"github.com/gin-gonic/gin"
	"server/internal/response"
	"server/internal/storage"
)

// HealthHandler reports service, MySQL, R2, and Go memory health.
type HealthHandler struct {
	env       string
	db        *sql.DB
	r2        *storage.R2Client
	startedAt time.Time
}

func NewHealthHandler(env string, db *sql.DB, r2 *storage.R2Client, startedAt time.Time) *HealthHandler {
	return &HealthHandler{
		env:       env,
		db:        db,
		r2:        r2,
		startedAt: startedAt,
	}
}

func (h *HealthHandler) Check(c *gin.Context) {
	mysqlStatus := "not_configured"
	httpStatus := http.StatusOK

	if h.db != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if err := h.db.PingContext(ctx); err != nil {
			mysqlStatus = "unhealthy"
			httpStatus = http.StatusServiceUnavailable
		} else {
			mysqlStatus = "ok"
		}
	}

	r2Status := "not_configured"
	if h.r2 != nil {
		r2Status = "configured"
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	response.JSON(c, httpStatus, gin.H{
		"success": httpStatus == http.StatusOK,
		"status":  map[bool]string{true: "ok", false: "degraded"}[httpStatus == http.StatusOK],
		"env":     h.env,
		"uptime":  time.Since(h.startedAt).Round(time.Second).String(),
		"services": gin.H{
			"mysql": mysqlStatus,
			"r2":    r2Status,
		},
		"runtime": gin.H{
			"goroutines": runtime.NumGoroutine(),
			"alloc_mb":   mem.Alloc / 1024 / 1024,
			"sys_mb":     mem.Sys / 1024 / 1024,
		},
	})
}
