package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"server/internal/apperror"
	"server/internal/auth"
	"server/internal/domain"
	"server/internal/repository"
)

// InventoryService handles ERP inventory, suppliers, POs, GRNs, and adjustments.
type InventoryService struct {
	repo *repository.InventoryRepository
}

// NewInventoryService creates an InventoryService.
func NewInventoryService(repo *repository.InventoryRepository) *InventoryService {
	return &InventoryService{repo: repo}
}

func (s *InventoryService) requireRepo() error {
	if s.repo == nil {
		return apperror.ServiceUnavailable("Database not configured")
	}
	return nil
}

// ==================== Stock Inventory ====================

func (s *InventoryService) ListInventory(ctx context.Context, page, size int, productID, variantID, variantSize, stockID string) (domain.ListResult[domain.InventoryItem], error) {
	if err := s.requireRepo(); err != nil {
		return domain.ListResult[domain.InventoryItem]{}, err
	}
	list, total, err := s.repo.ListInventory(ctx, page, size, productID, variantID, variantSize, stockID)
	if err != nil {
		return domain.ListResult[domain.InventoryItem]{}, apperror.Internal("Failed to load inventory", err)
	}
	return domain.ListResult[domain.InventoryItem]{DataList: list, RowCount: total, Total: total}, nil
}

func (s *InventoryService) CheckQuantity(ctx context.Context, productID, variantID, size, stockID string) (map[string]any, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	item, err := s.repo.FindInventoryBySpecs(ctx, productID, variantID, size, stockID)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]any{"id": nil, "quantity": 0}, nil
	}
	if err != nil {
		return nil, apperror.Internal("Failed to check inventory quantity", err)
	}
	return map[string]any{
		"id":        item.ID,
		"productId": item.ProductID,
		"variantId": item.VariantID,
		"size":      item.Size,
		"stockId":   item.StockID,
		"quantity":  item.Quantity,
	}, nil
}

func (s *InventoryService) AddInventory(ctx context.Context, productID, variantID, size, stockID string, qty int) (*domain.InventoryItem, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if qty < 0 {
		return nil, apperror.BadRequest("Quantity cannot be negative.")
	}
	item, err := s.repo.SetInventoryQuantity(ctx, productID, variantID, size, stockID, qty)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Product or stock location not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to save inventory item", err)
	}
	return item, nil
}

func (s *InventoryService) AddBulkInventory(ctx context.Context, productID, variantID, stockID string, entries []struct {
	Size     string `json:"size"`
	Quantity int    `json:"quantity"`
}) map[string]any {
	res := map[string]any{"success": 0, "failed": 0, "errors": []string{}}
	if s.repo == nil {
		return res
	}
	var okCount, failCount int
	var errs []string
	for _, e := range entries {
		if e.Quantity < 0 {
			continue
		}
		if _, err := s.repo.SetInventoryQuantity(ctx, productID, variantID, e.Size, stockID, e.Quantity); err != nil {
			failCount++
			errs = append(errs, fmt.Sprintf("Size %s: %v", e.Size, err))
		} else {
			okCount++
		}
	}
	res["success"] = okCount
	res["failed"] = failCount
	res["errors"] = errs
	return res
}

func (s *InventoryService) UpdateInventoryQuantity(ctx context.Context, invRef string, qty int) (*domain.InventoryItem, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if qty < 0 {
		return nil, apperror.BadRequest("Quantity cannot be negative.")
	}
	item, err := s.repo.UpdateInventoryByRef(ctx, invRef, qty)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound(fmt.Sprintf("Inventory item with ID %s not found.", invRef))
	}
	if err != nil {
		return nil, apperror.Internal("Failed to update inventory quantity", err)
	}
	return item, nil
}

// ==================== Suppliers ====================

func (s *InventoryService) ListSuppliers(ctx context.Context, status, search string) ([]domain.Supplier, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListSuppliers(ctx, status, search)
	if err != nil {
		return nil, apperror.Internal("Failed to load suppliers", err)
	}
	return list, nil
}

