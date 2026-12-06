package repository

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"server/internal/auth"
	"server/internal/domain"
)

// AnalyticsRepository handles read-heavy aggregations across orders, inventory, expenses, and settings.
type AnalyticsRepository struct {
	db            *sql.DB
	encryptionKey string
}

// NewAnalyticsRepository creates an AnalyticsRepository.
func NewAnalyticsRepository(db *sql.DB, encryptionKey string) *AnalyticsRepository {
	return &AnalyticsRepository{db: db, encryptionKey: encryptionKey}
}

// OrderItemAnalyticsRow carries joined order-item and catalog fallback attributes.
type OrderItemAnalyticsRow struct {
	OrderDBID          uint64
	ItemRef            string
	VariantRef         string
	Name               string
	VariantName        string
	Size               string
	Quantity           int
	Price              float64
	BuyingPrice        float64
	ProductBuyingPrice float64
	Discount           float64
	Brand              string
	ProductBrand       string
	Category           string
	ProductCategory    string
}

// OrderAnalyticsRow carries an order header and its hydrated items for reporting.
type OrderAnalyticsRow struct {
	DBID                 uint64
	Ref                  string
	PaymentStatus        string
	PaymentMethod        string
	Total                float64
	PaidAmount           float64
	RefundedAmount       float64
	NetTotal             float64
	Discount             float64
	ShippingFee          float64
	TransactionFeeCharge float64
	Fee                  float64
	Status               string
	SourceFrom           string
	SourceName           string
	CouponDiscount       float64
	PromotionDiscount    float64
	CustomerName         string
	CustomerEmail        string
	CustomerPhone        string
	Restocked            bool
	RestockedAt          sql.NullTime
	CreatedAt            time.Time
	Items                []OrderItemAnalyticsRow
	ReturnAdjustments    []ReturnAnalyticsDelta
	ExchangeAdjustments  []ExchangeAnalyticsDelta
}

// ReturnAnalyticsDelta captures financial & COGS impact of an immutable return on an order.
type ReturnAnalyticsDelta struct {
	OrderDBID         uint64
	ReturnTotal       float64
	RefundAmount      float64
	RestockedCOGS     float64
	ReturnedUnits     int
}

// ExchangeAnalyticsDelta captures financial & COGS impact of an immutable exchange on an order.
type ExchangeAnalyticsDelta struct {
	OrderDBID        uint64
	ReturnTotal      float64
	ReplacementTotal float64
	PriceDifference  float64
	RestockedCOGS    float64
	ReplacementCOGS  float64
	NetUnits         int
}

// ExpenseAnalyticsRow represents a financial ledger entry in range queries.
type ExpenseAnalyticsRow struct {
	Ref         string
	ExpenseDate time.Time
	Category    string
	Description string
	Amount      float64
	Type        string
	Status      string
}

// EffectiveBuyingPrice resolves the item unit cost with fallback to catalog buying price.
func (it OrderItemAnalyticsRow) EffectiveBuyingPrice() float64 {
	if it.BuyingPrice > 0 {
		return it.BuyingPrice
	}
	return it.ProductBuyingPrice
}

// EffectiveBrand returns item brand with fallback to catalog product brand.
func (it OrderItemAnalyticsRow) EffectiveBrand() string {
	if b := strings.TrimSpace(it.Brand); b != "" {
		return b
	}
	if b := strings.TrimSpace(it.ProductBrand); b != "" {
		return b
	}
	return "Generic"
}

// EffectiveCategory returns item category with fallback to catalog product category.
func (it OrderItemAnalyticsRow) EffectiveCategory() string {
	if c := strings.TrimSpace(it.Category); c != "" {
		return c
	}
	if c := strings.TrimSpace(it.ProductCategory); c != "" {
		return c
	}
	return "Uncategorized"
}

