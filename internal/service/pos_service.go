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
)

const posExchangeMaxWorkingDays = 14

var colomboLoc = time.FixedZone("Asia/Colombo", 5*3600+30*60)

// POSService encapsulates Point-of-Sale catalog, cart, order, exchange, e-bill SMS, and petty cash workflows.
type POSService struct {
	orderRepo    *repository.OrderRepository
	invRepo      *repository.InventoryRepository
	catalogRepo  *repository.CatalogRepository
	settingsRepo *repository.SettingsRepository
	msg          *MessagingService
	r2           *storage.R2Client
}

// NewPOSService creates a POSService instance.
func NewPOSService(
	orderRepo *repository.OrderRepository,
	invRepo *repository.InventoryRepository,
	catalogRepo *repository.CatalogRepository,
	settingsRepo *repository.SettingsRepository,
	msg *MessagingService,
	r2 *storage.R2Client,
) *POSService {
	return &POSService{
		orderRepo:    orderRepo,
		invRepo:      invRepo,
		catalogRepo:  catalogRepo,
		settingsRepo: settingsRepo,
		msg:          msg,
		r2:           r2,
	}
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

// ==================== POS Exchanges ====================

// ExchangeRequest mirrors the frontend POS exchange POST payload.
type ExchangeRequest struct {
	OriginalOrderID  string                `json:"originalOrderId"`
	StockID          string                `json:"stockId"`
	ReturnedItems    []domain.ExchangeItem `json:"returnedItems"`
	ReplacementItems []domain.ExchangeItem `json:"replacementItems"`
	PaymentMethod    string                `json:"paymentMethod"`
	PaymentReceived  float64               `json:"paymentReceived"`
	Notes            string                `json:"notes"`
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

	if !strings.EqualFold(order.From, "Store") {
		return map[string]any{
			"eligible": false,
			"order":    order,
			"reason":   "Only in-store POS orders are eligible for exchange",
		}, nil
	}
	if stockID != "" && order.StockID != "" && order.StockID != stockID {
		return map[string]any{
			"eligible": false,
			"order":    order,
			"reason":   "Order belongs to a different store location",
		}, nil
	}
	if strings.EqualFold(order.Status, "Cancelled") {
		return map[string]any{
			"eligible": false,
			"order":    order,
			"reason":   "Cancelled orders cannot be exchanged",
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
	if workingDays > posExchangeMaxWorkingDays {
		return map[string]any{
			"eligible":           false,
			"order":              order,
			"reason":             fmt.Sprintf("Exchange period has expired (%d working days since purchase; limit is %d working days)", workingDays, posExchangeMaxWorkingDays),
			"workingDaysElapsed": workingDays,
			"daysRemaining":      0,
		}, nil
	}

	existingExchanges, err := s.orderRepo.ListExchanges(ctx, "", order.OrderID, 50)
	if err != nil {
		return nil, apperror.Internal("Failed to check prior exchanges", err)
	}

	returnedCounts := make(map[string]int)
	for _, ex := range existingExchanges {
		if strings.EqualFold(ex.Status, "CANCELLED") {
			continue
		}
		for _, r := range ex.ReturnedItems {
			key := exchangeItemKey(r.ItemID, r.VariantID, r.Size)
			returnedCounts[key] += r.Quantity
		}
	}

	updatedOrder := *order
	availableItems := make([]domain.OrderItem, len(order.Items))
	anyExchangeable := false
	for i, it := range order.Items {
		copyItem := it
		alreadyReturned := returnedCounts[exchangeItemKey(it.ItemID, it.VariantID, it.Size)]
		availQty := it.Quantity - alreadyReturned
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

	if !anyExchangeable {
		return map[string]any{
			"eligible":           false,
			"order":              &updatedOrder,
			"reason":             "All items in this order have already been exchanged",
			"workingDaysElapsed": workingDays,
			"daysRemaining":      daysRemaining,
			"existingExchanges":  existingExchanges,
		}, nil
	}

	return map[string]any{
		"eligible":           true,
		"order":              &updatedOrder,
		"workingDaysElapsed": workingDays,
		"daysRemaining":      daysRemaining,
		"existingExchanges":  existingExchanges,
	}, nil
}

func (s *POSService) ProcessExchange(ctx context.Context, req ExchangeRequest, actorRef, actorName string) (*domain.ExchangeRecord, error) {
	if err := s.requireRepos(); err != nil {
		return nil, err
	}
	if len(req.ReturnedItems) == 0 {
		return nil, apperror.BadRequest("At least one returned item is required")
	}

	elig, err := s.CheckExchangeEligibility(ctx, req.OriginalOrderID, req.StockID)
	if err != nil {
		return nil, err
	}
	if ok, _ := elig["eligible"].(bool); !ok {
		reason, _ := elig["reason"].(string)
		if reason == "" {
			reason = "Order is not eligible for exchange"
		}
		return nil, apperror.BadRequest(reason)
	}

	order := elig["order"].(*domain.Order)
	maxByKey := make(map[string]int, len(order.Items))
	for _, it := range order.Items {
		maxByKey[exchangeItemKey(it.ItemID, it.VariantID, it.Size)] = it.MaxQuantity
	}

	var returnTotal float64
	requestedReturnQty := make(map[string]int)
	for idx := range req.ReturnedItems {
		ret := &req.ReturnedItems[idx]
		if ret.Quantity <= 0 {
			return nil, apperror.BadRequest("Returned quantity must be positive")
		}
		key := exchangeItemKey(ret.ItemID, ret.VariantID, ret.Size)
		requestedReturnQty[key] += ret.Quantity
		if requestedReturnQty[key] > maxByKey[key] {
			return nil, apperror.BadRequest(fmt.Sprintf("Returned quantity exceeds remaining exchangeable quantity for %s", ret.Name))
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
			return nil, apperror.BadRequest("Replacement quantity must be positive")
		}
		unitNet := rep.Price - rep.Discount
		if unitNet < 0 {
			unitNet = 0
		}
		replacementTotal += unitNet * float64(rep.Quantity)
	}

	priceDiff := math.Round((replacementTotal-returnTotal)*100) / 100
	var refundGiven, creditIssued float64
	if priceDiff < 0 {
		refundGiven = math.Abs(priceDiff)
		creditIssued = refundGiven
	}

	updatedOrderItems := make([]domain.OrderItem, 0, len(order.Items)+len(req.ReplacementItems))
	for _, orig := range order.Items {
		key := exchangeItemKey(orig.ItemID, orig.VariantID, orig.Size)
		retQty := requestedReturnQty[key]
		if retQty >= orig.Quantity {
			continue
		}
		if retQty > 0 {
			orig.Quantity -= retQty
		}
		updatedOrderItems = append(updatedOrderItems, orig)
	}
	for _, rep := range req.ReplacementItems {
		updatedOrderItems = append(updatedOrderItems, domain.OrderItem{
			ItemID:      rep.ItemID,
			VariantID:   rep.VariantID,
			Name:        rep.Name,
			VariantName: rep.VariantName,
			Size:        rep.Size,
			Quantity:    rep.Quantity,
			Price:       rep.Price,
			BuyingPrice: rep.BuyingPrice,
			Discount:    rep.Discount,
			Thumbnail:   rep.Thumbnail,
			ItemType:    rep.ItemType,
		})
	}

	newOrderTotal := order.Total + priceDiff
	if newOrderTotal < 0 {
		newOrderTotal = 0
	}

	rec := domain.ExchangeRecord{
		ID:               auth.NewRef("EXC-", 8, true),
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
		Status:           "COMPLETED",
		ProcessedBy:      actorRef,
		ProcessedByName:  actorName,
		Notes:            req.Notes,
	}

	saved, err := s.orderRepo.ProcessExchangeTx(ctx, order.OrderID, rec, updatedOrderItems, newOrderTotal)
	if err != nil {
		return nil, apperror.Internal("Failed to process exchange", err)
	}
	return saved, nil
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

	hashSum := sha256.Sum256([]byte(orderID + ":" + normPhone))
	hashVal := hex.EncodeToString(hashSum[:])
	already, err := s.orderRepo.HasSentNotification(ctx, orderID, hashVal, "EBILL_SMS")
	if err != nil {
		return apperror.Internal("Failed to check notification status", err)
	}
	if already {
		return apperror.BadRequest("Failed to send eBill SMS or rate limited.")
	}

	order, err := s.orderRepo.FindOrderByRef(ctx, orderID, false, "")
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound("Order not found")
	}
	if err != nil {
		return apperror.Internal("Failed to look up order for e-Bill", err)
	}

	webBase := "https://neverbe.lk"
	if s.msg != nil && s.msg.Config().WebBaseURL != "" {
		webBase = s.msg.Config().WebBaseURL
	}
	ebillURL := strings.TrimRight(webBase, "/") + "/ebill/" + order.OrderID

	body := fmt.Sprintf("NEVERBE e-Bill\nOrder #%s | Total: LKR %.2f\nView & download: %s", order.OrderID, order.Total, ebillURL)
	if s.settingsRepo != nil {
		var tpl *domain.SMSTemplate
		for _, ref := range []string{"EBILL_SENT", "pos_ebill", "ebill"} {
			if t, err := s.settingsRepo.GetSMSTemplate(ctx, ref); err == nil && t != nil {
				tpl = t
				break
			}
		}
		if rendered := RenderMultilingualSMS(tpl, map[string]string{
			"ebillUrl":  ebillURL,
			"orderId":   order.OrderID,
			"total":     fmt.Sprintf("%.2f", order.Total),
			"storeName": order.StoreName,
			"date":      order.CreatedAt,
		}); rendered != "" {
			body = rendered
		}
	}

	if s.msg != nil {
		if err := s.msg.SendSMS(ctx, normPhone, body); err != nil {
			_ = s.orderRepo.LogSentNotification(ctx, order.OrderID, "EBILL_SMS", normPhone, body, "FAILED", hashVal)
			return apperror.Internal("Failed to send eBill SMS", err)
		}
	}
	_ = s.orderRepo.LogSentNotification(ctx, order.OrderID, "EBILL_SMS", normPhone, body, "SENT", hashVal)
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
