package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"server/internal/apperror"
	"server/internal/auth"
	"server/internal/domain"
	"server/internal/httputil"
	"server/internal/repository"
	"server/internal/storage"
	"server/internal/vision"
)

const posExchangeMaxWorkingDays = 14

var colomboLoc = time.FixedZone("Asia/Colombo", 5*3600+30*60)

// POSService encapsulates Point-of-Sale catalog, cart, order, exchange, return, void, e-bill SMS, and petty cash workflows.
type POSService struct {
	orderRepo    *repository.OrderRepository
	invRepo      *repository.InventoryRepository
	catalogRepo  *repository.CatalogRepository
	settingsRepo *repository.SettingsRepository
	notifRepo    *repository.NotificationRepository
	msg          *MessagingService
	mktSvc       *MarketingService
	r2           *storage.R2Client
	vision       *vision.Index
}

// NewPOSService creates a POSService instance.
func NewPOSService(
	orderRepo *repository.OrderRepository,
	invRepo *repository.InventoryRepository,
	catalogRepo *repository.CatalogRepository,
	settingsRepo *repository.SettingsRepository,
	notifRepo *repository.NotificationRepository,
	msg *MessagingService,
	r2 *storage.R2Client,
) *POSService {
	return &POSService{
		orderRepo:    orderRepo,
		invRepo:      invRepo,
		catalogRepo:  catalogRepo,
		settingsRepo: settingsRepo,
		notifRepo:    notifRepo,
		msg:          msg,
		r2:           r2,
		vision:       vision.NewIndex(r2),
	}
}

// SetVisionIndex overrides the visual index (allowing sharing one index across services).
func (s *POSService) SetVisionIndex(idx *vision.Index) {
	if idx != nil {
		s.vision = idx
	}
}

// SetMarketingService wires promotion evaluation for POS catalog & orders.
func (s *POSService) SetMarketingService(mkt *MarketingService) {
	if mkt != nil {
		s.mktSvc = mkt
	}
}

// GetActivePromotions lists currently active promotions for POS evaluation.
func (s *POSService) GetActivePromotions(ctx context.Context) ([]domain.Promotion, error) {
	if s.mktSvc == nil {
		return []domain.Promotion{}, nil
	}
	return s.mktSvc.ListActivePromotions(ctx)
}

func (s *POSService) requireRepos() error {
	if s.orderRepo == nil || s.invRepo == nil || s.catalogRepo == nil {
		return apperror.ServiceUnavailable("Database not configured")
	}
	return nil
}

// ==================== Stocks, Products & Stock Inventory ====================

func (s *POSService) GetAvailableStocks(ctx context.Context) ([]domain.Stock, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	stocks, err := s.orderRepo.ListActiveStocks(ctx)
	if err != nil {
		return nil, apperror.Internal("Failed to fetch available stocks", err)
	}
	return stocks, nil
}

func (s *POSService) ListProductsByStock(ctx context.Context, stockID string, page, size int) ([]domain.Product, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(stockID) == "" {
		return nil, apperror.BadRequest("stockId is required")
	}
	refs, err := s.orderRepo.FindProductRefsByStock(ctx, stockID)
	if err != nil {
		return nil, apperror.Internal("Failed to load stock product references", err)
	}
	if len(refs) == 0 {
		return []domain.Product{}, nil
	}
	products, err := s.catalogRepo.FindProductsByRefs(ctx, refs, true)
	if err != nil {
		return nil, apperror.Internal("Failed to load stock products", err)
	}

	active := make([]domain.Product, 0, len(products))
	for _, p := range products {
		if p.Status {
			active = append(active, p)
		}
	}
	sort.Slice(active, func(i, j int) bool {
		return active[i].Name < active[j].Name
	})

	if size <= 0 {
		return active, nil
	}
	if page <= 0 {
		page = 1
	}
	start := (page - 1) * size
	if start >= len(active) {
		return []domain.Product{}, nil
	}
	end := start + size
	if end > len(active) {
		end = len(active)
	}
	return active[start:end], nil
}

func (s *POSService) SearchProductsByStock(ctx context.Context, stockID, query string) ([]domain.Product, error) {
	all, err := s.ListProductsByStock(ctx, stockID, 1, 0)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return all, nil
	}
	matched := make([]domain.Product, 0)
	for _, p := range all {
		if posProductMatches(p, q) {
			matched = append(matched, p)
		}
	}
	return matched, nil
}

