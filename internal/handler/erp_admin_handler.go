package handler

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/response"
	"server/internal/service"
)

// ERPAdminHandler exposes ERP Users, Roles, Spammers, and Staff Password Reset endpoints.
type ERPAdminHandler struct {
	svc *service.AdminService
}

// NewERPAdminHandler creates an ERPAdminHandler.
func NewERPAdminHandler(svc *service.AdminService) *ERPAdminHandler {
	return &ERPAdminHandler{svc: svc}
}

// ==================== Users ====================

func (h *ERPAdminHandler) ListUsers(c *gin.Context) {
	pg := httputil.ParsePagination(c, 20, 200)
	role := strings.TrimSpace(c.DefaultQuery("role", "all"))
	status := strings.TrimSpace(c.DefaultQuery("status", "all"))

	res, err := h.svc.ListUsers(c.Request.Context(), pg.Page, pg.Size, pg.Search, role, status)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, res)
}

func (h *ERPAdminHandler) CreateUser(c *gin.Context) {
	var body struct {
		Username    string `json:"username"`
		Email       string `json:"email"`
		PhoneNumber string `json:"phoneNumber"`
		PhotoURL    string `json:"photoURL"`
		Role        string `json:"role"`
		Password    string `json:"password"`
		Status      *bool  `json:"status"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}
	status := true
	if body.Status != nil {
		status = *body.Status
	}

	userID, err := h.svc.CreateUser(c.Request.Context(), body.Username, body.Email, body.PhoneNumber, body.PhotoURL, body.Role, body.Password, status)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, gin.H{"userId": userID})
}

func (h *ERPAdminHandler) UpdateUser(c *gin.Context) {
	var body struct {
		Username    string `json:"username"`
		Email       string `json:"email"`
		PhoneNumber string `json:"phoneNumber"`
		PhotoURL    string `json:"photoURL"`
		Role        string `json:"role"`
		Password    string `json:"password"`
		Status      *bool  `json:"status"`
	}
	if err := httputil.BindPayload(c, &body); err != nil {
		response.HandleError(c, err)
		return
	}

	if err := h.svc.UpdateUser(c.Request.Context(), c.Param("userId"), body.Username, body.Email, body.PhoneNumber, body.PhotoURL, body.Role, body.Password, body.Status); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "User updated successfully"})
}

func (h *ERPAdminHandler) DeleteUser(c *gin.Context) {
	if err := h.svc.DeleteUser(c.Request.Context(), c.Param("userId")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "User deleted successfully"})
}

// ==================== Roles ====================

func (h *ERPAdminHandler) ListRoles(c *gin.Context) {
	roles, perms, err := h.svc.ListRoles(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"roles": roles, "permissions": perms})
}

func (h *ERPAdminHandler) GetRole(c *gin.Context) {
	role, err := h.svc.GetRole(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, role)
}

func (h *ERPAdminHandler) CreateRole(c *gin.Context) {
	var input domain.Role
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	roleID, err := h.svc.CreateRole(c.Request.Context(), input)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, gin.H{"message": "Role created", "roleId": roleID})
}

func (h *ERPAdminHandler) UpdateRole(c *gin.Context) {
	var input domain.Role
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	if err := h.svc.UpdateRole(c.Request.Context(), c.Param("id"), input); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Role updated"})
}

func (h *ERPAdminHandler) DeleteRole(c *gin.Context) {
	if err := h.svc.DeleteRole(c.Request.Context(), c.Param("id")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"message": "Role deleted"})
}

// ==================== Spammers ====================

func (h *ERPAdminHandler) ListSpammers(c *gin.Context) {
	list, err := h.svc.ListSpammers(c.Request.Context())
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, list)
}

func (h *ERPAdminHandler) CreateSpammer(c *gin.Context) {
	var input domain.SpammerRecord
	if err := httputil.BindPayload(c, &input); err != nil {
		response.HandleError(c, err)
		return
	}
	created, err := h.svc.CreateSpammer(c.Request.Context(), input)
	if err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusCreated, created)
}

func (h *ERPAdminHandler) DeleteSpammer(c *gin.Context) {
	if err := h.svc.DeleteSpammer(c.Request.Context(), c.Param("id")); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Spammer record deleted"})
}

func (h *ERPAdminHandler) CheckSpammer(c *gin.Context) {
	res, err := h.svc.CheckSpammer(
		c.Request.Context(),
		c.Query("phone"),
		c.Query("email"),
		c.Query("name"),
		c.Query("address"),
	)
	if err != nil {
		response.JSON(c, http.StatusOK, gin.H{"isBlacklisted": false})
		return
	}
	response.JSON(c, http.StatusOK, res)
}

// ==================== Password Reset ====================

func (h *ERPAdminHandler) RequestPasswordReset(c *gin.Context) {
	var body struct {
		Email       string `json:"email"`
		PhoneNumber string `json:"phoneNumber"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Email == "" || body.PhoneNumber == "" {
		response.Error(c, http.StatusBadRequest, "Missing email or phone number", nil)
		return
	}
	if err := h.svc.RequestPasswordReset(c.Request.Context(), body.Email, body.PhoneNumber); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "OTP sent successfully to email."})
}

func (h *ERPAdminHandler) VerifyPasswordResetEmail(c *gin.Context) {
	var body struct {
		Email string `json:"email"`
		OTP   string `json:"otp"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Email == "" || body.OTP == "" {
		response.Error(c, http.StatusBadRequest, "Missing email or OTP code", nil)
		return
	}
	if err := h.svc.VerifyPasswordResetEmail(c.Request.Context(), body.Email, body.OTP); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Email OTP verified. OTP sent to registered phone number."})
}

func (h *ERPAdminHandler) ResetPassword(c *gin.Context) {
	var body struct {
		Email           string `json:"email"`
		PhoneNumber     string `json:"phoneNumber"`
		PhoneOTP        string `json:"phoneOtp"`
		Password        string `json:"password"`
		ConfirmPassword string `json:"confirmPassword"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Email == "" || body.PhoneNumber == "" || body.PhoneOTP == "" || body.Password == "" || body.ConfirmPassword == "" {
		response.Error(c, http.StatusBadRequest, "Missing required fields", nil)
		return
	}
	if body.Password != body.ConfirmPassword {
		response.Error(c, http.StatusBadRequest, "Passwords do not match", nil)
		return
	}
	if err := h.svc.ResetPasswordWithPhoneOTP(c.Request.Context(), body.Email, body.PhoneNumber, body.PhoneOTP, body.Password); err != nil {
		response.HandleError(c, err)
		return
	}
	response.JSON(c, http.StatusOK, gin.H{"success": true, "message": "Password updated successfully."})
}
