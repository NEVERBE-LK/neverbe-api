package domain

// Slider represents a storefront hero/banner image (`sliders` table).
type Slider struct {
	ID        string `json:"id"`
	FileName  string `json:"fileName"`
	URL       string `json:"url"`
	SortOrder int    `json:"order"`
	CreatedAt string `json:"createdAt"`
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

// EmailTemplate defines HTML email templates (`mail_templates` table).
type EmailTemplate struct {
	ID        string `json:"id"`
	Subject   string `json:"subject"`
	HTML      string `json:"html"`
	UpdatedAt string `json:"updatedAt"`
}

// SMSTemplate defines multilingual SMS templates (`sms_templates` table).
type SMSTemplate struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	EN        string   `json:"en"`
	SI        string   `json:"si"`
	TA        string   `json:"ta"`
	Variables []string `json:"variables"`
	UpdatedAt string   `json:"updatedAt"`
}

// Review represents a product or store customer review (`reviews` table).
type Review struct {
	ID         string      `json:"id"`
	ReviewID   string      `json:"reviewId"`
	ItemID     string      `json:"itemId,omitempty"`
	UserID     string      `json:"userId,omitempty"`
	UserName   string      `json:"userName"`
	Rating     int         `json:"rating"`
	Review     string      `json:"review,omitempty"`
	Images     []ImageInfo `json:"images,omitempty"`
	Source     string      `json:"source"`
	ExternalID string      `json:"externalId,omitempty"`
	Status     string      `json:"status"`
	IsDeleted  bool        `json:"isDeleted"`
	CreatedAt  string      `json:"createdAt"`
	UpdatedAt  string      `json:"updatedAt"`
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
