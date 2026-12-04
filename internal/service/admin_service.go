package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"server/internal/apperror"
	"server/internal/auth"
	"server/internal/domain"
	"server/internal/repository"
)

// AdminService implements ERP users, roles, spammers blacklist, and password-reset flows.
type AdminService struct {
	repo         *repository.AdminRepository
	settingsRepo *repository.SettingsRepository
	msg          *MessagingService
}

// NewAdminService creates an AdminService.
func NewAdminService(repo *repository.AdminRepository, settingsRepo *repository.SettingsRepository, msg *MessagingService) *AdminService {
	return &AdminService{repo: repo, settingsRepo: settingsRepo, msg: msg}
}

func (s *AdminService) requireRepo() error {
	if s.repo == nil {
		return apperror.ServiceUnavailable("Database not configured")
	}
	return nil
}

// ==================== Users ====================

func (s *AdminService) ListUsers(ctx context.Context, page, size int, search, role, status string) (map[string]any, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	users, total, err := s.repo.ListUsers(ctx, page, size, search, role, status)
	if err != nil {
		return nil, apperror.Internal("Failed to load users", err)
	}
	return map[string]any{
		"users":   users,
		"total":   total,
		"page":    page,
		"size":    size,
		"hasMore": len(users) == size,
	}, nil
}

func (s *AdminService) CreateUser(ctx context.Context, username, email, phone, photoURL, roleRef, password string, status bool) (string, error) {
	if err := s.requireRepo(); err != nil {
		return "", err
	}
	email = strings.TrimSpace(strings.ToLower(email))
	if email == "" || strings.TrimSpace(username) == "" {
		return "", apperror.BadRequest("Username and email are required")
	}
	if strings.TrimSpace(password) == "" {
		return "", apperror.BadRequest("Password is required")
	}
	if _, err := s.repo.FindUserByRefOrEmail(ctx, email); err == nil {
		return "", apperror.Conflict("A user with this email already exists")
	}

	if roleRef == "" {
		roleRef = "customer"
	}
	if _, _, err := s.repo.FindRoleByRef(ctx, roleRef); errors.Is(err, sql.ErrNoRows) {
		return "", apperror.BadRequest("Invalid role selected")
	} else if err != nil {
		return "", apperror.Internal("Failed to validate role", err)
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		return "", apperror.Internal("Failed to hash password", err)
	}

	ref := auth.NewRef("usr-", 10, false)
	createdRef, err := s.repo.CreateUser(ctx, ref, strings.TrimSpace(username), email, phone, photoURL, roleRef, hash, status)
	if err != nil {
		return "", apperror.Internal("Failed to create user", err)
	}
	return createdRef, nil
}

func (s *AdminService) UpdateUser(ctx context.Context, userRef string, username, email, phone, photoURL, roleRef, password string, status *bool) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	if _, err := s.repo.FindUserByRefOrEmail(ctx, userRef); errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("User not found")
	} else if err != nil {
		return apperror.Internal("Failed to load user", err)
	}

	var roleID *uint64
	if strings.TrimSpace(roleRef) != "" {
		id, _, err := s.repo.FindRoleByRef(ctx, roleRef)
		if errors.Is(err, sql.ErrNoRows) {
			return apperror.BadRequest("Invalid role")
		}
		if err != nil {
			return apperror.Internal("Failed to validate role", err)
		}
		roleID = &id
	}

	var passwordHash string
	if strings.TrimSpace(password) != "" {
		h, err := auth.HashPassword(password)
		if err != nil {
			return apperror.Internal("Failed to hash password", err)
		}
		passwordHash = h
	}

	if err := s.repo.UpdateUser(ctx, userRef, strings.TrimSpace(username), strings.TrimSpace(email), strings.TrimSpace(phone), photoURL, roleRef, roleID, passwordHash, status); err != nil {
		return apperror.Internal("Failed to update user", err)
	}
	return nil
}

func (s *AdminService) DeleteUser(ctx context.Context, userRef string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	if _, err := s.repo.FindUserByRefOrEmail(ctx, userRef); errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("User not found")
	} else if err != nil {
		return apperror.Internal("Failed to load user", err)
	}
	if err := s.repo.SoftDeleteUser(ctx, userRef); err != nil {
		return apperror.Internal("Failed to delete user", err)
	}
	return nil
}

// ==================== Password Reset (3-step OTP) ====================

