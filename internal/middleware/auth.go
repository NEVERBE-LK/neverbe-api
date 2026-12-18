package middleware

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"server/internal/auth"
	"server/internal/response"
)

const (
	claimsContextKey       = "authClaims"
	authVerifiedContextKey = "authVerifiedFromDB"
	sessionTouchInterval   = 60 * time.Second
)

// RequireAuth validates the Bearer JWT signature and checks stateful session validity in MySQL.
func RequireAuth(jwtSecret string, db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := strings.TrimSpace(c.GetHeader("Authorization"))
		if !strings.HasPrefix(header, "Bearer ") {
			response.Error(c, http.StatusUnauthorized, "Unauthorized: Missing or invalid token", nil)
			c.Abort()
			return
		}
		token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
		claims, err := auth.ParseToken(token, jwtSecret, time.Now())
		if err != nil {
			response.Error(c, http.StatusUnauthorized, "Unauthorized: Invalid or expired session", nil)
			c.Abort()
			return
		}

		if db != nil {
			var dbUserRef, dbRole string
			var permsRaw []byte
			var lastUsedAt sql.NullTime
			err := db.QueryRowContext(
				c.Request.Context(),
				`SELECT u.ref, LOWER(u.role_ref), COALESCE(r.permissions, '[]'), s.last_used_at
				 FROM user_sessions s
				 INNER JOIN users u ON u.id = s.user_id
				 LEFT JOIN roles r ON r.id = u.role_id
				 WHERE s.jti = ? AND s.user_id = ? AND s.revoked_at IS NULL AND s.expires_at > UTC_TIMESTAMP(3)
				   AND u.status = 1 AND u.is_deleted = 0
				 LIMIT 1`,
				claims.SessionID, claims.UserID,
			).Scan(&dbUserRef, &dbRole, &permsRaw, &lastUsedAt)
			if err == sql.ErrNoRows {
				response.Error(c, http.StatusUnauthorized, "Unauthorized: Session revoked or expired", nil)
				c.Abort()
				return
			}
			if err != nil {
				response.Error(c, http.StatusInternalServerError, "Failed to verify session", nil)
				c.Abort()
				return
			}
			claims.UserRef = dbUserRef
			claims.Role = dbRole
			var decoded []string
			if json.Unmarshal(permsRaw, &decoded) == nil {
				claims.Permissions = decoded
			}
			c.Set(authVerifiedContextKey, true)

			// Throttle last_used_at writes to avoid InnoDB row-lock contention during concurrent bursts.
			if !lastUsedAt.Valid || time.Since(lastUsedAt.Time) >= sessionTouchInterval {
				_, _ = db.ExecContext(
					c.Request.Context(),
					`UPDATE user_sessions SET last_used_at = UTC_TIMESTAMP(3) WHERE jti = ?`,
					claims.SessionID,
				)
			}
		}

		c.Set(claimsContextKey, claims)
		c.Next()
	}
}

// RequirePermission ensures the authenticated user holds the required permission (or is admin).
func RequirePermission(db *sql.DB, permission string) gin.HandlerFunc {
	return RequireAnyPermission(db, permission)
}

// RequireAnyPermission ensures the authenticated user holds at least one of the accepted permissions (or is admin).
func RequireAnyPermission(db *sql.DB, accepted ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims := GetClaims(c)
		if claims == nil {
			response.Error(c, http.StatusUnauthorized, "Unauthorized", nil)
			c.Abort()
			return
		}

		role := strings.ToLower(claims.Role)
		perms := claims.Permissions

		if db != nil && !c.GetBool(authVerifiedContextKey) {
			var dbRole string
			var status bool
			var permsRaw []byte
			err := db.QueryRowContext(
				c.Request.Context(),
				`SELECT LOWER(u.role_ref), u.status, COALESCE(r.permissions, '[]')
				 FROM users u
				 LEFT JOIN roles r ON r.id = u.role_id
				 WHERE u.id = ? AND u.is_deleted = 0
				 LIMIT 1`,
				claims.UserID,
			).Scan(&dbRole, &status, &permsRaw)
			if err != nil || !status {
				response.Error(c, http.StatusUnauthorized, "Unauthorized: Account is inactive or missing", nil)
				c.Abort()
				return
			}
			role = dbRole
			var decoded []string
			if json.Unmarshal(permsRaw, &decoded) == nil {
				perms = decoded
			}
		}

		if role == "admin" || role == "superadmin" {
			c.Next()
			return
		}
		if len(accepted) == 0 || (len(accepted) == 1 && accepted[0] == "") {
			c.Next()
			return
		}
		for _, want := range accepted {
			for _, p := range perms {
				if p == want {
					c.Next()
					return
				}
			}
		}

		response.Error(c, http.StatusForbidden, "Forbidden: Missing required permission", nil)
		c.Abort()
	}
}

// GetClaims extracts authenticated claims stored by RequireAuth.
func GetClaims(c *gin.Context) *auth.Claims {
	val, ok := c.Get(claimsContextKey)
	if !ok {
		return nil
	}
	claims, _ := val.(*auth.Claims)
	return claims
}