// SearchProductsByImage ranks active products in stockID by pure-Go computer-vision similarity.
func (s *POSService) SearchProductsByImage(ctx context.Context, stockID string, imageBytes []byte, limit int) ([]domain.Product, error) {
	all, err := s.ListProductsByStock(ctx, stockID, 1, 0)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return []domain.Product{}, nil
	}
	if s.vision == nil {
		s.vision = vision.NewIndex(s.r2)
	}
	if limit <= 0 || limit > 40 {
		limit = 16
	}
	ranked, err := s.vision.RankProducts(ctx, all, imageBytes, limit)
	if err != nil {
		return nil, apperror.BadRequest(err.Error())
	}
	return ranked, nil
}

// WarmVisionIndex pre-computes visual descriptors for all active products in the background
// so the first POS image search request responds immediately without waiting on cold R2 reads.
func (s *POSService) WarmVisionIndex(ctx context.Context) {
	if s.catalogRepo == nil {
		return
	}
	if s.vision == nil {
		s.vision = vision.NewIndex(s.r2)
	}
	activeOnly := true
	products, err := s.catalogRepo.QueryProducts(ctx, domain.ProductFilter{
		Status: &activeOnly,
	})
	if err != nil || len(products) == 0 {
		return
	}
	s.vision.EnsureProducts(ctx, products)
}

func posProductMatches(p domain.Product, q string) bool {
	if strings.Contains(strings.ToLower(p.Name), q) ||
		strings.Contains(strings.ToLower(p.ProductID), q) ||
		strings.Contains(strings.ToLower(p.Brand), q) ||
		strings.Contains(strings.ToLower(p.Category), q) {
		return true
	}
	for _, v := range p.Variants {
		if strings.Contains(strings.ToLower(v.VariantName), q) ||
			strings.Contains(strings.ToLower(v.VariantID), q) ||
			strings.Contains(strings.ToLower(v.ID), q) {
			return true
		}
	}
	return false
}

func (s *POSService) GetStockInventory(ctx context.Context, stockID, productID, variantID, size string) (*domain.InventoryItem, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	item, err := s.invRepo.FindInventoryBySpecs(ctx, productID, variantID, size, stockID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, apperror.Internal("Failed to fetch stock inventory", err)
	}
	return item, nil
}

func (s *POSService) GetProductInventoryByStock(ctx context.Context, stockID, productID string) ([]domain.InventoryItem, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	items, err := s.invRepo.ListInventoryByProductAndStock(ctx, productID, stockID)
	if err != nil {
		return nil, apperror.Internal("Failed to fetch product inventory", err)
	}
	return items, nil
}

// ==================== POS Cart ====================

func (s *POSService) GetCart(ctx context.Context, stockID string, userID uint64) ([]domain.POSCartItem, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	items, err := s.orderRepo.ListPOSCart(ctx, stockID, userID)
	if err != nil {
		return nil, apperror.Internal("Failed to fetch POS cart", err)
	}
	return items, nil
}

func (s *POSService) AddToCart(ctx context.Context, item domain.POSCartItem, userID uint64) error {
	if err := s.requireRepos(); err != nil {
		return err
	}
	if strings.TrimSpace(item.StockID) == "" || strings.TrimSpace(item.ItemID) == "" {
		return apperror.BadRequest("stockId and itemId are required")
	}
	if err := s.orderRepo.AddToPOSCart(ctx, item, userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apperror.NotFound("Stock location not found")
		}
		return apperror.Internal("Failed to add item to POS cart", err)
	}
	return nil
}

func (s *POSService) UpdateCartItemQuantity(ctx context.Context, item domain.POSCartItem, newQty int, userID uint64) error {
	if err := s.requireRepos(); err != nil {
		return err
	}
	if newQty <= 0 {
		return s.RemoveFromCart(ctx, item, userID)
	}
	found, err := s.orderRepo.UpdatePOSCartQuantity(ctx, item, newQty, userID)
	if err != nil {
		return apperror.Internal("Failed to update POS cart item", err)
	}
	if !found {
		return apperror.NotFound("Cart item not found")
	}
	return nil
}