func (s *AdminService) RequestPasswordReset(ctx context.Context, email, phoneNumber string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	user, err := s.repo.FindUserByRefOrEmail(ctx, strings.TrimSpace(email))
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("User account with this email not found")
	}
	if err != nil {
		return apperror.Internal("Failed to load user", err)
	}
	if strings.TrimSpace(user.PhoneNumber) == "" {
		return apperror.BadRequest("No registered phone number found for this user. Please contact administration.")
	}
	if NormalizePhone(user.PhoneNumber) != NormalizePhone(phoneNumber) {
		return apperror.BadRequest("Provided phone number does not match our records.")
	}

	phoneKey := "email_" + strings.ToLower(strings.TrimSpace(user.Email))
	code, err := s.msg.IssueOTP(ctx, phoneKey, user.Email, "password_reset_email", 5*time.Minute)
	if err != nil {
		return err
	}

	if s.settingsRepo != nil {
		if _, err := s.settingsRepo.GetMailTemplate(ctx, "password_reset_otp"); errors.Is(err, sql.ErrNoRows) {
			_ = s.settingsRepo.UpsertMailTemplate(
				ctx,
				"password_reset_otp",
				"NEVERBE: Password Recovery Verification Code",
				`<div style="font-family:sans-serif;padding:24px;"><h2>Security Verification</h2><p>Your password reset verification code is:</p><h1 style="letter-spacing:6px;">{{otp}}</h1><p>Valid for 5 minutes.</p></div>`,
			)
		}
	}

	if err := s.msg.SendTemplateEmail(ctx, []string{user.Email}, "password_reset_otp", map[string]string{"otp": code}); err != nil {
		return apperror.Internal("Failed to send OTP to email. Please try again later.", err)
	}
	return nil
}

func (s *AdminService) VerifyPasswordResetEmail(ctx context.Context, email, otp string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	emailLower := strings.ToLower(strings.TrimSpace(email))
	user, err := s.repo.FindUserByRefOrEmail(ctx, emailLower)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("User not found")
	}
	if err != nil {
		return apperror.Internal("Failed to load user", err)
	}
	if strings.TrimSpace(user.PhoneNumber) == "" {
		return apperror.BadRequest("Could not retrieve user phone number.")
	}

	if err := s.msg.VerifyStoredOTP(ctx, "email_"+emailLower, otp, true); err != nil {
		return err
	}

	phoneOTP, err := s.msg.IssueOTP(ctx, user.PhoneNumber, user.Email, "password_reset_phone", 5*time.Minute)
	if err != nil {
		return err
	}

	text := fmt.Sprintf("Neverbe: Your password reset verification code is %s. Valid for 5 minutes.", phoneOTP)
	if s.settingsRepo != nil {
		if tpl, tplErr := s.settingsRepo.GetSMSTemplate(ctx, "PASSWORD_RESET_OTP"); tplErr == nil && tpl.EN != "" {
			text = RenderTemplate(tpl.EN, map[string]string{"otp": phoneOTP})
		}
	}
	_ = s.msg.SendSMS(ctx, user.PhoneNumber, text)
	return nil
}

func (s *AdminService) ResetPasswordWithPhoneOTP(ctx context.Context, email, phoneNumber, phoneOTP, newPassword string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	user, err := s.repo.FindUserByRefOrEmail(ctx, strings.TrimSpace(email))
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("User not found.")
	}
	if err != nil {
		return apperror.Internal("Failed to load user", err)
	}
	if strings.TrimSpace(user.PhoneNumber) == "" || NormalizePhone(user.PhoneNumber) != NormalizePhone(phoneNumber) {
		return apperror.BadRequest("User credentials mismatch.")
	}
	if len(newPassword) < 6 {
		return apperror.BadRequest("Password must be at least 6 characters")
	}

	if err := s.msg.VerifyStoredOTP(ctx, user.PhoneNumber, phoneOTP, true); err != nil {
		return err
	}

	hash, err := auth.HashPassword(newPassword)
	if err != nil {
		return apperror.Internal("Failed to hash new password", err)
	}
	if err := s.repo.UpdateUser(ctx, user.UserID, "", "", "", "", "", nil, hash, nil); err != nil {
		return apperror.Internal("Failed to reset password", err)
	}
	return nil
}

// ==================== Roles ====================

func (s *AdminService) ListRoles(ctx context.Context) ([]domain.Role, []domain.PermissionDefinition, error) {
	if err := s.requireRepo(); err != nil {
		return nil, nil, err
	}
	roles, err := s.repo.ListRoles(ctx)
	if err != nil {
		return nil, nil, apperror.Internal("Failed to load roles", err)
	}
	return roles, GetAllPermissions(), nil
}