func (s *InventoryService) GetSuppliersDropdown(ctx context.Context) ([]domain.DropdownOption, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.FindSupplierDropdown(ctx)
	if err != nil {
		return nil, apperror.Internal("Failed to load suppliers dropdown", err)
	}
	return list, nil
}

func (s *InventoryService) GetSupplier(ctx context.Context, ref string) (*domain.Supplier, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	sup, err := s.repo.FindSupplierByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound("Supplier not found")
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load supplier", err)
	}
	return sup, nil
}

func (s *InventoryService) CreateSupplier(ctx context.Context, input domain.Supplier) (*domain.Supplier, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Name) == "" {
		return nil, apperror.BadRequest("Supplier name is required")
	}
	input.ID = auth.NewRef("sup-", 8, false)
	created, err := s.repo.CreateSupplier(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to create supplier", err)
	}
	return created, nil
}

func (s *InventoryService) UpdateSupplier(ctx context.Context, ref string, patch map[string]any) (*domain.Supplier, error) {
	existing, err := s.GetSupplier(ctx, ref)
	if err != nil {
		return nil, err
	}
	updated := *existing
	if v, ok := patch["name"].(string); ok && strings.TrimSpace(v) != "" {
		updated.Name = strings.TrimSpace(v)
	}
	if v, ok := patch["contactPerson"].(string); ok {
		updated.ContactPerson = v
	}
	if v, ok := patch["email"].(string); ok {
		updated.Email = v
	}
	if v, ok := patch["phone"].(string); ok {
		updated.Phone = v
	}
	if v, ok := patch["address"].(string); ok {
		updated.Address = v
	}
	if v, ok := patch["city"].(string); ok {
		updated.City = v
	}
	if v, ok := patch["paymentTerms"].(string); ok {
		updated.PaymentTerms = v
	}
	if v, ok := patch["notes"].(string); ok {
		updated.Notes = v
	}
	if v, ok := patch["status"].(bool); ok {
		updated.Status = v
	}
	saved, err := s.repo.UpdateSupplier(ctx, ref, updated)
	if err != nil {
		return nil, apperror.Internal("Failed to update supplier", err)
	}
	return saved, nil
}

func (s *InventoryService) DeleteSupplier(ctx context.Context, ref string) error {
	if _, err := s.GetSupplier(ctx, ref); err != nil {
		return err
	}
	if err := s.repo.SoftDeleteSupplier(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete supplier", err)
	}
	return nil
}

// ==================== Purchase Orders ====================

func (s *InventoryService) ListPurchaseOrders(ctx context.Context, status, supplierID string, pendingOnly bool) ([]domain.PurchaseOrder, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	if pendingOnly {
		status = "APPROVED"
	}
	list, err := s.repo.ListPurchaseOrders(ctx, status, supplierID)
	if err != nil {
		return nil, apperror.Internal("Failed to load purchase orders", err)
	}
	return list, nil
}

func (s *InventoryService) GetPurchaseOrder(ctx context.Context, ref string) (*domain.PurchaseOrder, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	po, err := s.repo.FindPurchaseOrderByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound(fmt.Sprintf("Purchase Order with ID %s not found", ref))
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load purchase order", err)
	}
	return po, nil
}

func (s *InventoryService) CreatePurchaseOrder(ctx context.Context, input domain.PurchaseOrder, actorRef, actorName string) (*domain.PurchaseOrder, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	prefix := fmt.Sprintf("PO-%s", time.Now().UTC().Format("200601"))
	seq := 1
	if last, err := s.repo.FindLastPONumber(ctx, prefix); err == nil && last != "" {
		parts := strings.Split(last, "-")
		if len(parts) > 0 {
			var lastSeq int
			_, _ = fmt.Sscanf(parts[len(parts)-1], "%d", &lastSeq)
			seq = lastSeq + 1
		}
	}
	total := 0.0
	for i := range input.Items {
		input.Items[i].ReceivedQuantity = 0
		total += input.Items[i].TotalCost
	}
	input.ID = auth.NewRef("po-", 8, false)
	input.PONumber = fmt.Sprintf("%s-%04d", prefix, seq)
	input.TotalAmount = total
	if input.Status == "" {
		input.Status = "DRAFT"
	}
	if input.CreatedBy == "" {
		input.CreatedBy = actorRef
	}
	if input.CreatedByName == "" {
		input.CreatedByName = actorName
	}

	created, err := s.repo.CreatePurchaseOrder(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to create purchase order", err)
	}
	return created, nil
}

