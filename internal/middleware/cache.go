package middleware

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// PublicCacheControl sets browser and CDN cache headers for public read-only GET/HEAD routes.
// Error responses override Cache-Control to no-store in response.Error.
func PublicCacheControl(maxAge, sMaxAge, staleWhileRevalidate time.Duration) gin.HandlerFunc {
	headerVal := fmt.Sprintf(
		"public, max-age=%d, s-maxage=%d, stale-while-revalidate=%d",
		int(maxAge.Seconds()),
		int(sMaxAge.Seconds()),
		int(staleWhileRevalidate.Seconds()),
	)
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
			c.Header("Cache-Control", headerVal)
		}
		c.Next()
	}
}

// NoStore ensures responses are never cached by browsers or CDNs.
func NoStore() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}