func (s *POSService) RemoveFromCart(ctx context.Context, item domain.POSCartItem, userID uint64) error {
	if err := s.requireRepos(); err != nil {
		return err
	}
	if strings.TrimSpace(item.StockID) == "" {
		return apperror.BadRequest("stockId is required")
	}
	if _, err := s.orderRepo.RemoveFromPOSCart(ctx, item, userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return apperror.Internal("Failed to remove item from POS cart", err)
	}
	return nil
}

func (s *POSService) ClearCart(ctx context.Context, stockID string, userID uint64) error {
	if err := s.requireRepos(); err != nil {
		return err
	}
	if err := s.orderRepo.ClearPOSCart(ctx, stockID, userID, true); err != nil {
		return apperror.Internal("Failed to clear POS cart", err)
	}
	return nil
}

// ==================== POS Payment Methods & Orders ====================

func (s *POSService) GetPaymentMethods(ctx context.Context) ([]map[string]any, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	methods, err := s.orderRepo.FindPaymentMethodsByChannel(ctx, "Store")
	if err != nil {
		return nil, apperror.Internal("Failed to fetch payment methods", err)
	}
	return methods, nil
}

func (s *POSService) CreatePOSOrder(ctx context.Context, o domain.Order, cashierID uint64, cashierRef string) (*domain.Order, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	if len(o.Items) == 0 {
		return nil, apperror.BadRequest("Order items are required")
	}
	if strings.TrimSpace(o.OrderID) == "" {
		o.OrderID = auth.NewRef("POS-", 8, true)
	}
	o.From = "Store"
	o.SourceName = "POS"
	if o.UserID == nil && cashierRef != "" {
		u := cashierRef
		o.UserID = &u
	}

	// Verify active automatic promotions server-side when POS order claims promotions.
	if s.mktSvc != nil && (o.PromotionDiscount > 0 || len(o.AppliedPromotionIDs) > 0 || strings.TrimSpace(o.AppliedPromotionID) != "") {
		cartItems := make([]domain.CartCheckItem, 0, len(o.Items))
		var itemDiscountsSum, netBeforePromo float64
		for _, it := range o.Items {
			lineGross := round2(it.Price * float64(it.Quantity))
			itemDiscountsSum += it.Discount
			netBeforePromo += math.Max(0, lineGross-it.Discount)
			cartItems = append(cartItems, domain.CartCheckItem{
				ItemID:    it.ItemID,
				ProductID: it.ItemID,
				VariantID: it.VariantID,
				Quantity:  it.Quantity,
				Price:     it.Price,
				Discount:  it.Discount,
				Brand:     it.Brand,
				Category:  it.Category,
			})
		}
		promoDisc, _, promoIDs, err := s.mktSvc.CalculateCartPromotions(ctx, cartItems, round2(netBeforePromo))
		if err == nil {
			o.PromotionDiscount = round2(math.Min(promoDisc, netBeforePromo))
			o.AppliedPromotionIDs = promoIDs
			if len(promoIDs) > 0 {
				o.AppliedPromotionID = promoIDs[0]
			} else {
				o.AppliedPromotionID = ""
			}
			o.Discount = round2(itemDiscountsSum + o.PromotionDiscount)
		}
	}

	created, err := s.orderRepo.CreatePOSOrder(ctx, o, cashierID)
	if err != nil {
		return nil, apperror.Internal("Failed to create POS order", err)
	}
	return created, nil
}

func (s *POSService) CountTodayPOSOrders(ctx context.Context, stockID string) (int, error) {
	if err := s.requireRepos(); err != nil {
		return 0, err
	}
	count, err := s.orderRepo.CountTodayPOSOrders(ctx, stockID)
	if err != nil {
		return 0, apperror.Internal("Failed to count today POS orders", err)
	}
	return count, nil
}

func (s *POSService) ListPOSOrders(ctx context.Context, filter repository.OrderFilter) ([]domain.Order, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	if filter.Page <= 0 {
		filter.Page = 1
	}
	if filter.Size <= 0 {
		filter.Size = 10
	} else if filter.Size > 200 {
		filter.Size = 200
	}
	if strings.TrimSpace(filter.From) == "" {
		filter.From = "Store"
	}
	if strings.TrimSpace(filter.StartDate) == "" && strings.TrimSpace(filter.EndDate) == "" && strings.TrimSpace(filter.OrderID) == "" {
		today := time.Now().In(colomboLoc).Format("2006-01-02")
		filter.StartDate = today
		filter.EndDate = today
	}
	orders, _, err := s.orderRepo.FindOrdersPaginated(ctx, filter)
	if err != nil {
		return nil, apperror.Internal("Failed to list POS orders", err)
	}
	return orders, nil
}

