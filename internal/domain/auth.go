package domain

import "time"

// User represents a persisted user entity (ERP/POS staff + migrated customer accounts).
type User struct {
	ID          uint64   `json:"id"`
	UserID      string   `json:"userId"`
	Username    string   `json:"username"`
	Email       string   `json:"email"`
	PhoneNumber string   `json:"phoneNumber,omitempty"`
	PhotoURL    string   `json:"photoURL,omitempty"`
	RoleID      uint64   `json:"-"`
	Role        string   `json:"role"`
	Permissions []string `json:"permissions"`
	Password    string   `json:"-"`
	Status      bool     `json:"status"`
	CreatedAt   string   `json:"createdAt"`
	UpdatedAt   string   `json:"updatedAt"`
}

// Notification represents an item from erp_notifications.
type Notification struct {
	ID        string         `json:"id"`
	Type      string         `json:"type"`
	Title     string         `json:"title"`
	Message   string         `json:"message"`
	Metadata  map[string]any `json:"metadata,omitempty"`
	Read      bool           `json:"read"`
	CreatedAt string         `json:"createdAt"`
}

// SessionRecord stores stateful JWT session metadata for persistence in user_sessions.
type SessionRecord struct {
	JTI       string
	UserID    uint64
	UserAgent string
	IPAddress string
	ExpiresAt time.Time
	Now       time.Time
}