func (s *InventoryService) UpdatePurchaseOrder(ctx context.Context, ref string, input domain.PurchaseOrder, actorRef, actorName string) (*domain.PurchaseOrder, error) {
	existing, err := s.GetPurchaseOrder(ctx, ref)
	if err != nil {
		return nil, err
	}
	updated := *existing
	if input.SupplierID != "" {
		updated.SupplierID = input.SupplierID
	}
	if input.SupplierName != "" {
		updated.SupplierName = input.SupplierName
	}
	if input.StockID != "" {
		updated.StockID = input.StockID
	}
	if input.StockName != "" {
		updated.StockName = input.StockName
	}
	if input.Status != "" {
		updated.Status = input.Status
	}
	if input.Notes != "" {
		updated.Notes = input.Notes
	}
	if input.ExpectedDate != "" {
		updated.ExpectedDate = input.ExpectedDate
	}
	if input.Items != nil {
		updated.Items = input.Items
		total := 0.0
		for _, it := range updated.Items {
			total += it.TotalCost
		}
		updated.TotalAmount = total
	}
	saved, err := s.repo.UpdatePurchaseOrder(ctx, ref, updated, actorRef, actorName)
	if err != nil {
		return nil, apperror.Internal("Failed to update purchase order", err)
	}
	return saved, nil
}

func (s *InventoryService) DeletePurchaseOrder(ctx context.Context, ref string) error {
	po, err := s.GetPurchaseOrder(ctx, ref)
	if err != nil {
		return err
	}
	if po.Status != "DRAFT" {
		return apperror.BadRequest("Only draft POs can be deleted")
	}
	if err := s.repo.DeletePurchaseOrder(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete purchase order", err)
	}
	return nil
}

// ==================== GRNs ====================

func (s *InventoryService) ListGRNs(ctx context.Context, poID, status string) ([]domain.GRN, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	list, err := s.repo.ListGRNs(ctx, poID, status)
	if err != nil {
		return nil, apperror.Internal("Failed to load GRNs", err)
	}
	return list, nil
}

func (s *InventoryService) GetGRN(ctx context.Context, ref string) (*domain.GRN, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	g, err := s.repo.FindGRNByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound(fmt.Sprintf("GRN with ID %s not found", ref))
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load GRN", err)
	}
	return g, nil
}

func (s *InventoryService) CreateGRN(ctx context.Context, input domain.GRN, actorRef, actorName string) (*domain.GRN, error) {
	if _, err := s.GetPurchaseOrder(ctx, input.PurchaseOrderID); err != nil {
		return nil, err
	}
	prefix := fmt.Sprintf("GRN-%s", time.Now().UTC().Format("200601"))
	seq := 1
	if last, err := s.repo.FindLastGRNNumber(ctx, prefix); err == nil && last != "" {
		parts := strings.Split(last, "-")
		if len(parts) > 0 {
			var lastSeq int
			_, _ = fmt.Sscanf(parts[len(parts)-1], "%d", &lastSeq)
			seq = lastSeq + 1
		}
	}
	total := 0.0
	for _, it := range input.Items {
		total += it.TotalCost
	}
	input.ID = auth.NewRef("grn-", 8, false)
	input.GRNNumber = fmt.Sprintf("%s-%04d", prefix, seq)
	input.TotalAmount = total
	if input.Status == "" {
		input.Status = "DRAFT"
	}
	approveNow := strings.EqualFold(input.Status, "APPROVED")
	created, err := s.repo.CreateGRN(ctx, input, approveNow, actorRef, actorName)
	if err != nil {
		return nil, apperror.Internal("Failed to create GRN", err)
	}
	return created, nil
}