func (s *POSService) GetOrderByID(ctx context.Context, orderID string) (*domain.Order, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	order, err := s.orderRepo.FindOrderByRef(ctx, orderID, true, "")
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Order not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load order", err)
	}
	return order, nil
}

// ==================== POS Exchanges, Returns & Same-Day Voids ====================

// ExchangeRequest mirrors the frontend POS exchange POST payload.
type ExchangeRequest struct {
	OriginalOrderID  string                `json:"originalOrderId"`
	StockID          string                `json:"stockId"`
	ReturnedItems    []domain.ExchangeItem `json:"returnedItems"`
	ReplacementItems []domain.ExchangeItem `json:"replacementItems"`
	PaymentMethod    string                `json:"paymentMethod"`
	PaymentReceived  float64               `json:"paymentReceived"`
	RefundMethod     string                `json:"refundMethod"`
	BankAccountID    string                `json:"bankAccountId"`
	ReferenceNo      string                `json:"referenceNo"`
	Notes            string                `json:"notes"`
	OverrideWindow   bool                  `json:"overrideWindow"`
	OverrideReason   string                `json:"overrideReason"`
	SendNotification bool                  `json:"sendNotification"`
}

func (s *POSService) CheckExchangeEligibility(ctx context.Context, orderID, stockID string) (map[string]any, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	order, err := s.orderRepo.FindOrderByRef(ctx, orderID, false, "")
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]any{"eligible": false, "reason": "Order not found"}, nil
	}
	if err != nil {
		return nil, apperror.Internal("Failed to look up order for exchange", err)
	}

	if !domain.IsStoreOrder(order.From) {
		return map[string]any{
			"eligible": false,
			"order":    order,
			"reason":   "Only in-store POS orders are eligible for POS exchange (Website orders can be exchanged in ERP)",
		}, nil
	}
	if stockID != "" && order.StockID != "" && order.StockID != stockID {
		return map[string]any{
			"eligible": false,
			"order":    order,
			"reason":   "Order belongs to a different store location",
		}, nil
	}
	normStatus := domain.NormalizeOrderStatus(order.Status)
	if normStatus != domain.OrderStatusCompleted {
		return map[string]any{
			"eligible": false,
			"order":    order,
			"reason":   fmt.Sprintf("Orders in status %s cannot be exchanged", order.Status),
		}, nil
	}

	createdAt, _ := time.Parse(time.RFC3339, order.CreatedAt)
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	workingDays := countWorkingDaysBetween(createdAt.In(colomboLoc), time.Now().In(colomboLoc))
	daysRemaining := posExchangeMaxWorkingDays - workingDays
	if daysRemaining < 0 {
		daysRemaining = 0
	}

	remainingMap, err := s.orderRepo.GetOrderReturnableSummary(ctx, order.OrderID)
	if err != nil {
		return nil, apperror.Internal("Failed to compute remaining exchangeable quantities", err)
	}
	existingExchanges, err := s.orderRepo.ListExchanges(ctx, "", order.OrderID, 50)
	if err != nil {
		return nil, apperror.Internal("Failed to check prior exchanges", err)
	}
	existingReturns, _ := s.orderRepo.ListOrderReturns(ctx, order.OrderID)

	updatedOrder := *order
	availableItems := make([]domain.OrderItem, len(order.Items))
	anyExchangeable := false
	for i, it := range order.Items {
		copyItem := it
		availQty := remainingMap[exchangeItemKey(it.ItemID, it.VariantID, it.Size)]
		if availQty < 0 {
			availQty = 0
		}
		if availQty > 0 {
			anyExchangeable = true
		}
		copyItem.MaxQuantity = availQty
		availableItems[i] = copyItem
	}
	updatedOrder.Items = availableItems

	if workingDays > posExchangeMaxWorkingDays {
		return map[string]any{
			"eligible":            false,
			"windowExpired":       true,
			"order":               &updatedOrder,
			"reason":              fmt.Sprintf("Exchange period has expired (%d working days since purchase; limit is %d working days)", workingDays, posExchangeMaxWorkingDays),
			"workingDaysElapsed":  workingDays,
			"daysRemaining":       0,
			"remainingQuantities": remainingMap,
			"existingExchanges":   existingExchanges,
			"existingReturns":     existingReturns,
		}, nil
	}

	if !anyExchangeable {
		return map[string]any{
			"eligible":            false,
			"order":               &updatedOrder,
			"reason":              "All items in this order have already been exchanged or returned",
			"workingDaysElapsed":  workingDays,
			"daysRemaining":       daysRemaining,
			"remainingQuantities": remainingMap,
			"existingExchanges":   existingExchanges,
			"existingReturns":     existingReturns,
		}, nil
	}

	return map[string]any{
		"eligible":            true,
		"order":               &updatedOrder,
		"workingDaysElapsed":  workingDays,
		"daysRemaining":       daysRemaining,
		"remainingQuantities": remainingMap,
		"existingExchanges":   existingExchanges,
		"existingReturns":     existingReturns,
	}, nil
}

