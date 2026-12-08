package repository

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
	"strings"
	"time"
)

// UpdateOrderCustomerTx enforces CanEditCustomer and updates customer & delivery instructions with audit logging.
func (r *OrderRepository) UpdateOrderCustomerTx(
	ctx context.Context,
	orderRef string,
	cust *domain.Customer,
	deliveryInstructions *string,
	actor domain.OrderActor,
) (*domain.Order, error) {
	now := time.Now().UTC()
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		var curStatus, curPayStatus, curSource string
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, status, payment_status, COALESCE(source_from,'Website')
			 FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(&internalID, &curStatus, &curPayStatus, &curSource); err != nil {
			return err
		}

		check := &domain.Order{OrderID: orderRef, Status: curStatus, PaymentStatus: curPayStatus, From: curSource}
		if err := domain.CanEditCustomer(check); err != nil {
			return err
		}

		if cust != nil {
			emailHash := auth.OrderEmailBlindIndex(cust.Email, r.encryptionKey)
			phoneHash := auth.OrderPhoneBlindIndex(cust.Phone, r.encryptionKey)
			shipPhoneHash := auth.OrderPhoneBlindIndex(cust.ShippingPhone, r.encryptionKey)
			if _, err := tx.ExecContext(
				ctx,
				`UPDATE orders SET
				    customer_name = COALESCE(NULLIF(?,''), customer_name),
				    customer_email = COALESCE(NULLIF(?,''), customer_email),
				    customer_phone = COALESCE(NULLIF(?,''), customer_phone),
				    customer_email_hash = COALESCE(NULLIF(?,''), customer_email_hash),
				    customer_phone_hash = COALESCE(NULLIF(?,''), customer_phone_hash),
				    customer_address = COALESCE(NULLIF(?,''), customer_address),
				    customer_city = COALESCE(NULLIF(?,''), customer_city),
				    customer_zip = COALESCE(NULLIF(?,''), customer_zip),
				    shipping_name = COALESCE(NULLIF(?,''), shipping_name),
				    shipping_phone = COALESCE(NULLIF(?,''), shipping_phone),
				    shipping_phone_hash = COALESCE(NULLIF(?,''), shipping_phone_hash),
				    shipping_address = COALESCE(NULLIF(?,''), shipping_address),
				    shipping_city = COALESCE(NULLIF(?,''), shipping_city),
				    shipping_zip = COALESCE(NULLIF(?,''), shipping_zip),
				    delivery_instructions = COALESCE(?, delivery_instructions),
				    updated_at = ?
				 WHERE id = ?`,
				cust.Name,
				auth.EncryptOrderText(cust.Email, r.encryptionKey, orderRef),
				auth.EncryptOrderText(cust.Phone, r.encryptionKey, orderRef),
				emailHash,
				phoneHash,
				auth.EncryptOrderText(cust.Address, r.encryptionKey, orderRef),
				cust.City, cust.Zip,
				cust.ShippingName,
				auth.EncryptOrderText(cust.ShippingPhone, r.encryptionKey, orderRef),
				shipPhoneHash,
				auth.EncryptOrderText(cust.ShippingAddress, r.encryptionKey, orderRef),
				cust.ShippingCity, cust.ShippingZip,
				deliveryInstructions, now, internalID,
			); err != nil {
				return err
			}
		} else if deliveryInstructions != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE orders SET delivery_instructions = ?, updated_at = ? WHERE id = ?`, *deliveryInstructions, now, internalID); err != nil {
				return err
			}
		}

		return appendOrderHistoryTx(
			ctx, tx, internalID, curStatus, curStatus, curPayStatus, "EDITED_CUSTOMER",
			actor, "", "Customer / shipping details updated prior to dispatch", nil, now,
		)
	})
	if err != nil {
		return nil, err
	}
	return r.FindOrderByRef(ctx, orderRef, false, "")
}

// UpdateOrderItemsTx enforces CanEditItems (pre-ship & unpaid Website orders only), adjusts stock by net delta,
// recalculates authoritative order totals, and records an EDITED_ITEMS audit entry.
func (r *OrderRepository) UpdateOrderItemsTx(
	ctx context.Context,
	orderRef string,
	items []domain.OrderItem,
	shippingFee *float64,
	orderDiscount *float64,
	actor domain.OrderActor,
) (*domain.Order, error) {
	now := time.Now().UTC()
	if len(items) == 0 {
		return nil, fmt.Errorf("order must contain at least one item")
	}

	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var internalID uint64
		var curStatus, curPayStatus, curSource, stockRef string
		var curShipping, curDiscount, curFee, curTotal float64
		var invoiceLocked bool
		if err := tx.QueryRowContext(
			ctx,
			`SELECT id, status, payment_status, COALESCE(source_from,'Website'), COALESCE(stock_ref,''),
			        shipping_fee, discount, fee, total, invoice_locked
			 FROM orders WHERE ref = ? FOR UPDATE`,
			orderRef,
		).Scan(&internalID, &curStatus, &curPayStatus, &curSource, &stockRef, &curShipping, &curDiscount, &curFee, &curTotal, &invoiceLocked); err != nil {
			return err
		}

		check := &domain.Order{
			OrderID:       orderRef,
			Status:        curStatus,
			PaymentStatus: curPayStatus,
			From:          curSource,
			InvoiceLocked: invoiceLocked,
		}
		if err := domain.CanEditItems(check); err != nil {
			return err
		}

		// Load old quantities for stock delta
		oldQty := map[string]int{}
		oldRows, err := tx.QueryContext(ctx, `SELECT item_ref, COALESCE(variant_ref,''), COALESCE(size,''), quantity FROM order_items WHERE order_id = ?`, internalID)
		if err != nil {
			return err
		}
		for oldRows.Next() {
			var iRef, vRef, sz string
			var q int
			if oldRows.Scan(&iRef, &vRef, &sz, &q) == nil {
				oldQty[orderItemKey(iRef, vRef, sz)] += q
			}
		}
		_ = oldRows.Close()

		newQty := map[string]int{}
		var itemsGross, itemDiscounts float64
		for idx := range items {
			it := &items[idx]
			if it.Quantity <= 0 {
				return fmt.Errorf("item quantity must be greater than 0")
			}
			if it.BuyingPrice == 0 && it.ItemID != "" {
				_ = tx.QueryRowContext(ctx, `SELECT buying_price FROM products WHERE ref = ? LIMIT 1`, it.ItemID).Scan(&it.BuyingPrice)
			}
			newQty[orderItemKey(it.ItemID, it.VariantID, it.Size)] += it.Quantity
			itemsGross += it.Price * float64(it.Quantity)
			itemDiscounts += it.Discount
		}

		if stockRef == "" {
			stockRef = r.LookupOnlineStockRef(ctx)
		}

		// Apply stock deltas atomically
		allKeys := map[string]struct{}{}
		for k := range oldQty {
			allKeys[k] = struct{}{}
		}
		for k := range newQty {
			allKeys[k] = struct{}{}
		}
		for k := range allKeys {
			delta := newQty[k] - oldQty[k]
			if delta == 0 {
				continue
			}
			parts := strings.Split(k, "::")
			if len(parts) != 3 {
				continue
			}
			if delta > 0 {
				if _, err := DeductStockTx(ctx, tx, parts[0], parts[1], parts[2], stockRef, delta); err != nil {
					return err
				}
			} else {
				if err := RestoreStockTx(ctx, tx, parts[0], parts[1], parts[2], stockRef, -delta, false); err != nil {
					return err
				}
			}
		}

		ship := curShipping
		if shippingFee != nil && *shippingFee >= 0 {
			ship = round2Money(*shippingFee)
		}
		disc := itemDiscounts
		if orderDiscount != nil && *orderDiscount >= 0 {
			disc = round2Money(*orderDiscount)
		} else if curDiscount > itemDiscounts {
			disc = curDiscount
		}
		// Authoritative total (never double-subtracting item discounts!)
		netItems := math.Max(0, itemsGross-disc)
		newTotal := round2Money(netItems + ship + curFee)

		if _, err := tx.ExecContext(ctx, `DELETE FROM order_items WHERE order_id = ?`, internalID); err != nil {
			return err
		}
		for _, it := range items {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO order_items (order_id, item_ref, variant_ref, name, variant_name, size, quantity, price, buying_price, discount, thumbnail, item_type, brand, category, weight, max_quantity, combo_ref, combo_name, is_combo_item)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				internalID, it.ItemID, emptyToNull(it.VariantID), emptyToNull(it.Name), emptyToNull(it.VariantName),
				emptyToNull(it.Size), it.Quantity, it.Price, it.BuyingPrice, it.Discount, emptyToNull(it.Thumbnail),
				emptyToNull(it.ItemType), emptyToNull(it.Brand), emptyToNull(it.Category), it.Weight, it.MaxQuantity,
				emptyToNull(it.ComboID), emptyToNull(it.ComboName), boolToTinyInt(it.IsComboItem),
			); err != nil {
				return err
			}
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE orders SET total = ?, net_total = ?, discount = ?, shipping_fee = ?, updated_at = ? WHERE id = ?`,
			newTotal, newTotal, round2Money(disc), ship, now, internalID,
		); err != nil {
			return err
		}

		return appendOrderHistoryTx(
			ctx, tx, internalID, curStatus, curStatus, curPayStatus, "EDITED_ITEMS",
			actor, "", fmt.Sprintf("Order items updated before dispatch (Total: %.2f -> %.2f)", curTotal, newTotal),
			map[string]any{"previousTotal": curTotal, "newTotal": newTotal, "itemCount": len(items)}, now,
		)
	})
	if err != nil {
		return nil, err
	}
	return r.FindOrderByRef(ctx, orderRef, false, "")
}
