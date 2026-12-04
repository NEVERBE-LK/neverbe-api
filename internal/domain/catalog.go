package domain

// Brand represents a product brand (`brands` table).
type Brand struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	LogoURL     string `json:"logoUrl,omitempty"`
	Status      bool   `json:"status"`
	IsDeleted   bool   `json:"isDeleted"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

// BrandDropdownOption matches ERP & Web brand dropdown item payloads.
type BrandDropdownOption struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Name    string `json:"name"`
	LogoURL string `json:"logoUrl"`
}

// Category represents a product category (`categories` table).
type Category struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	ImageURL    string `json:"imageUrl,omitempty"`
	IsFeatured  bool   `json:"isFeatured"`
	Status      bool   `json:"status"`
	Active      bool   `json:"active"`
	IsDeleted   bool   `json:"isDeleted"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

// Size represents a clothing/shoe size (`sizes` table).
type Size struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	NameLower string `json:"nameLower,omitempty"`
	Status    bool   `json:"status"`
	IsDeleted bool   `json:"isDeleted"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// Stock represents a physical warehouse or store location (`stocks` table).
type Stock struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Address   string   `json:"address,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	Status    bool     `json:"status"`
	IsDeleted bool     `json:"isDeleted"`
	CreatedAt string   `json:"createdAt"`
	UpdatedAt string   `json:"updatedAt"`
}

// ImageInfo describes a stored product thumbnail or variant image.
type ImageInfo struct {
	ID    string `json:"id,omitempty"`
	Order int    `json:"order"`
	URL   string `json:"url"`
	File  string `json:"file"`
}

// ProductVariant represents a colorway/style variant of a product.
type ProductVariant struct {
	ID          string      `json:"id,omitempty"`
	VariantID   string      `json:"variantId"`
	VariantName string      `json:"variantName"`
	Images      []ImageInfo `json:"images"`
	Sizes       []string    `json:"sizes"`
	Status      bool        `json:"status"`
	IsDeleted   bool        `json:"isDeleted"`
}

// VariantDropdownOption matches ERP variant dropdown payloads.
type VariantDropdownOption struct {
	ID     string      `json:"id"`
	Label  string      `json:"label"`
	Sizes  []string    `json:"sizes"`
	Images []ImageInfo `json:"images"`
}

// Product represents an inventory catalog product with variants and normalized metadata.
type Product struct {
	InternalID       uint64           `json:"-"`
	ID               string           `json:"id"`
	ProductID        string           `json:"productId"`
	Name             string           `json:"name"`
	NameLower        string           `json:"nameLower,omitempty"`
	Category         string           `json:"category"`
	Brand            string           `json:"brand"`
	Description      string           `json:"description"`
	Thumbnail        ImageInfo        `json:"thumbnail"`
	Variants         []ProductVariant `json:"variants"`
	Weight           float64          `json:"weight"`
	BuyingPrice      *float64         `json:"buyingPrice,omitempty"`
	SellingPrice     float64          `json:"sellingPrice"`
	MarketPrice      float64          `json:"marketPrice"`
	Discount         float64          `json:"discount"`
	Listing          bool             `json:"listing"`
	Status           bool             `json:"status"`
	IsDeleted        bool             `json:"isDeleted"`
	Tags             []string         `json:"tags"`
	Gender           []string         `json:"gender,omitempty"`
	Occasion         []string         `json:"occasion,omitempty"`
	Style            []string         `json:"style,omitempty"`
	Season           []string         `json:"season,omitempty"`
	Fit              string           `json:"fit,omitempty"`
	Material         string           `json:"material,omitempty"`
	AvailableSizes   []string         `json:"availableSizes"`
	TotalStock       int              `json:"totalStock"`
	InStock          bool             `json:"inStock"`
	IsNewArrival     bool             `json:"isNewArrival,omitempty"`
	IsRestockingSoon bool             `json:"isRestockingSoon,omitempty"`
	CreatedAt        string           `json:"createdAt"`
	UpdatedAt        string           `json:"updatedAt"`
}

// ProductStats returns catalog KPI summary metrics for the ERP products table.
type ProductStats struct {
	TotalProducts  int `json:"totalProducts"`
	ActiveProducts int `json:"activeProducts"`
	TotalStock     int `json:"totalStock"`
	AvgMargin      int `json:"avgMargin"`
}

// ProductListResult matches ERP & Web product list responses.
type ProductListResult struct {
	DataList []Product     `json:"dataList"`
	Total    int           `json:"total"`
	RowCount int           `json:"rowCount"`
	Stats    *ProductStats `json:"stats,omitempty"`
}

// ProductDropdownOption matches ERP product selector payloads.
type ProductDropdownOption struct {
	ID             string           `json:"id"`
	Label          string           `json:"label"`
	BuyingPrice    float64          `json:"buyingPrice"`
	SellingPrice   float64          `json:"sellingPrice"`
	Variants       []ProductVariant `json:"variants"`
	AvailableSizes []string         `json:"availableSizes"`
	Thumbnail      ImageInfo        `json:"thumbnail"`
	Brand          string           `json:"brand"`
	Category       string           `json:"category"`
}

// PopularItem matches ERP popular product entries.
type PopularItem struct {
	Item      Product `json:"item"`
	SoldCount int     `json:"soldCount"`
}

// ProductFilter holds query filters for ERP and Web product listings.
type ProductFilter struct {
	Page         int
	Size         int
	Search       string
	Brand        string
	Category     string
	Status       *bool
	Listing      *bool
	InStock      *bool
	Tags         []string
	Sizes        []string
	Gender       string
	OnlyDeals    bool
	OnlyNew      bool
	IncludeBuy   bool
	ActiveVarSec bool
}
