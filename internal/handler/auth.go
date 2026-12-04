package handler

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"server/internal/httputil"
	"server/internal/middleware"
	"server/internal/response"
	"server/internal/service"
)

// AuthHandler exposes stateful JWT authentication and credential verification endpoints.
type AuthHandler struct {
	svc *service.AuthService
}

// NewAuthHandler creates a thin Gin handler backed by AuthService.
func NewAuthHandler(svc *service.AuthService) *AuthHandler {
	return &AuthHandler{svc: svc}
}

type loginPayload struct {
	Email    string `json:"email" form:"email"`
	Username string `json:"username" form:"username"`
	Password string `json:"password" form:"password"`
}

type verifyPayload struct {
	Email              string `json:"email"`
	Username           string `json:"username"`
	Password           string `json:"password"`
	RequiredPermission string `json:"requiredPermission"`
}

func (h *AuthHandler) Login(c *gin.Context) {
	var req loginPayload
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}

	identifier := strings.TrimSpace(req.Email)
	if identifier == "" {
		identifier = strings.TrimSpace(req.Username)
	}

	token, user, err := h.svc.Login(
		c.Request.Context(),
		identifier,
		req.Password,
		c.Request.UserAgent(),
		c.ClientIP(),
	)
	if err != nil {
		response.HandleError(c, err)
		return
	}

	response.JSON(c, http.StatusOK, gin.H{
		"token": token,
		"user":  user,
	})
}

func (h *AuthHandler) Me(c *gin.Context) {
	claims := middleware.GetClaims(c)
	if claims == nil {
		response.Error(c, http.StatusUnauthorized, "Unauthorized", nil)
		return
	}

	user, err := h.svc.GetProfile(c.Request.Context(), claims.UserID)
	if err != nil {
		response.HandleError(c, err)
		return
	}

	response.JSON(c, http.StatusOK, gin.H{
		"user": user,
	})
}

func (h *AuthHandler) Logout(c *gin.Context) {
	h.svc.Logout(c.Request.Context(), c.GetHeader("Authorization"))
	response.Success(c, http.StatusOK, nil, "Logged out successfully")
}

func (h *AuthHandler) VerifyCredentials(c *gin.Context) {
	var req verifyPayload
	if err := httputil.BindPayload(c, &req); err != nil {
		response.HandleError(c, err)
		return
	}

	identifier := strings.TrimSpace(req.Email)
	if identifier == "" {
		identifier = strings.TrimSpace(req.Username)
	}

	user, err := h.svc.VerifyCredentials(c.Request.Context(), identifier, req.Password, req.RequiredPermission)
	if err != nil {
		response.HandleError(c, err)
		return
	}

	response.JSON(c, http.StatusOK, gin.H{
		"success": true,
		"user": gin.H{
			"email": user.Email,
			"role":  user.Role,
		},
	})
}