// EffectiveSource returns normalized acquisition source ("Website", "Store", etc.).
func (o OrderAnalyticsRow) EffectiveSource() string {
	src := strings.TrimSpace(o.SourceFrom)
	if src == "" {
		src = strings.TrimSpace(o.SourceName)
	}
	if src == "" {
		return "Website"
	}
	lower := strings.ToLower(src)
	switch lower {
	case "website", "web", "online":
		return "Website"
	case "store", "pos", "in-store":
		return "Store"
	default:
		return src
	}
}

// GetOrdersWithItemsInRange fetches orders and joined item details within [startUTC, endUTC].
func (r *AnalyticsRepository) GetOrdersWithItemsInRange(
	ctx context.Context,
	startUTC, endUTC time.Time,
	paymentFilter string,
	includeCancelled bool,
	decryptCustomer bool,
) ([]OrderAnalyticsRow, error) {
	where := "WHERE o.created_at >= ? AND o.created_at <= ?"
	args := []any{startUTC, endUTC}

	if !includeCancelled {
		where += " AND UPPER(o.status) NOT IN ('CANCELLED', 'CANCELED', 'REFUNDED', 'RETURNED', 'REFUSED (RTO)', 'REFUSED')"
	}

	pf := strings.TrimSpace(strings.ToUpper(paymentFilter))
	switch pf {
	case "", "ALL":
		// no payment filter
	case "PAID":
		where += " AND UPPER(o.payment_status) IN ('PAID', 'SUCCESS', 'COMPLETED', 'PARTIALLY REFUNDED')"
	default:
		where += " AND UPPER(o.payment_status) = ?"
		args = append(args, pf)
	}

	return r.queryOrdersWithWhere(ctx, where, "ORDER BY o.created_at ASC", 0, args, decryptCustomer)
}

// GetRecentOrders fetches the latest N orders with decrypted customer names and items.
func (r *AnalyticsRepository) GetRecentOrders(ctx context.Context, limit int) ([]OrderAnalyticsRow, error) {
	if limit <= 0 {
		limit = 6
	}
	return r.queryOrdersWithWhere(ctx, "WHERE 1=1", "ORDER BY o.created_at DESC", limit, nil, true)
}