func (s *POSService) ProcessExchange(ctx context.Context, req ExchangeRequest, actor domain.OrderActor) (*domain.ExchangeRecord, *domain.CreditNote, error) {
	if err := s.requireRepos(); err != nil {
		return nil, nil, err
	}
	if len(req.ReturnedItems) == 0 {
		return nil, nil, apperror.BadRequest("At least one returned item is required")
	}

	elig, err := s.CheckExchangeEligibility(ctx, req.OriginalOrderID, req.StockID)
	if err != nil {
		return nil, nil, err
	}
	eligible, _ := elig["eligible"].(bool)
	windowExpired, _ := elig["windowExpired"].(bool)
	if !eligible {
		if windowExpired && req.OverrideWindow && strings.TrimSpace(req.OverrideReason) != "" {
			if !isManagerOrAdminRole(actor.Role) {
				return nil, nil, apperror.Forbidden("Only an Admin or Manager can override the 14-working-day exchange window")
			}
		} else {
			reason, _ := elig["reason"].(string)
			if reason == "" {
				reason = "Order is not eligible for exchange"
			}
			return nil, nil, apperror.BadRequest(reason)
		}
	}

	order, _ := elig["order"].(*domain.Order)
	if order == nil {
		return nil, nil, apperror.NotFound("Order not found")
	}
	maxByKey := make(map[string]int, len(order.Items))
	for _, it := range order.Items {
		maxByKey[exchangeItemKey(it.ItemID, it.VariantID, it.Size)] = it.MaxQuantity
	}

	var returnTotal float64
	requestedReturnQty := make(map[string]int)
	for idx := range req.ReturnedItems {
		ret := &req.ReturnedItems[idx]
		if ret.Quantity <= 0 {
			return nil, nil, apperror.BadRequest("Returned quantity must be positive")
		}
		key := exchangeItemKey(ret.ItemID, ret.VariantID, ret.Size)
		requestedReturnQty[key] += ret.Quantity
		if requestedReturnQty[key] > maxByKey[key] {
			return nil, nil, apperror.BadRequest(fmt.Sprintf("Returned quantity exceeds remaining exchangeable quantity for %s", ret.Name))
		}
		unitNet := ret.Price - ret.Discount
		if unitNet < 0 {
			unitNet = 0
		}
		returnTotal += unitNet * float64(ret.Quantity)
	}

	var replacementTotal float64
	for _, rep := range req.ReplacementItems {
		if rep.Quantity <= 0 {
			return nil, nil, apperror.BadRequest("Replacement quantity must be positive")
		}
		unitNet := rep.Price - rep.Discount
		if unitNet < 0 {
			unitNet = 0
		}
		replacementTotal += unitNet * float64(rep.Quantity)
	}

	priceDiff := math.Round((replacementTotal-returnTotal)*100) / 100
	var refundGiven, creditIssued float64
	refundMethod := strings.TrimSpace(req.RefundMethod)
	if priceDiff < 0 {
		absDiff := math.Abs(priceDiff)
		if refundMethod == "" {
			refundMethod = domain.RefundMethodStoreCredit
		}
		refundMethod = domain.NormalizeRefundMethod(refundMethod)
		if refundMethod == domain.RefundMethodStoreCredit {
			creditIssued = absDiff
		} else {
			refundGiven = absDiff
		}
	}

	notes := strings.TrimSpace(req.Notes)
	if req.OverrideWindow && strings.TrimSpace(req.OverrideReason) != "" {
		if notes != "" {
			notes += " | "
		}
		notes += "Window Override: " + strings.TrimSpace(req.OverrideReason)
	}

	rec := domain.ExchangeRecord{
		OriginalOrderID:  order.OrderID,
		StockID:          req.StockID,
		ReturnedItems:    req.ReturnedItems,
		ReplacementItems: req.ReplacementItems,
		ReturnTotal:      math.Round(returnTotal*100) / 100,
		ReplacementTotal: math.Round(replacementTotal*100) / 100,
		PriceDifference:  priceDiff,
		CreditIssued:     creditIssued,
		PaymentMethod:    req.PaymentMethod,
		PaymentReceived:  req.PaymentReceived,
		RefundGiven:      refundGiven,
		RefundMethod:     refundMethod,
		BankAccountID:    req.BankAccountID,
		ReferenceNo:      req.ReferenceNo,
		Status:           "COMPLETED",
		ProcessedBy:      actor.Ref,
		ProcessedByName:  actor.Name,
		Notes:            notes,
	}

	saved, cn, err := s.orderRepo.ProcessExchangeTx(ctx, order.OrderID, rec, actor)
	if err != nil {
		return nil, nil, classifyOrderRepoError(err, "Failed to process exchange")
	}

	if s.notifRepo != nil {
		msg := fmt.Sprintf("POS Exchange %s processed on order #%s by %s.", saved.ID, strings.ToUpper(order.OrderID), firstNonEmpty(actor.Name, actor.Ref, "Cashier"))
		if cn != nil {
			msg += fmt.Sprintf(" Credit Note %s (%s).", cn.ID, formatLKR(cn.Amount))
		}
		_ = s.notifRepo.CreateERPNotification(context.Background(), "EXCHANGE", "POS Exchange Processed", msg, map[string]any{
			"orderId": order.OrderID, "exchangeId": saved.ID, "creditNoteId": creditNoteIDOrEmpty(cn),
		})
	}
	if req.SendNotification && s.msg != nil {
		go s.dispatchPOSExchangeSMS(order.OrderID, *saved, cn)
	}
	return saved, cn, nil
}

