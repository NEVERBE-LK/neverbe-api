package handler

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"server/internal/config"
	"server/internal/response"
)

// HealthHandler checks whether the API is live and ready to serve requests.
type HealthHandler struct {
	db *sql.DB
}

func NewHealthHandler(db *sql.DB) *HealthHandler {
	return &HealthHandler{db: db}
}

func (h *HealthHandler) Live(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	response.JSON(c, http.StatusOK, gin.H{"status": "ok", "success": true, "version": config.Version})
}

func (h *HealthHandler) Check(c *gin.Context) {
	if h.db != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()

		if err := h.db.PingContext(ctx); err != nil {
			c.Header("Cache-Control", "no-store")
			response.JSON(c, http.StatusServiceUnavailable, gin.H{"status": "degraded", "success": false, "version": config.Version})
			return
		}
	}

	h.Live(c)
}
