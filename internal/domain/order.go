package domain

// Canonical Order fulfillment statuses.
const (
	OrderStatusPending    = "Pending"
	OrderStatusProcessing = "Processing"
	OrderStatusShipped    = "Shipped"
	OrderStatusDelivered  = "Delivered"
	OrderStatusCompleted  = "Completed"
	OrderStatusCancelled  = "Cancelled"
	OrderStatusReturned   = "Returned"
	OrderStatusRefusedRTO = "Refused (RTO)"
)

// Canonical Order payment statuses.
const (
	PaymentStatusPending           = "Pending"
	PaymentStatusPartiallyPaid     = "Partially Paid"
	PaymentStatusPaid              = "Paid"
	PaymentStatusPartiallyRefunded = "Partially Refunded"
	PaymentStatusRefunded          = "Refunded"
	PaymentStatusFailed            = "Failed"
	PaymentStatusVoided            = "Voided"
	PaymentStatusCancelled         = "Cancelled"
)

// Item inspection conditions for returns, RTOs, and exchanges.
const (
	ReturnConditionRestockable = "RESTOCKABLE"
	ReturnConditionDamaged     = "DAMAGED"
)

// Canonical refund & credit settlement methods.
const (
	RefundMethodCash         = "CASH"
	RefundMethodBankTransfer = "BANK_TRANSFER"
	RefundMethodCardIPG      = "CARD_IPG"
	RefundMethodStoreCredit  = "STORE_CREDIT"
)

// OrderActor identifies the authenticated staff member or system actor performing a lifecycle action.
type OrderActor struct {
	UserID uint64
	Ref    string
	Name   string
	Role   string
}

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

// OrderPayment matches immutable `order_payments` ledger entries on orders.
type OrderPayment struct {
	ID              string  `json:"id"`
	PaymentType     string  `json:"paymentType,omitempty"`
	PaymentMethod   string  `json:"paymentMethod"`
	PaymentMethodID string  `json:"paymentMethodId,omitempty"`
	Amount          float64 `json:"amount"`
	CardNumber      string  `json:"cardNumber,omitempty"`
	ReferenceID     string  `json:"referenceId,omitempty"`
	BankAccountID   string  `json:"bankAccountId,omitempty"`
	Notes           string  `json:"notes,omitempty"`
	RecordedBy      string  `json:"recordedBy,omitempty"`
	RecordedByName  string  `json:"recordedByName,omitempty"`
	CreatedAt       string  `json:"createdAt,omitempty"`
}