func (s *POSService) dispatchPOSExchangeSMS(orderRef string, ex domain.ExchangeRecord, cn *domain.CreditNote) {
	if s.msg == nil || s.orderRepo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	order, err := s.orderRepo.FindOrderByRef(ctx, orderRef, false, "")
	if err != nil || order.Customer == nil {
		return
	}
	phone := FormatPhoneForSMS(firstNonEmpty(order.Customer.Phone, order.Customer.ShippingPhone))
	if phone == "" {
		return
	}
	ebillURL := s.msg.ebillURL(order.OrderID)
	body := BuildExchangeSMS(*order, ex, cn, ebillURL)
	msgHash := sha256Hex("EXCHANGE_SMS|" + ex.ID + "|" + phone)
	dedupeKey := repository.NotificationDedupeKey("EXCHANGE_SMS", order.OrderID, ex.ID, phone)
	if claimRef, claimed, err := s.orderRepo.ClaimNotification(ctx, order.OrderID, "EXCHANGE_SMS", phone, body, msgHash, dedupeKey); err == nil && claimed {
		finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := s.msg.SendSMS(ctx, phone, body); err != nil {
			_ = s.orderRepo.FinalizeNotificationClaim(finalCtx, claimRef, "FAILED", "")
		} else {
			_ = s.orderRepo.FinalizeNotificationClaim(finalCtx, claimRef, "SENT", body)
		}
		finalCancel()
	}
}