func (s *AdminService) GetRole(ctx context.Context, ref string) (*domain.Role, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	_, rl, err := s.repo.FindRoleByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Role not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load role", err)
	}
	return rl, nil
}

func (s *AdminService) CreateRole(ctx context.Context, rl domain.Role) (string, error) {
	if err := s.requireRepo(); err != nil {
		return "", err
	}
	ref := strings.ToLower(strings.TrimSpace(rl.ID))
	if ref == "" {
		ref = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(rl.Name), " ", "_"))
	}
	if ref == "" {
		return "", apperror.BadRequest("Role ID and name are required")
	}
	if _, _, err := s.repo.FindRoleByRef(ctx, ref); err == nil {
		return "", apperror.Conflict(fmt.Sprintf("Role with ID %s already exists", ref))
	}
	rl.ID = ref
	if rl.Name == "" {
		rl.Name = strings.ToUpper(ref)
	}
	if rl.Permissions == nil {
		rl.Permissions = []string{}
	}
	if err := s.repo.CreateRole(ctx, rl); err != nil {
		return "", apperror.Internal("Failed to create role", err)
	}
	return ref, nil
}

func (s *AdminService) UpdateRole(ctx context.Context, ref string, patch domain.Role) error {
	existing, err := s.GetRole(ctx, ref)
	if err != nil {
		return err
	}
	updated := *existing
	if strings.TrimSpace(patch.Name) != "" {
		updated.Name = strings.TrimSpace(patch.Name)
	}
	if patch.Description != "" {
		updated.Description = patch.Description
	}
	if patch.Permissions != nil {
		updated.Permissions = patch.Permissions
	}
	if err := s.repo.UpdateRole(ctx, ref, updated); err != nil {
		return apperror.Internal("Failed to update role", err)
	}
	return nil
}

func (s *AdminService) DeleteRole(ctx context.Context, ref string) error {
	rl, err := s.GetRole(ctx, ref)
	if err != nil {
		return err
	}
	if rl.IsSystem {
		return apperror.Forbidden("Cannot delete system role")
	}
	if err := s.repo.DeleteRole(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete role", err)
	}
	return nil
}

// ==================== Spammers ====================

func (s *AdminService) ListSpammers(ctx context.Context) ([]domain.SpammerRecord, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListSpammers(ctx)
	if err != nil {
		return nil, apperror.Internal("Failed to load spammers", err)
	}
	return list, nil
}

func (s *AdminService) CreateSpammer(ctx context.Context, input domain.SpammerRecord) (*domain.SpammerRecord, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Phone) == "" && strings.TrimSpace(input.Email) == "" {
		return nil, apperror.BadRequest("Phone number or Email is required")
	}
	if strings.TrimSpace(input.Severity) == "" {
		switch {
		case strings.Contains(input.Reason, "Fraudulent") || strings.Contains(input.Reason, "Fake"):
			input.Severity = "CRITICAL"
		case strings.Contains(input.Reason, "Blacklist"):
			input.Severity = "BLACKLISTED"
		default:
			input.Severity = "HIGH"
		}
	}
	if strings.TrimSpace(input.Reason) == "" {
		input.Reason = "Manual Anti-Spam Blacklist"
	}
	input.ID = auth.NewRef("spm-", 8, false)
	created, err := s.repo.CreateSpammer(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to create spammer record", err)
	}
	return created, nil
}

func (s *AdminService) DeleteSpammer(ctx context.Context, ref string) error {
	if err := s.requireRepo(); err != nil {
		return err
	}
	if err := s.repo.DeleteSpammer(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete spammer record", err)
	}
	return nil
}

