package domain

// Customer holds billing and shipping customer details embedded inside Order.
type Customer struct {
	ID              string `json:"id,omitempty"`
	Name            string `json:"name,omitempty"`
	Email           string `json:"email,omitempty"`
	Phone           string `json:"phone,omitempty"`
	Address         string `json:"address,omitempty"`
	City            string `json:"city,omitempty"`
	Zip             string `json:"zip,omitempty"`
	ShippingName    string `json:"shippingName,omitempty"`
	ShippingPhone   string `json:"shippingPhone,omitempty"`
	ShippingAddress string `json:"shippingAddress,omitempty"`
	ShippingCity    string `json:"shippingCity,omitempty"`
	ShippingZip     string `json:"shippingZip,omitempty"`
}

// OrderItem matches `order_items` JSON payloads across ERP, POS, and Web.
type OrderItem struct {
	ItemID      string  `json:"itemId"`
	VariantID   string  `json:"variantId"`
	Name        string  `json:"name"`
	VariantName string  `json:"variantName"`
	Size        string  `json:"size"`
	Quantity    int     `json:"quantity"`
	Price       float64 `json:"price"`
	BuyingPrice float64 `json:"bPrice,omitempty"`
	Discount    float64 `json:"discount"`
	Thumbnail   string  `json:"thumbnail,omitempty"`
	ItemType    string  `json:"itemType,omitempty"`
	Brand       string  `json:"brand,omitempty"`
	Category    string  `json:"category,omitempty"`
	Weight      float64 `json:"weight,omitempty"`
	MaxQuantity int     `json:"maxQuantity,omitempty"`
	ComboID     string  `json:"comboId,omitempty"`
	ComboName   string  `json:"comboName,omitempty"`
	IsComboItem bool    `json:"isComboItem,omitempty"`
}

// OrderPayment matches `order_payments` entries on orders.
type OrderPayment struct {
	ID              string  `json:"id"`
	PaymentMethod   string  `json:"paymentMethod"`
	PaymentMethodID string  `json:"paymentMethodId,omitempty"`
	Amount          float64 `json:"amount"`
	CardNumber      string  `json:"cardNumber,omitempty"`
	ReferenceID     string  `json:"referenceId,omitempty"`
}

// OrderStatusHistoryItem represents an entry in `order_status_history`.
type OrderStatusHistoryItem struct {
	Status string `json:"status"`
	Date   string `json:"date"`
}

// Order represents a Store/POS or Website order across `orders` and child tables.
type Order struct {
	ID                   string                   `json:"id"`
	OrderID              string                   `json:"orderId"`
	UserID               *string                  `json:"userId"`
	PaymentID            string                   `json:"paymentId,omitempty"`
	PaymentStatus        string                   `json:"paymentStatus"`
	PaymentMethod        string                   `json:"paymentMethod"`
	PaymentMethodID      string                   `json:"paymentMethodId,omitempty"`
	Total                float64                  `json:"total"`
	Discount             float64                  `json:"discount"`
	ShippingFee          float64                  `json:"shippingFee"`
	TransactionFeeCharge float64                  `json:"transactionFeeCharge"`
	Fee                  float64                  `json:"fee"`
	Status               string                   `json:"status"`
	From                 string                   `json:"from"`
	SourceName           string                   `json:"sourceName,omitempty"`
	StoreName            string                   `json:"storeName,omitempty"`
	StockID              string                   `json:"stockId,omitempty"`
	Customer             *Customer                `json:"customer,omitempty"`
	Items                []OrderItem              `json:"items"`
	PaymentReceived      []OrderPayment           `json:"paymentReceived,omitempty"`
	StatusHistory        []OrderStatusHistoryItem `json:"statusHistory,omitempty"`
	CouponCode           string                   `json:"couponCode,omitempty"`
	AppliedCouponID      string                   `json:"appliedCouponId,omitempty"`
	AppliedPromotionID   string                   `json:"appliedPromotionId,omitempty"`
	AppliedPromotionIDs  []string                 `json:"appliedPromotionIds,omitempty"`
	CouponDiscount       float64                  `json:"couponDiscount,omitempty"`
	PromotionDiscount    float64                  `json:"promotionDiscount,omitempty"`
	ExchangeIDs          []string                 `json:"exchangeIds,omitempty"`
	TrackingNumber       string                   `json:"trackingNumber,omitempty"`
	Courier              string                   `json:"courier,omitempty"`
	EstimatedDelivery    string                   `json:"estimatedDelivery,omitempty"`
	Restocked            bool                     `json:"restocked,omitempty"`
	RestockedAt          string                   `json:"restockedAt,omitempty"`
	ReturnReason         string                   `json:"returnReason,omitempty"`
	ReturnNotes          string                   `json:"returnNotes,omitempty"`
	RiskStatus           string                   `json:"riskStatus,omitempty"`
	IPQSFraudScore       *float64                 `json:"ipqsFraudScore,omitempty"`
	IPQSRiskLevel        string                   `json:"ipqsRiskLevel,omitempty"`
	IPQSLineType         string                   `json:"ipqsLineType,omitempty"`
	IPQSReasons          []string                 `json:"ipqsReasons,omitempty"`
	DeliveryFeePrepaid   bool                     `json:"deliveryFeePrepaid,omitempty"`
	DeliveryFeeTxnID     string                   `json:"deliveryFeeTxnId,omitempty"`
	Expired              bool                     `json:"expired,omitempty"`
	CreatedAt            string                   `json:"createdAt"`
	UpdatedAt            string                   `json:"updatedAt"`
}

