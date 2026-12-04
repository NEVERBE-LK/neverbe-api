package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"server/internal/apperror"
	"server/internal/auth"
	"server/internal/domain"
	"server/internal/repository"
)

// AuthService implements stateful authentication, session revocation, and credential verification.
type AuthService struct {
	repo      *repository.AuthRepository
	jwtSecret string
	jwtTTL    time.Duration
}

// NewAuthService creates an AuthService.
func NewAuthService(repo *repository.AuthRepository, jwtSecret string, jwtTTL time.Duration) *AuthService {
	if jwtTTL <= 0 {
		jwtTTL = 24 * time.Hour
	}
	return &AuthService{
		repo:      repo,
		jwtSecret: jwtSecret,
		jwtTTL:    jwtTTL,
	}
}

func (s *AuthService) Login(ctx context.Context, identifier, password, userAgent, clientIP string) (string, *domain.User, error) {
	if s.repo == nil {
		return "", nil, apperror.ServiceUnavailable("Database not configured")
	}

	id := strings.TrimSpace(identifier)
	if id == "" || password == "" {
		return "", nil, apperror.BadRequest("Email and password are required")
	}

	user, storedHash, err := s.repo.FindUserByIdentifier(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, apperror.Unauthorized("Invalid email or password")
	}
	if err != nil {
		return "", nil, apperror.Internal("Failed to authenticate user", err)
	}
	if !user.Status {
		return "", nil, apperror.Forbidden("User account is disabled")
	}

	ok, needsUpgrade := auth.VerifyPassword(storedHash, password)
	if !ok {
		return "", nil, apperror.Unauthorized("Invalid email or password")
	}
	if needsUpgrade {
		if newHash, hashErr := auth.HashPassword(password); hashErr == nil {
			_ = s.repo.UpdatePasswordHash(ctx, user.ID, newHash)
		}
	}

	jti, err := auth.NewSessionID()
	if err != nil {
		return "", nil, apperror.Internal("Failed to create session identifier", err)
	}

	now := time.Now().UTC()
	expiresAt := now.Add(s.jwtTTL)

	token, err := auth.SignToken(auth.Claims{
		SessionID:   jti,
		UserID:      user.ID,
		UserRef:     user.UserID,
		Email:       user.Email,
		Username:    user.Username,
		Role:        user.Role,
		Permissions: user.Permissions,
	}, s.jwtSecret, s.jwtTTL, now)
	if err != nil {
		return "", nil, apperror.Internal("Failed to issue session token", err)
	}

	if len(userAgent) > 255 {
		userAgent = userAgent[:255]
	}
	if len(clientIP) > 45 {
		clientIP = clientIP[:45]
	}

	if err := s.repo.CreateSession(ctx, domain.SessionRecord{
		JTI:       jti,
		UserID:    user.ID,
		UserAgent: userAgent,
		IPAddress: clientIP,
		ExpiresAt: expiresAt,
		Now:       now,
	}); err != nil {
		return "", nil, apperror.Internal("Failed to persist session", err)
	}

	return token, user, nil
}

func (s *AuthService) GetProfile(ctx context.Context, userID uint64) (*domain.User, error) {
	if s.repo == nil {
		return nil, apperror.ServiceUnavailable("Database not configured")
	}
	user, _, err := s.repo.FindUserByID(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !user.Status) {
		return nil, apperror.Unauthorized("Unauthorized: Account is inactive or missing")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load user session", err)
	}
	return user, nil
}

func (s *AuthService) Logout(ctx context.Context, bearerHeader string) {
	if s.repo == nil {
		return
	}
	header := strings.TrimSpace(bearerHeader)
	if !strings.HasPrefix(header, "Bearer ") {
		return
	}
	token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if claims, err := auth.ParseToken(token, s.jwtSecret, time.Now()); err == nil && claims != nil && claims.SessionID != "" {
		_ = s.repo.RevokeSession(ctx, claims.SessionID)
	}
}

func (s *AuthService) VerifyCredentials(ctx context.Context, identifier, password, requiredPerm string) (*domain.User, error) {
	if s.repo == nil {
		return nil, apperror.ServiceUnavailable("Database not configured")
	}
	id := strings.TrimSpace(identifier)
	if id == "" || password == "" {
		return nil, apperror.BadRequest("Username/email and password are required")
	}

	user, storedHash, err := s.repo.FindUserByIdentifier(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.Unauthorized("Invalid credentials")
	}
	if err != nil {
		return nil, apperror.Internal("Verification failed", err)
	}
	if !user.Status {
		return nil, apperror.Forbidden("User account is disabled")
	}

	ok, needsUpgrade := auth.VerifyPassword(storedHash, password)
	if !ok {
		return nil, apperror.Unauthorized("Invalid credentials")
	}
	if needsUpgrade {
		if newHash, hashErr := auth.HashPassword(password); hashErr == nil {
			_ = s.repo.UpdatePasswordHash(ctx, user.ID, newHash)
		}
	}

	roleLower := strings.ToLower(user.Role)
	authorized := roleLower == "admin" || roleLower == "superadmin" || requiredPerm == ""
	if !authorized {
		for _, p := range user.Permissions {
			if p == requiredPerm {
				authorized = true
				break
			}
		}
	}
	if !authorized {
		return nil, apperror.Forbidden("Forbidden: User lacks required permission")
	}
	return user, nil
}
