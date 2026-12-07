package domain

// StorefrontMedia represents dynamic visual slots on the storefront (`storefront_media` table).
type StorefrontMedia struct {
	ID                string `json:"id"`
	Slot              string `json:"slot"` // hero_slide | category_card | editorial_feature | banner
	Eyebrow           string `json:"eyebrow"`
	Title             string `json:"title"`
	Subtitle          string `json:"subtitle"`
	CTALabel          string `json:"ctaLabel"`
	CTAHref           string `json:"ctaHref"`
	SecondaryCTALabel string `json:"secondaryCtaLabel"`
	SecondaryCTAHref  string `json:"secondaryCtaHref"`
	ImageURL          string `json:"imageUrl"`
	AltText           string `json:"altText"`
	FileName          string `json:"fileName"`
	SortOrder         int    `json:"order"`
	IsActive          bool   `json:"isActive"`
	CreatedAt         string `json:"createdAt"`
	UpdatedAt         string `json:"updatedAt"`
}

// NavigationConfig defines header, footer, and social links (`app_settings` ref=`site_navigation`).
type NavigationConfig struct {
	MainNav     []map[string]any `json:"mainNav"`
	FooterNav   []map[string]any `json:"footerNav"`
	SocialLinks []map[string]any `json:"socialLinks,omitempty"`
}

// TaxSettings holds ERP/Checkout tax rules (`app_settings` ref=`tax`).
type TaxSettings struct {
	ID                    string  `json:"id,omitempty"`
	TaxEnabled            bool    `json:"taxEnabled"`
	TaxName               string  `json:"taxName"`
	TaxRate               float64 `json:"taxRate"`
	TaxIncludedInPrice    bool    `json:"taxIncludedInPrice"`
	ApplyToShipping       bool    `json:"applyToShipping"`
	TaxRegistrationNumber string  `json:"taxRegistrationNumber,omitempty"`
	BusinessName          string  `json:"businessName,omitempty"`
	MinimumOrderForTax    float64 `json:"minimumOrderForTax,omitempty"`
	UpdatedAt             string  `json:"updatedAt,omitempty"`
}

// ShippingRule defines weight-tier delivery charges (`shipping_rules` table).
type ShippingRule struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	MinWeight     float64  `json:"minWeight"`
	MaxWeight     float64  `json:"maxWeight"`
	Rate          float64  `json:"rate"`
	IsActive      bool     `json:"isActive"`
	IsIncremental bool     `json:"isIncremental"`
	BaseWeight    *float64 `json:"baseWeight,omitempty"`
	PerKgRate     *float64 `json:"perKgRate,omitempty"`
	CreatedAt     string   `json:"createdAt"`
	UpdatedAt     string   `json:"updatedAt"`
}

// OTPRecord represents an OTP verification entry (`otp_verifications` table).
type OTPRecord struct {
	ID         uint64
	Ref        string
	Phone      string
	Email      string
	OTPHash    string
	Purpose    string
	Attempts   int
	Verified   bool
	VerifiedAt *string
	Consumed   bool
	CreatedAt  string
	ExpiresAt  string
	CreatedTS  int64
	ExpiresTS  int64
}