// ProcessPOSReturn processes an in-store Customer Return + Credit Note (`RET` + `CRN`) from POS.
func (s *POSService) ProcessPOSReturn(ctx context.Context, orderID string, req ProcessReturnRequest, actor domain.OrderActor) (*domain.Order, *domain.OrderReturn, *domain.CreditNote, error) {
	if err := s.requireRepos(); err != nil {
		return nil, nil, nil, err
	}
	if strings.TrimSpace(req.Reason) == "" {
		return nil, nil, nil, apperror.BadRequest("Return reason is required")
	}
	updated, ret, cn, err := s.orderRepo.ProcessReturnTx(ctx, orderID, repository.ProcessReturnInput{
		ReturnType:    "CUSTOMER_RETURN",
		Reason:        req.Reason,
		Notes:         req.Notes,
		StockID:       req.StockID,
		Items:         req.Items,
		RefundAmount:  req.RefundAmount,
		RefundMethod:  req.RefundMethod,
		BankAccountID: req.BankAccountID,
		ReferenceNo:   req.ReferenceNo,
	}, actor)
	if err != nil {
		return nil, nil, nil, classifyOrderRepoError(err, "Failed to process POS return")
	}
	if s.notifRepo != nil {
		msg := fmt.Sprintf("POS Return %s processed on order #%s by %s (Restocked: %d, Damaged: %d).", ret.ID, strings.ToUpper(updated.OrderID), firstNonEmpty(actor.Name, actor.Ref, "Staff"), ret.RestockedQty, ret.DamagedQty)
		if cn != nil {
			msg += fmt.Sprintf(" Credit Note %s (%s).", cn.ID, formatLKR(cn.Amount))
		}
		_ = s.notifRepo.CreateERPNotification(context.Background(), "RETURN", "POS Return Processed", msg, map[string]any{
			"orderId": updated.OrderID, "returnId": ret.ID, "creditNoteId": creditNoteIDOrEmpty(cn),
		})
	}
	return updated, ret, cn, nil
}

// VoidPOSOrder voids a same-day Store POS invoice (Manager/Admin only, restores stock, issues Credit Note).
func (s *POSService) VoidPOSOrder(ctx context.Context, orderID string, req CancelOrderRequest, actor domain.OrderActor) (*domain.Order, *domain.CreditNote, error) {
	if err := s.requireRepos(); err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(req.Reason) == "" {
		return nil, nil, apperror.BadRequest("Void reason is required")
	}
	if !isManagerOrAdminRole(actor.Role) {
		return nil, nil, apperror.Forbidden("Only an Admin or Manager can void a same-day POS invoice")
	}
	restock := true
	if req.Restock != nil {
		restock = *req.Restock
	}
	updated, cn, err := s.orderRepo.CancelOrderTx(ctx, orderID, repository.CancelOrderInput{
		Reason:        req.Reason,
		Notes:         req.Notes,
		Restock:       restock,
		RefundMethod:  req.RefundMethod,
		BankAccountID: req.BankAccountID,
		ReferenceNo:   req.ReferenceNo,
		IsVoid:        true,
	}, actor)
	if err != nil {
		return nil, nil, classifyOrderRepoError(err, "Failed to void POS order")
	}
	if s.notifRepo != nil {
		msg := fmt.Sprintf("POS Order #%s was voided by %s (Reason: %s).", strings.ToUpper(updated.OrderID), firstNonEmpty(actor.Name, actor.Ref, "Manager"), req.Reason)
		if cn != nil {
			msg += fmt.Sprintf(" Credit Note %s (%s).", cn.ID, formatLKR(cn.Amount))
		}
		_ = s.notifRepo.CreateERPNotification(context.Background(), "ORDER_ALERT", "POS Order Voided", msg, map[string]any{
			"orderId": updated.OrderID, "isVoid": true, "creditNoteId": creditNoteIDOrEmpty(cn),
		})
	}
	return updated, cn, nil
}

func (s *POSService) ListExchanges(ctx context.Context, stockID string, limit int) ([]domain.ExchangeRecord, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	list, err := s.orderRepo.ListExchanges(ctx, stockID, "", limit)
	if err != nil {
		return nil, apperror.Internal("Failed to load exchanges", err)
	}
	return list, nil
}

func (s *POSService) ListExchangesByOrder(ctx context.Context, orderID string) ([]domain.ExchangeRecord, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	list, err := s.orderRepo.ListExchanges(ctx, "", orderID, 50)
	if err != nil {
		return nil, apperror.Internal("Failed to load exchanges for order", err)
	}
	return list, nil
}

func (s *POSService) GetExchange(ctx context.Context, ref string) (*domain.ExchangeRecord, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	rec, err := s.orderRepo.FindExchangeByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load exchange", err)
	}
	return rec, nil
}

func exchangeItemKey(itemID, variantID, size string) string {
	return strings.TrimSpace(itemID) + "::" + strings.TrimSpace(variantID) + "::" + strings.TrimSpace(size)
}

