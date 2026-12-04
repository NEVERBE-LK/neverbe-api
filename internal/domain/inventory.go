package domain

// InventoryItem represents a stock quantity record in stock_inventory enriched for ERP/POS UI.
type InventoryItem struct {
	ID          string `json:"id"`
	ProductID   string `json:"productId"`
	ProductName string `json:"productName,omitempty"`
	VariantID   string `json:"variantId"`
	VariantName string `json:"variantName,omitempty"`
	Size        string `json:"size"`
	StockID     string `json:"stockId"`
	StockName   string `json:"stockName,omitempty"`
	Quantity    int    `json:"quantity"`
	Thumbnail   string `json:"thumbnail,omitempty"`
	CreatedAt   string `json:"createdAt,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
}

// Supplier represents a vendor in `suppliers`.
type Supplier struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ContactPerson string `json:"contactPerson,omitempty"`
	Email         string `json:"email,omitempty"`
	Phone         string `json:"phone,omitempty"`
	Address       string `json:"address,omitempty"`
	City          string `json:"city,omitempty"`
	PaymentTerms  string `json:"paymentTerms,omitempty"`
	Notes         string `json:"notes,omitempty"`
	Status        bool   `json:"status"`
	IsDeleted     bool   `json:"isDeleted"`
	CreatedAt     string `json:"createdAt"`
	UpdatedAt     string `json:"updatedAt"`
}

// PurchaseOrderItem represents a line item in `purchase_order_items`.
type PurchaseOrderItem struct {
	ProductID        string  `json:"productId"`
	ProductName      string  `json:"productName"`
	VariantID        string  `json:"variantId,omitempty"`
	VariantName      string  `json:"variantName,omitempty"`
	Size             string  `json:"size"`
	Quantity         int     `json:"quantity"`
	ReceivedQuantity int     `json:"receivedQuantity"`
	UnitCost         float64 `json:"unitCost"`
	TotalCost        float64 `json:"totalCost"`
}

// PurchaseOrder represents a PO in `purchase_orders`.
type PurchaseOrder struct {
	ID             string              `json:"id"`
	PONumber       string              `json:"poNumber"`
	SupplierID     string              `json:"supplierId"`
	SupplierName   string              `json:"supplierName"`
	StockID        string              `json:"stockId,omitempty"`
	StockName      string              `json:"stockName,omitempty"`
	Status         string              `json:"status"`
	TotalAmount    float64             `json:"totalAmount"`
	Notes          string              `json:"notes,omitempty"`
	ExpectedDate   string              `json:"expectedDate,omitempty"`
	Items          []PurchaseOrderItem `json:"items"`
	CreatedBy      string              `json:"createdBy,omitempty"`
	CreatedByName  string              `json:"createdByName,omitempty"`
	ApprovedBy     string              `json:"approvedBy,omitempty"`
	ApprovedByName string              `json:"approvedByName,omitempty"`
	ApprovedAt     string              `json:"approvedAt,omitempty"`
	RejectedBy     string              `json:"rejectedBy,omitempty"`
	RejectedByName string              `json:"rejectedByName,omitempty"`
	RejectedAt     string              `json:"rejectedAt,omitempty"`
	CreatedAt      string              `json:"createdAt"`
	UpdatedAt      string              `json:"updatedAt"`
}

// GRNItem represents a line item in `grn_items`.
type GRNItem struct {
	ProductID        string  `json:"productId"`
	ProductName      string  `json:"productName"`
	VariantID        string  `json:"variantId,omitempty"`
	VariantName      string  `json:"variantName,omitempty"`
	Size             string  `json:"size"`
	OrderedQuantity  int     `json:"orderedQuantity"`
	ReceivedQuantity int     `json:"receivedQuantity"`
	UnitCost         float64 `json:"unitCost"`
	TotalCost        float64 `json:"totalCost"`
	StockID          string  `json:"stockId"`
}

// GRN represents a Goods Received Note in `grns`.
type GRN struct {
	ID               string    `json:"id"`
	GRNNumber        string    `json:"grnNumber"`
	PurchaseOrderID  string    `json:"purchaseOrderId"`
	PONumber         string    `json:"poNumber"`
	SupplierID       string    `json:"supplierId"`
	SupplierName     string    `json:"supplierName"`
	Items            []GRNItem `json:"items"`
	TotalAmount      float64   `json:"totalAmount"`
	Notes            string    `json:"notes,omitempty"`
	ReceivedBy       string    `json:"receivedBy,omitempty"`
	ReceivedDate     string    `json:"receivedDate,omitempty"`
	InventoryUpdated bool      `json:"inventoryUpdated"`
	Status           string    `json:"status"`
	ApprovedBy       string    `json:"approvedBy,omitempty"`
	ApprovedByName   string    `json:"approvedByName,omitempty"`
	ApprovedAt       string    `json:"approvedAt,omitempty"`
	RejectedBy       string    `json:"rejectedBy,omitempty"`
	RejectedByName   string    `json:"rejectedByName,omitempty"`
	RejectedAt       string    `json:"rejectedAt,omitempty"`
	CreatedAt        string    `json:"createdAt"`
	UpdatedAt        string    `json:"updatedAt"`
}

// AdjustmentItem represents a stock adjustment item in `inventory_adjustment_items`.
type AdjustmentItem struct {
	ProductID            string `json:"productId"`
	ProductName          string `json:"productName"`
	VariantID            string `json:"variantId,omitempty"`
	VariantName          string `json:"variantName,omitempty"`
	Size                 string `json:"size"`
	Quantity             int    `json:"quantity"`
	StockID              string `json:"stockId"`
	StockName            string `json:"stockName,omitempty"`
	DestinationStockID   string `json:"destinationStockId,omitempty"`
	DestinationStockName string `json:"destinationStockName,omitempty"`
}

// InventoryAdjustment represents a stock adjustment document in `inventory_adjustments`.
type InventoryAdjustment struct {
	ID               string           `json:"id"`
	AdjustmentNumber string           `json:"adjustmentNumber"`
	Type             string           `json:"type"`
	Items            []AdjustmentItem `json:"items"`
	Reason           string           `json:"reason,omitempty"`
	Notes            string           `json:"notes,omitempty"`
	AdjustedBy       string           `json:"adjustedBy,omitempty"`
	AdjustedByName   string           `json:"adjustedByName,omitempty"`
	ApprovedBy       string           `json:"approvedBy,omitempty"`
	ApprovedByName   string           `json:"approvedByName,omitempty"`
	ApprovedAt       string           `json:"approvedAt,omitempty"`
	RejectedBy       string           `json:"rejectedBy,omitempty"`
	RejectedByName   string           `json:"rejectedByName,omitempty"`
	RejectedAt       string           `json:"rejectedAt,omitempty"`
	Status           string           `json:"status"`
	CreatedAt        string           `json:"createdAt"`
	UpdatedAt        string           `json:"updatedAt"`
}
