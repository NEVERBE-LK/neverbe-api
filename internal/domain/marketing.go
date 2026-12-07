package domain

// ComboItem represents a bundled item inside `combo_items`.
type ComboItem struct {
	ProductID   string          `json:"productId"`
	VariantMode string          `json:"variantMode,omitempty"`
	VariantIDs  []string        `json:"variantIds,omitempty"`
	VariantID   string          `json:"variantId,omitempty"`
	Quantity    int             `json:"quantity"`
	Required    bool            `json:"required"`
	Product     *Product        `json:"product,omitempty"`
	Variant     *ProductVariant `json:"variant,omitempty"`
}

// ComboProduct represents a product bundle (`combo_products` table).
type ComboProduct struct {
	ID               string      `json:"id"`
	Name             string      `json:"name"`
	Description      string      `json:"description,omitempty"`
	Thumbnail        *ImageInfo  `json:"thumbnail,omitempty"`
	PreviewThumbnail string      `json:"previewThumbnail,omitempty"`
	Items            []ComboItem `json:"items"`
	OriginalPrice    float64     `json:"originalPrice"`
	ComboPrice       float64     `json:"comboPrice"`
	Savings          float64     `json:"savings"`
	Type             string      `json:"type"`
	BuyQuantity      *int        `json:"buyQuantity,omitempty"`
	GetQuantity      *int        `json:"getQuantity,omitempty"`
	GetDiscount      *float64    `json:"getDiscount,omitempty"`
	Status           string      `json:"status"`
	IsActive         bool        `json:"isActive"`
	StartDate        string      `json:"startDate,omitempty"`
	EndDate          string      `json:"endDate,omitempty"`
	IsDeleted        bool        `json:"isDeleted"`
	CreatedAt        string      `json:"createdAt"`
	UpdatedAt        string      `json:"updatedAt"`
}

// ProductVariantTarget matches applicable product+variant scope rules on coupons and promotions.
type ProductVariantTarget struct {
	ProductID   string   `json:"productId"`
	VariantMode string   `json:"variantMode"`
	VariantIDs  []string `json:"variantIds,omitempty"`
}

// Coupon represents a discount voucher code (`coupons` table).
type Coupon struct {
	ID                        string                 `json:"id"`
	Code                      string                 `json:"code"`
	Name                      string                 `json:"name"`
	Description               string                 `json:"description,omitempty"`
	DiscountType              string                 `json:"discountType"`
	DiscountValue             float64                `json:"discountValue"`
	MaxDiscount               *float64               `json:"maxDiscount,omitempty"`
	MinOrderAmount            *float64               `json:"minOrderAmount,omitempty"`
	MinQuantity               *int                   `json:"minQuantity,omitempty"`
	ApplicableProducts        []string               `json:"applicableProducts,omitempty"`
	ApplicableProductVariants []ProductVariantTarget `json:"applicableProductVariants,omitempty"`
	ApplicableCategories      []string               `json:"applicableCategories,omitempty"`
	ExcludedProducts          []string               `json:"excludedProducts,omitempty"`
	RestrictedToUsers         []string               `json:"restrictedToUsers,omitempty"`
	UsageLimit                *int                   `json:"usageLimit,omitempty"`
	UsageCount                int                    `json:"usageCount"`
	PerUserLimit              *int                   `json:"perUserLimit,omitempty"`
	FirstOrderOnly            bool                   `json:"firstOrderOnly"`
	StartDate                 string                 `json:"startDate,omitempty"`
	EndDate                   string                 `json:"endDate,omitempty"`
	Status                    string                 `json:"status"`
	IsActive                  bool                   `json:"isActive"`
	IsDeleted                 bool                   `json:"isDeleted"`
	CreatedAt                 string                 `json:"createdAt"`
	UpdatedAt                 string                 `json:"updatedAt"`
}

// Promotion represents a store/website promotional campaign (`promotions` table).
type Promotion struct {
	ID                        string                 `json:"id"`
	Name                      string                 `json:"name"`
	Description               string                 `json:"description,omitempty"`
	Type                      string                 `json:"type"`
	Status                    string                 `json:"status"`
	StartDate                 string                 `json:"startDate,omitempty"`
	EndDate                   string                 `json:"endDate,omitempty"`
	BannerURL                 string                 `json:"bannerUrl,omitempty"`
	BannerTitle               string                 `json:"bannerTitle,omitempty"`
	BannerDescription         string                 `json:"bannerDescription,omitempty"`
	Link                      string                 `json:"link,omitempty"`
	Conditions                []map[string]any       `json:"conditions"`
	Actions                   []map[string]any       `json:"actions"`
	UsageLimit                *int                   `json:"usageLimit,omitempty"`
	UsageCount                int                    `json:"usageCount"`
	PerUserLimit              *int                   `json:"perUserLimit,omitempty"`
	ApplicableProducts        []string               `json:"applicableProducts,omitempty"`
	ApplicableProductVariants []ProductVariantTarget `json:"applicableProductVariants,omitempty"`
	ApplicableCategories      []string               `json:"applicableCategories,omitempty"`
	ApplicableBrands          []string               `json:"applicableBrands,omitempty"`
	ExcludedProducts          []string               `json:"excludedProducts,omitempty"`
	Stackable                 bool                   `json:"stackable"`
	Priority                  int                    `json:"priority"`
	IsActive                  bool                   `json:"isActive"`
	IsDeleted                 bool                   `json:"isDeleted"`
	CreatedAt                 string                 `json:"createdAt"`
	UpdatedAt                 string                 `json:"updatedAt"`
}

// CartCheckItem represents a cart line passed into coupon validation or cart discount evaluation.
type CartCheckItem struct {
	ItemID      string  `json:"itemId"`
	ProductID   string  `json:"productId"`
	VariantID   string  `json:"variantId"`
	Quantity    int     `json:"quantity"`
	Price       float64 `json:"price"`
	Discount    float64 `json:"discount"`
	Category    string  `json:"category"`
	Brand       string  `json:"brand"`
	IsComboItem bool    `json:"isComboItem,omitempty"`
	ComboID     string  `json:"comboId,omitempty"`
}

// CouponConditionFeedback reports eligibility checklist items for a validated coupon.
type CouponConditionFeedback struct {
	Type     string   `json:"type"`
	Met      bool     `json:"met"`
	Current  *float64 `json:"current,omitempty"`
	Required *float64 `json:"required,omitempty"`
	Message  string   `json:"message"`
}

// CouponValidationResult is returned by POST /web/coupons/validate and /erp/master/coupons/validate.
type CouponValidationResult struct {
	Valid             bool                      `json:"valid"`
	Discount          float64                   `json:"discount"`
	Message           string                    `json:"message,omitempty"`
	Restricted        bool                      `json:"restricted,omitempty"`
	Coupon            *Coupon                   `json:"coupon,omitempty"`
	ConditionFeedback []CouponConditionFeedback `json:"conditionFeedback,omitempty"`
}