// POSCartItem represents a line item in `pos_cart`.
type POSCartItem struct {
	ID           string  `json:"id,omitempty"`
	ItemID       string  `json:"itemId"`
	VariantID    string  `json:"variantId"`
	Name         string  `json:"name"`
	VariantName  string  `json:"variantName"`
	Thumbnail    string  `json:"thumbnail"`
	Size         string  `json:"size"`
	Discount     float64 `json:"discount"`
	Type         string  `json:"type"`
	Quantity     int     `json:"quantity"`
	Price        float64 `json:"price"`
	BuyingPrice  float64 `json:"bPrice"`
	StockID      string  `json:"stockId"`
	IsMinusStock bool    `json:"isMinusStock,omitempty"`
	CreatedAt    string  `json:"createdAt,omitempty"`
}

// ExchangeItem matches returned and replacement items on exchanges.
type ExchangeItem struct {
	ItemID      string  `json:"itemId"`
	VariantID   string  `json:"variantId"`
	Name        string  `json:"name"`
	VariantName string  `json:"variantName"`
	Size        string  `json:"size"`
	Quantity    int     `json:"quantity"`
	Price       float64 `json:"price"`
	Discount    float64 `json:"discount"`
	BuyingPrice float64 `json:"bPrice,omitempty"`
	StockID     string  `json:"stockId,omitempty"`
	Thumbnail   string  `json:"thumbnail,omitempty"`
	ItemType    string  `json:"itemType,omitempty"`
	MaxQuantity int     `json:"maxQuantity,omitempty"`
}

// ExchangeRecord represents a POS exchange transaction (`exchanges` + `exchange_items`).
type ExchangeRecord struct {
	ID                 string         `json:"id"`
	OriginalOrderID    string         `json:"originalOrderId"`
	OriginalOrderDocID string         `json:"originalOrderDocId,omitempty"`
	StockID            string         `json:"stockId"`
	ReturnedItems      []ExchangeItem `json:"returnedItems"`
	ReplacementItems   []ExchangeItem `json:"replacementItems"`
	ReturnTotal        float64        `json:"returnTotal"`
	ReplacementTotal   float64        `json:"replacementTotal"`
	PriceDifference    float64        `json:"priceDifference"`
	CreditIssued       float64        `json:"creditIssued,omitempty"`
	PaymentMethod      string         `json:"paymentMethod,omitempty"`
	PaymentReceived    float64        `json:"paymentReceived,omitempty"`
	RefundGiven        float64        `json:"refundGiven,omitempty"`
	Status             string         `json:"status"`
	ProcessedBy        string         `json:"processedBy,omitempty"`
	ProcessedByName    string         `json:"processedByName,omitempty"`
	Notes              string         `json:"notes,omitempty"`
	CreatedAt          string         `json:"createdAt"`
	UpdatedAt          string         `json:"updatedAt"`
}