func countWorkingDaysBetween(start, end time.Time) int {
	sDate := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
	eDate := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, time.UTC)
	if !eDate.After(sDate) {
		return 0
	}
	days := 0
	for d := sDate.AddDate(0, 0, 1); !d.After(eDate); d = d.AddDate(0, 0, 1) {
		wd := d.Weekday()
		if wd != time.Saturday && wd != time.Sunday {
			days++
		}
	}
	return days
}

// ==================== POS e-Bill SMS ====================

func (s *POSService) SendEBillSMS(ctx context.Context, orderID, phone string) error {
	if err := s.requireRepos(); err != nil {
		return err
	}
	normPhone := FormatPhoneForSMS(phone)
	if normPhone == "" {
		return apperror.BadRequest("Valid phone number is required")
	}

	order, err := s.orderRepo.FindOrderByRef(ctx, orderID, false, "")
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Order not found")
	}
	if err != nil {
		return apperror.Internal("Failed to look up order for e-Bill", err)
	}

	ebillURL := s.msg.ebillURL(order.OrderID)
	body := BuildEBillSMS(*order, ebillURL)

	hashSum := sha256.Sum256([]byte(order.OrderID + ":" + normPhone))
	hashVal := hex.EncodeToString(hashSum[:])
	dedupeKey := repository.NotificationDedupeKey("EBILL_SMS", order.OrderID, normPhone)

	claimRef, claimed, err := s.orderRepo.ClaimNotification(ctx, order.OrderID, "EBILL_SMS", normPhone, body, hashVal, dedupeKey)
	if err != nil {
		return apperror.Internal("Failed to check notification status", err)
	}
	if !claimed {
		return apperror.BadRequest("eBill SMS has already been sent to this phone number for this order.")
	}

	if s.msg != nil {
		if sendErr := s.msg.SendSMS(ctx, normPhone, body); sendErr != nil {
			finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = s.orderRepo.FinalizeNotificationClaim(finalCtx, claimRef, "FAILED", "")
			finalCancel()
			return apperror.Internal("Failed to send eBill SMS", sendErr)
		}
	}
	finalCtx, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = s.orderRepo.FinalizeNotificationClaim(finalCtx, claimRef, "SENT", body)
	finalCancel()
	return nil
}

// ==================== POS Petty Cash ====================

func (s *POSService) ListPOSPettyCash(ctx context.Context, stockID string) (map[string]any, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	now := time.Now().In(colomboLoc)
	startOfMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, colomboLoc).UTC()
	list, total, err := s.orderRepo.ListPettyCashByStock(ctx, stockID, startOfMonth, 100)
	if err != nil {
		return nil, apperror.Internal("Failed to fetch petty cash entries", err)
	}
	return map[string]any{
		"dataList": list,
		"total":    total,
		"rowCount": total,
	}, nil
}

func (s *POSService) CreatePOSPettyCash(ctx context.Context, entry map[string]any, attachment *httputil.UploadedFile, actorRef string) (map[string]any, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	if attachment != nil && len(attachment.Data) > 0 {
		if s.r2 == nil {
			return nil, apperror.ServiceUnavailable("Storage client is not configured")
		}
		ct := strings.TrimSpace(attachment.ContentType)
		if ct == "" {
			ct = http.DetectContentType(attachment.Data)
		}
		key := fmt.Sprintf("petty-cash/%d-%s", time.Now().UTC().UnixMilli(), sanitizeFilename(attachment.Filename))
		url, err := s.r2.Upload(ctx, key, bytes.NewReader(attachment.Data), ct)
		if err != nil {
			return nil, apperror.Internal("Failed to upload petty cash attachment", err)
		}
		entry["attachment"] = url
	}
	entry["status"] = "PENDING"
	if actorRef != "" {
		entry["createdBy"] = actorRef
		entry["updatedBy"] = actorRef
	}
	created, err := s.orderRepo.CreatePettyCashEntry(ctx, entry)
	if err != nil {
		return nil, apperror.Internal("Failed to create petty cash entry", err)
	}
	return created, nil
}

func (s *POSService) GetPettyCashCategories(ctx context.Context, catType string) ([]domain.DropdownOption, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(catType) == "" {
		catType = "expense"
	}
	cats, err := s.orderRepo.ListExpenseCategoriesDropdown(ctx, catType)
	if err != nil {
		return nil, apperror.Internal("Failed to load petty cash categories", err)
	}
	return cats, nil
}