// OrderStatusHistoryItem represents an immutable audit log entry in `order_status_history`.
type OrderStatusHistoryItem struct {
	FromStatus    string         `json:"fromStatus,omitempty"`
	Status        string         `json:"status"`
	PaymentStatus string         `json:"paymentStatus,omitempty"`
	ActionType    string         `json:"actionType,omitempty"`
	ActorRef      string         `json:"actorRef,omitempty"`
	ActorName     string         `json:"actorName,omitempty"`
	ActorRole     string         `json:"actorRole,omitempty"`
	Reason        string         `json:"reason,omitempty"`
	Notes         string         `json:"notes,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
	Date          string         `json:"date"`
}

// OrderReturnItem represents a line item inspected and returned/RTO'd.
type OrderReturnItem struct {
	ItemID      string  `json:"itemId"`
	VariantID   string  `json:"variantId,omitempty"`
	Name        string  `json:"name,omitempty"`
	VariantName string  `json:"variantName,omitempty"`
	Size        string  `json:"size,omitempty"`
	Quantity    int     `json:"quantity"`
	UnitPrice   float64 `json:"unitPrice"`
	BuyingPrice float64 `json:"bPrice,omitempty"`
	Discount    float64 `json:"discount,omitempty"`
	LineTotal   float64 `json:"lineTotal"`
	Condition   string  `json:"condition"`
	Restocked   bool    `json:"restocked"`
	StockID     string  `json:"stockId,omitempty"`
}

// OrderReturn represents an immutable return or RTO document (`RET00001`).
type OrderReturn struct {
	ID              string            `json:"id"`
	OrderID         string            `json:"orderId"`
	ReturnType      string            `json:"returnType"`
	Status          string            `json:"status"`
	Reason          string            `json:"reason,omitempty"`
	Notes           string            `json:"notes,omitempty"`
	ReturnTotal     float64           `json:"returnTotal"`
	RefundAmount    float64           `json:"refundAmount"`
	RestockedQty    int               `json:"restockedQty"`
	DamagedQty      int               `json:"damagedQty"`
	StockID         string            `json:"stockId,omitempty"`
	ProcessedBy     string            `json:"processedBy,omitempty"`
	ProcessedByName string            `json:"processedByName,omitempty"`
	CreditNoteID    string            `json:"creditNoteId,omitempty"`
	Items           []OrderReturnItem `json:"items"`
	CreatedAt       string            `json:"createdAt"`
	UpdatedAt       string            `json:"updatedAt,omitempty"`
}

// CreditNote represents a sequential legal credit note / refund voucher (`CRN00001`).
type CreditNote struct {
	ID              string  `json:"id"`
	OrderID         string  `json:"orderId"`
	ReturnID        string  `json:"returnId,omitempty"`
	ExchangeID      string  `json:"exchangeId,omitempty"`
	Type            string  `json:"type"`
	Amount          float64 `json:"amount"`
	RefundMethod    string  `json:"refundMethod"`
	BankAccountID   string  `json:"bankAccountId,omitempty"`
	BankAccountName string  `json:"bankAccountName,omitempty"`
	ReferenceNo     string  `json:"referenceNo,omitempty"`
	Reason          string  `json:"reason,omitempty"`
	Notes           string  `json:"notes,omitempty"`
	Status          string  `json:"status"`
	IssuedBy        string  `json:"issuedBy,omitempty"`
	IssuedByName    string  `json:"issuedByName,omitempty"`
	CreatedAt       string  `json:"createdAt"`
	UpdatedAt       string  `json:"updatedAt,omitempty"`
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
	PaidAmount           float64                  `json:"paidAmount"`
	RefundedAmount       float64                  `json:"refundedAmount"`
	NetTotal             float64                  `json:"netTotal"`
	BalanceDue           float64                  `json:"balanceDue"`
	InvoiceLocked        bool                     `json:"invoiceLocked"`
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
	DeliveryInstructions string                   `json:"deliveryInstructions,omitempty"`
	Items                []OrderItem              `json:"items"`
	PaymentReceived      []OrderPayment           `json:"paymentReceived,omitempty"`
	StatusHistory        []OrderStatusHistoryItem `json:"statusHistory,omitempty"`
	Returns              []OrderReturn            `json:"returns,omitempty"`
	CreditNotes          []CreditNote             `json:"creditNotes,omitempty"`
	Exchanges            []ExchangeRecord         `json:"exchanges,omitempty"`
	AllowedActions       []string                 `json:"allowedActions,omitempty"`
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
	ShippedAt            string                   `json:"shippedAt,omitempty"`
	DeliveredAt          string                   `json:"deliveredAt,omitempty"`
	CompletedAt          string                   `json:"completedAt,omitempty"`
	CancelledAt          string                   `json:"cancelledAt,omitempty"`
	CancelReason         string                   `json:"cancelReason,omitempty"`
	CancellationNotes    string                   `json:"cancellationNotes,omitempty"`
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
	Condition   string  `json:"condition,omitempty"`
	Restocked   bool    `json:"restocked,omitempty"`
}

// ExchangeRecord represents an immutable exchange document (`exchanges` + `exchange_items`).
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
	CreditNoteID       string         `json:"creditNoteId,omitempty"`
	PaymentMethod      string         `json:"paymentMethod,omitempty"`
	PaymentReceived    float64        `json:"paymentReceived,omitempty"`
	RefundGiven        float64        `json:"refundGiven,omitempty"`
	RefundMethod       string         `json:"refundMethod,omitempty"`
	BankAccountID      string         `json:"bankAccountId,omitempty"`
	ReferenceNo        string         `json:"referenceNo,omitempty"`
	Status             string         `json:"status"`
	ProcessedBy        string         `json:"processedBy,omitempty"`
	ProcessedByName    string         `json:"processedByName,omitempty"`
	Notes              string         `json:"notes,omitempty"`
	CreatedAt          string         `json:"createdAt"`
	UpdatedAt          string         `json:"updatedAt"`
}