func (r *AnalyticsRepository) queryOrdersWithWhere(
	ctx context.Context,
	whereClause string,
	orderByClause string,
	limit int,
	args []any,
	decryptCustomer bool,
) ([]OrderAnalyticsRow, error) {
	q := `SELECT o.id, o.ref, o.payment_status, COALESCE(o.payment_method,''),
		       o.total, o.paid_amount, o.refunded_amount, o.net_total,
		       o.discount, o.shipping_fee, o.transaction_fee_charge, o.fee,
		       o.status, COALESCE(o.source_from,''), COALESCE(o.source_name,''),
		       COALESCE(o.coupon_discount,0), COALESCE(o.promotion_discount,0),
		       COALESCE(o.customer_name,''), COALESCE(o.customer_email,''), COALESCE(o.customer_phone,''),
		       o.restocked, o.restocked_at, o.created_at
		FROM orders o ` + whereClause + " " + orderByClause
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	orders := make([]OrderAnalyticsRow, 0)
	orderIndex := make(map[uint64]int)
	var ids []uint64
	for rows.Next() {
		var row OrderAnalyticsRow
		var restockedInt int
		if err := rows.Scan(
			&row.DBID, &row.Ref, &row.PaymentStatus, &row.PaymentMethod,
			&row.Total, &row.PaidAmount, &row.RefundedAmount, &row.NetTotal,
			&row.Discount, &row.ShippingFee, &row.TransactionFeeCharge, &row.Fee,
			&row.Status, &row.SourceFrom, &row.SourceName,
			&row.CouponDiscount, &row.PromotionDiscount,
			&row.CustomerName, &row.CustomerEmail, &row.CustomerPhone,
			&restockedInt, &row.RestockedAt, &row.CreatedAt,
		); err != nil {
			return nil, err
		}
		row.Restocked = restockedInt == 1
		if decryptCustomer {
			row.CustomerName = auth.DecryptOrderText(row.CustomerName, r.encryptionKey, row.Ref)
			row.CustomerEmail = auth.DecryptOrderText(row.CustomerEmail, r.encryptionKey, row.Ref)
			row.CustomerPhone = auth.DecryptOrderText(row.CustomerPhone, r.encryptionKey, row.Ref)
		}
		orderIndex[row.DBID] = len(orders)
		ids = append(ids, row.DBID)
		orders = append(orders, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return orders, nil
	}

	const batchSize = 500
	for start := 0; start < len(ids); start += batchSize {
		end := start + batchSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		inArgs := make([]any, len(chunk))
		for i, id := range chunk {
			inArgs[i] = id
		}
		itemRows, err := r.db.QueryContext(
			ctx,
			`SELECT oi.order_id, oi.item_ref, COALESCE(oi.variant_ref,''),
			        COALESCE(oi.name,''), COALESCE(oi.variant_name,''), COALESCE(oi.size,''),
			        oi.quantity, oi.price, oi.buying_price, COALESCE(p.buying_price,0),
			        oi.discount, COALESCE(oi.brand,''), COALESCE(p.brand,''),
			        COALESCE(oi.category,''), COALESCE(p.category,'')
			 FROM order_items oi
			 LEFT JOIN products p ON p.ref = oi.item_ref
			 WHERE oi.order_id IN (`+placeholders(len(chunk))+`)
			 ORDER BY oi.id ASC`,
			inArgs...,
		)
		if err != nil {
			return nil, err
		}
		for itemRows.Next() {
			var it OrderItemAnalyticsRow
			if err := itemRows.Scan(
				&it.OrderDBID, &it.ItemRef, &it.VariantRef,
				&it.Name, &it.VariantName, &it.Size,
				&it.Quantity, &it.Price, &it.BuyingPrice, &it.ProductBuyingPrice,
				&it.Discount, &it.Brand, &it.ProductBrand,
				&it.Category, &it.ProductCategory,
			); err != nil {
				_ = itemRows.Close()
				return nil, err
			}
			if idx, ok := orderIndex[it.OrderDBID]; ok {
				orders[idx].Items = append(orders[idx].Items, it)
			}
		}
		if err := itemRows.Err(); err != nil {
			_ = itemRows.Close()
			return nil, err
		}
		_ = itemRows.Close()

		// Hydrate immutable return adjustments for partial returns on active orders
		retRows, err := r.db.QueryContext(
			ctx,
			`SELECT r.order_id, r.return_total, r.refund_amount,
			        COALESCE(SUM(CASE WHEN ori.restocked = 1 THEN ori.buying_price * ori.quantity ELSE 0 END), 0),
			        COALESCE(SUM(ori.quantity), 0)
			 FROM order_returns r
			 LEFT JOIN order_return_items ori ON ori.return_id = r.id
			 WHERE r.order_id IN (`+placeholders(len(chunk))+`) AND UPPER(r.status) != 'CANCELLED'
			 GROUP BY r.id`,
			inArgs...,
		)
		if err == nil {
			for retRows.Next() {
				var d ReturnAnalyticsDelta
				if retRows.Scan(&d.OrderDBID, &d.ReturnTotal, &d.RefundAmount, &d.RestockedCOGS, &d.ReturnedUnits) == nil {
					if idx, ok := orderIndex[d.OrderDBID]; ok {
						orders[idx].ReturnAdjustments = append(orders[idx].ReturnAdjustments, d)
					}
				}
			}
			_ = retRows.Close()
		}

		// Hydrate immutable exchange deltas for completed exchanges
		exRows, err := r.db.QueryContext(
			ctx,
			`SELECT e.original_order_id, e.return_total, e.replacement_total, e.price_difference,
			        COALESCE(SUM(CASE WHEN UPPER(ei.direction) = 'RETURNED' AND ei.restocked = 1 THEN ei.buying_price * ei.quantity ELSE 0 END), 0),
			        COALESCE(SUM(CASE WHEN UPPER(ei.direction) = 'REPLACEMENT' THEN ei.buying_price * ei.quantity ELSE 0 END), 0),
			        COALESCE(SUM(CASE WHEN UPPER(ei.direction) = 'REPLACEMENT' THEN ei.quantity ELSE -ei.quantity END), 0)
			 FROM exchanges e
			 LEFT JOIN exchange_items ei ON ei.exchange_id = e.id
			 WHERE e.original_order_id IN (`+placeholders(len(chunk))+`) AND UPPER(e.status) = 'COMPLETED'
			 GROUP BY e.id`,
			inArgs...,
		)
		if err == nil {
			for exRows.Next() {
				var d ExchangeAnalyticsDelta
				if exRows.Scan(&d.OrderDBID, &d.ReturnTotal, &d.ReplacementTotal, &d.PriceDifference, &d.RestockedCOGS, &d.ReplacementCOGS, &d.NetUnits) == nil {
					if idx, ok := orderIndex[d.OrderDBID]; ok {
						orders[idx].ExchangeAdjustments = append(orders[idx].ExchangeAdjustments, d)
					}
				}
			}
			_ = exRows.Close()
		}
	}

	return orders, nil
}

// GetExpensesInRange returns non-deleted expenses/income rows within [startUTC, endUTC].
func (r *AnalyticsRepository) GetExpensesInRange(
	ctx context.Context,
	startUTC, endUTC time.Time,
	category, statusFilter, typeFilter string,
) ([]ExpenseAnalyticsRow, error) {
	where := "WHERE is_deleted = 0 AND COALESCE(expense_date, created_at) >= ? AND COALESCE(expense_date, created_at) <= ?"
	args := []any{startUTC, endUTC}

	if c := strings.TrimSpace(category); c != "" && !strings.EqualFold(c, "all") {
		where += " AND LOWER(COALESCE(category,'')) = ?"
		args = append(args, strings.ToLower(c))
	}
	if st := strings.TrimSpace(statusFilter); st != "" && !strings.EqualFold(st, "all") {
		where += " AND UPPER(status) = ?"
		args = append(args, strings.ToUpper(st))
	}
	if tp := strings.TrimSpace(typeFilter); tp != "" && !strings.EqualFold(tp, "all") {
		where += " AND LOWER(type) = ?"
		args = append(args, strings.ToLower(tp))
	}

	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, COALESCE(expense_date, created_at), COALESCE(NULLIF(category,''), 'General'),
		        COALESCE(NULLIF(note,''), NULLIF(expense_for,''), NULLIF(payee,''), COALESCE(category,'')),
		        amount, type, status
		 FROM expenses `+where+` ORDER BY COALESCE(expense_date, created_at) DESC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]ExpenseAnalyticsRow, 0)
	for rows.Next() {
		var row ExpenseAnalyticsRow
		if err := rows.Scan(&row.Ref, &row.ExpenseDate, &row.Category, &row.Description, &row.Amount, &row.Type, &row.Status); err != nil {
			return nil, err
		}
		list = append(list, row)
	}
	return list, rows.Err()
}

// GetLowStockAlerts fetches up to limit inventory rows whose quantity <= threshold.
func (r *AnalyticsRepository) GetLowStockAlerts(ctx context.Context, threshold, limit int) ([]domain.LowStockAlertItem, error) {
	if threshold <= 0 {
		threshold = 5
	}
	if limit <= 0 {
		limit = 10
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT p.ref, p.name, COALESCE(pv.variant_name, si.variant_ref), si.size, si.quantity, COALESCE(p.thumbnail_url,'')
		 FROM stock_inventory si
		 JOIN products p ON p.id = si.product_id
		 JOIN stocks s ON s.id = si.stock_id
		 LEFT JOIN product_variants pv ON pv.product_id = si.product_id AND pv.ref = si.variant_ref
		 WHERE p.is_deleted = 0 AND s.is_deleted = 0 AND si.quantity <= ?
		 ORDER BY si.quantity ASC, p.name ASC
		 LIMIT ?`,
		threshold, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.LowStockAlertItem, 0)
	for rows.Next() {
		var item domain.LowStockAlertItem
		if err := rows.Scan(&item.ProductID, &item.ProductName, &item.VariantName, &item.Size, &item.CurrentStock, &item.Thumbnail); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}
