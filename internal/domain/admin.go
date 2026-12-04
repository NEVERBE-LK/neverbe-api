package domain

// Role represents a staff/customer RBAC role (`roles` table).
type Role struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Permissions []string `json:"permissions"`
	IsSystem    bool     `json:"isSystem"`
	CreatedAt   string   `json:"createdAt"`
	UpdatedAt   string   `json:"updatedAt"`
}

// PermissionDefinition describes a single assignable RBAC permission key for ERP UI.
type PermissionDefinition struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Group string `json:"group"`
}

// SpammerRecord represents a blacklisted phone/email/customer entry (`spammers` table).
type SpammerRecord struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Phone     string `json:"phone,omitempty"`
	Email     string `json:"email,omitempty"`
	Address   string `json:"address,omitempty"`
	City      string `json:"city,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Severity  string `json:"severity"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// SpammerCheckResult reports blacklist lookup status for an order/customer.
type SpammerCheckResult struct {
	IsBlacklisted bool           `json:"isBlacklisted"`
	Reason        string         `json:"reason,omitempty"`
	MatchField    string         `json:"matchField,omitempty"`
	Record        *SpammerRecord `json:"record,omitempty"`
}