func (s *InventoryService) UpdateGRNStatus(ctx context.Context, ref, status, actorRef, actorName string) (*domain.GRN, error) {
	existing, err := s.GetGRN(ctx, ref)
	if err != nil {
		return nil, err
	}
	if existing.Status == "REJECTED" {
		return nil, apperror.BadRequest("Cannot update status of a REJECTED GRN")
	}
	updated, err := s.repo.UpdateGRNStatus(ctx, ref, status, actorRef, actorName)
	if err != nil {
		return nil, apperror.Internal("Failed to update GRN status", err)
	}
	return updated, nil
}

// ==================== Inventory Adjustments ====================

func (s *InventoryService) ListAdjustments(ctx context.Context, page, size int, search, adjType, status string) (domain.ListResult[domain.InventoryAdjustment], error) {
	if err := s.requireRepo(); err != nil {
		return domain.ListResult[domain.InventoryAdjustment]{}, err
	}
	list, total, err := s.repo.ListAdjustments(ctx, page, size, search, adjType, status)
	if err != nil {
		return domain.ListResult[domain.InventoryAdjustment]{}, apperror.Internal("Failed to load adjustments", err)
	}
	return domain.ListResult[domain.InventoryAdjustment]{DataList: list, RowCount: total, Total: total}, nil
}

func (s *InventoryService) GetAdjustment(ctx context.Context, ref string) (*domain.InventoryAdjustment, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	a, err := s.repo.FindAdjustmentByRef(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound(fmt.Sprintf("Adjustment with ID %s not found", ref))
	}
	if err != nil {
		return nil, apperror.Internal("Failed to load adjustment", err)
	}
	return a, nil
}

func (s *InventoryService) CreateAdjustment(ctx context.Context, input domain.InventoryAdjustment, userRef, userName string) (*domain.InventoryAdjustment, error) {
	if err := s.requireRepo(); err != nil {
		return nil, err
	}
	prefix := fmt.Sprintf("ADJ-%s", time.Now().UTC().Format("200601"))
	seq := 1
	if last, err := s.repo.FindLastAdjustmentNumber(ctx, prefix); err == nil && last != "" {
		parts := strings.Split(last, "-")
		if len(parts) > 0 {
			var lastSeq int
			_, _ = fmt.Sscanf(parts[len(parts)-1], "%d", &lastSeq)
			seq = lastSeq + 1
		}
	}
	input.ID = auth.NewRef("adj-", 8, false)
	input.AdjustmentNumber = fmt.Sprintf("%s-%04d", prefix, seq)
	if input.Status == "" {
		input.Status = "DRAFT"
	}
	input.AdjustedBy = userRef
	input.AdjustedByName = userName

	created, err := s.repo.CreateAdjustment(ctx, input)
	if err != nil {
		return nil, apperror.Internal("Failed to create adjustment", err)
	}
	return created, nil
}

func (s *InventoryService) UpdateAdjustmentStatus(ctx context.Context, ref, status, userRef, userName string) error {
	existing, err := s.GetAdjustment(ctx, ref)
	if err != nil {
		return err
	}
	if existing.Status == "COMPLETED" || existing.Status == "APPROVED" {
		return apperror.BadRequest("Cannot change status of an already approved/completed adjustment")
	}
	if err := s.repo.UpdateAdjustmentStatus(ctx, ref, status, userRef, userName); err != nil {
		return apperror.Internal("Failed to update adjustment status", err)
	}
	return nil
}

func (s *InventoryService) DeleteAdjustment(ctx context.Context, ref string) error {
	existing, err := s.GetAdjustment(ctx, ref)
	if err != nil {
		return err
	}
	if existing.Status == "APPROVED" || existing.Status == "COMPLETED" {
		return apperror.BadRequest("Cannot delete an approved or completed adjustment")
	}
	if err := s.repo.DeleteAdjustment(ctx, ref); err != nil {
		return apperror.Internal("Failed to delete adjustment", err)
	}
	return nil
}
