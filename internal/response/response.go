package response

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"server/internal/apperror"
)

// Envelope matches the standard API JSON response contract.
type Envelope struct {
	Success bool   `json:"success"`
	Message string `json:"message,omitempty"`
	Data    any    `json:"data,omitempty"`
	Error   any    `json:"error,omitempty"`
}

// JSON writes any payload directly as JSON.
func JSON(c *gin.Context, status int, payload any) {
	c.JSON(status, payload)
}

// Success writes a standardized success envelope.
func Success(c *gin.Context, status int, data any, message string) {
	if message == "" {
		message = "Success"
	}
	c.JSON(status, Envelope{
		Success: true,
		Message: message,
		Data:    data,
	})
}

// Error writes a standardized error envelope and prevents error responses from being cached.
func Error(c *gin.Context, status int, message string, errDetail any) {
	if message == "" {
		message = http.StatusText(status)
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, Envelope{
		Success: false,
		Message: message,
		Error:   errDetail,
	})
}

// HandleError maps structured *apperror.AppError instances (or unexpected errors) to HTTP responses.
func HandleError(c *gin.Context, err error) {
	reqID := c.Writer.Header().Get("X-Request-Id")
	if appErr, ok := apperror.As(err); ok {
		if appErr.Code >= 500 && appErr.Err != nil {
			slog.Error("api request failed", "request_id", reqID, "path", c.FullPath(), "status", appErr.Code, "error", appErr.Err)
		}
		Error(c, appErr.Code, appErr.Message, nil)
		return
	}
	slog.Error("unexpected api error", "request_id", reqID, "path", c.FullPath(), "error", err)
	Error(c, http.StatusInternalServerError, "Internal Server Error", nil)
}