func (s *AdminService) CheckSpammer(ctx context.Context, phone, email, name, address string) (domain.SpammerCheckResult, error) {
	if err := s.requireRepo(); err != nil {
		return domain.SpammerCheckResult{}, err
	}
	records, err := s.repo.ListSpammers(ctx)
	if err != nil {
		return domain.SpammerCheckResult{}, apperror.Internal("Failed to check blacklist", err)
	}

	targetPhone := FormatPhoneForSMS(phone)
	targetEmail := strings.ToLower(strings.TrimSpace(email))
	targetName := strings.ToLower(strings.TrimSpace(name))
	targetAddr := strings.ToLower(strings.TrimSpace(address))

	for i := range records {
		rec := records[i]
		if targetPhone != "" {
			recPhone := FormatPhoneForSMS(rec.Phone)
			if recPhone != "" && phonesMatch(targetPhone, recPhone) {
				reason := rec.Reason
				if reason == "" {
					reason = "Blacklisted Spammer"
				}
				return domain.SpammerCheckResult{IsBlacklisted: true, Reason: reason, MatchField: "phone", Record: &rec}, nil
			}
		}
		if targetEmail != "" && strings.ToLower(strings.TrimSpace(rec.Email)) == targetEmail {
			reason := rec.Reason
			if reason == "" {
				reason = "Blacklisted Spammer"
			}
			return domain.SpammerCheckResult{IsBlacklisted: true, Reason: reason, MatchField: "email", Record: &rec}, nil
		}
		if len(targetName) > 2 && strings.ToLower(strings.TrimSpace(rec.Name)) == targetName {
			reason := rec.Reason
			if reason == "" {
				reason = "Blacklisted Spammer"
			}
			return domain.SpammerCheckResult{IsBlacklisted: true, Reason: reason, MatchField: "name", Record: &rec}, nil
		}
		recAddr := strings.ToLower(strings.TrimSpace(rec.Address))
		if len(targetAddr) > 5 && len(recAddr) > 5 && (recAddr == targetAddr || strings.Contains(recAddr, targetAddr) || strings.Contains(targetAddr, recAddr)) {
			reason := rec.Reason
			if reason == "" {
				reason = "Blacklisted Spammer"
			}
			return domain.SpammerCheckResult{IsBlacklisted: true, Reason: reason, MatchField: "address", Record: &rec}, nil
		}
	}
	return domain.SpammerCheckResult{IsBlacklisted: false}, nil
}

func phonesMatch(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) >= 9 && len(b) >= 9 {
		return a[len(a)-9:] == b[len(b)-9:]
	}
	return false
}

// GetAllPermissions returns the canonical permission dictionary rendered in ERP Role Management.
func GetAllPermissions() []domain.PermissionDefinition {
	return []domain.PermissionDefinition{
		{Key: "manage_roles", Label: "Manage Roles & Permissions", Group: "Security"},
		{Key: "view_dashboard", Label: "View Dashboard", Group: "Dashboard"},
		{Key: "view_users", Label: "View Users", Group: "Security"},
		{Key: "create_users", Label: "Create Users", Group: "Security"},
		{Key: "update_users", Label: "Update Users", Group: "Security"},
		{Key: "delete_users", Label: "Delete Users", Group: "Security"},
		{Key: "view_master_data", Label: "View Master Data", Group: "Master Data"},
		{Key: "create_master_data", Label: "Create Master Data", Group: "Master Data"},
		{Key: "update_master_data", Label: "Update Master Data", Group: "Master Data"},
		{Key: "delete_master_data", Label: "Delete Master Data", Group: "Master Data"},
		{Key: "view_inventory", Label: "View Stock Overview", Group: "Inventory"},
		{Key: "update_inventory", Label: "Update Stock", Group: "Inventory"},
		{Key: "view_adjustments", Label: "View Adjustments", Group: "Inventory"},
		{Key: "create_adjustments", Label: "Create Adjustments", Group: "Inventory"},
		{Key: "view_suppliers", Label: "View Suppliers", Group: "Inventory"},
		{Key: "create_suppliers", Label: "Create Suppliers", Group: "Inventory"},
		{Key: "update_suppliers", Label: "Update Suppliers", Group: "Inventory"},
		{Key: "delete_suppliers", Label: "Delete Suppliers", Group: "Inventory"},
		{Key: "view_purchase_orders", Label: "View Purchase Orders", Group: "Purchase Orders"},
		{Key: "create_purchase_orders", Label: "Create Purchase Orders", Group: "Purchase Orders"},
		{Key: "update_purchase_orders", Label: "Update Purchase Orders", Group: "Purchase Orders"},
		{Key: "view_grn", Label: "View Goods Received", Group: "Goods Received"},
		{Key: "create_grn", Label: "Create GRN", Group: "Goods Received"},
		{Key: "approve_po", Label: "Approve Purchase Orders", Group: "Purchase Orders"},
		{Key: "approve_grn", Label: "Approve Goods Received Notes", Group: "Goods Received"},
		{Key: "view_orders", Label: "View Orders", Group: "Orders"},
		{Key: "create_orders", Label: "Create Orders", Group: "Orders"},
		{Key: "update_orders", Label: "Update Orders", Group: "Orders"},
		{Key: "delete_orders", Label: "Delete/Cancel Orders", Group: "Orders"},
		{Key: "view_finance", Label: "View Finance Dashboard", Group: "Finance"},
		{Key: "view_petty_cash", Label: "View Petty Cash", Group: "Finance"},
		{Key: "create_petty_cash", Label: "Create Petty Cash Entry", Group: "Finance"},
		{Key: "update_petty_cash", Label: "Update Petty Cash", Group: "Finance"},
		{Key: "delete_petty_cash", Label: "Delete Petty Cash", Group: "Finance"},
		{Key: "view_expense_categories", Label: "View Expense Categories", Group: "Finance"},
		{Key: "manage_expense_categories", Label: "Manage Expense Categories", Group: "Finance"},
		{Key: "view_bank_accounts", Label: "View Bank Accounts", Group: "Finance"},
		{Key: "manage_bank_accounts", Label: "Manage Bank Accounts", Group: "Finance"},
		{Key: "view_supplier_invoices", Label: "View Supplier Invoices", Group: "Finance"},
		{Key: "create_supplier_invoices", Label: "Create Supplier Invoices", Group: "Finance"},
		{Key: "update_supplier_invoices", Label: "Update Supplier Invoices", Group: "Finance"},
		{Key: "view_promotions", Label: "View Promotions", Group: "Campaign"},
		{Key: "create_promotions", Label: "Create Promotions", Group: "Campaign"},
		{Key: "update_promotions", Label: "Update Promotions", Group: "Campaign"},
		{Key: "delete_promotions", Label: "Delete Promotions", Group: "Campaign"},
		{Key: "view_coupons", Label: "View Coupons", Group: "Campaign"},
		{Key: "create_coupons", Label: "Create Coupons", Group: "Campaign"},
		{Key: "update_coupons", Label: "Update Coupons", Group: "Campaign"},
		{Key: "delete_coupons", Label: "Delete Coupons", Group: "Campaign"},
		{Key: "view_combos", Label: "View Combos", Group: "Campaign"},
		{Key: "create_combos", Label: "Create Combos", Group: "Campaign"},
		{Key: "update_combos", Label: "Update Combos", Group: "Campaign"},
		{Key: "delete_combos", Label: "Delete Combos", Group: "Campaign"},
		{Key: "view_website", Label: "View Website Manager", Group: "Website"},
		{Key: "update_website", Label: "Update Website Content", Group: "Website"},
		{Key: "view_reports", Label: "View Reports", Group: "Reports"},
		{Key: "export_reports", Label: "Export Reports", Group: "Reports"},
		{Key: "view_settings", Label: "View Settings", Group: "Settings"},
		{Key: "update_settings", Label: "Update ERP Settings", Group: "Settings"},
		{Key: "view_shipping", Label: "View Shipping Rates", Group: "Settings"},
		{Key: "update_shipping", Label: "Update Shipping Rates", Group: "Settings"},
		{Key: "view_payment_methods", Label: "View Payment Methods", Group: "Settings"},
		{Key: "manage_payment_methods", Label: "Manage Payment Methods", Group: "Settings"},
		{Key: "view_tax_settings", Label: "View Tax Settings", Group: "Settings"},
		{Key: "update_tax_settings", Label: "Update Tax Settings", Group: "Settings"},
		{Key: "access_pos", Label: "Access POS System", Group: "POS"},
		{Key: "create_pos_orders", Label: "Create POS Orders", Group: "POS"},
		{Key: "view_pos_orders", Label: "View POS Orders", Group: "POS"},
		{Key: "manage_pos_cart", Label: "Manage POS Cart", Group: "POS"},
		{Key: "view_pos_inventory", Label: "View POS Inventory", Group: "POS"},
		{Key: "process_pos_exchange", Label: "Process Item Exchanges", Group: "POS"},
		{Key: "view_pos_exchanges", Label: "View Exchange History", Group: "POS"},
		{Key: "change_pos_location", Label: "Change POS Location", Group: "POS"},
		{Key: "create_pos_pretty_cash", Label: "Create POS Petty Cash Entry", Group: "POS"},
		{Key: "view_pos_pretty_cash", Label: "View POS Petty Cash History", Group: "POS"},
		{Key: "update_pos_pretty_cash", Label: "Update POS Petty Cash", Group: "POS"},
		{Key: "delete_pos_pretty_cash", Label: "Delete POS Petty Cash", Group: "POS"},
		{Key: "view_communications", Label: "View Communication Logs", Group: "Communications"},
		{Key: "send_custom_notifications", Label: "Send Custom Notifications", Group: "Communications"},
	}
}
