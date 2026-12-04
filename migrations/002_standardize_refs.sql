-- Migration 002: Standardize all entity `ref` identifiers to collision-free 8-character codes
-- and drop redundant document number columns (`po_number`, `grn_number`, `adjustment_number`).
-- Compatible with MySQL 8.4 and MariaDB 11.8.
--
-- Format:
--   3-char prefix (ITM, ADJ, GRN, INV, STK, SUP, BRD, CAT, SIZ, CMB, PRM, CPN, CPU, EXG, BNK, EXC, EXP, PAY, REV, SLD, SHP, SPM, NTF, ERN, OTP, CRT, USR):
--     id <= 99999   -> CONCAT(prefix, LPAD(id, 5, '0'))
--     id >= 100000  -> CONCAT(prefix, CONV(id - 100000 + 16796160, 10, 36))
--   2-char prefix (VA, PO, PM, SI):
--     id <= 999999  -> CONCAT(prefix, LPAD(id, 6, '0'))
--     id >= 1000000 -> CONCAT(prefix, CONV(id - 1000000 + 604661760, 10, 36))
--
-- Intentionally preserved unchanged:
--   - orders.ref
--   - payment_methods.payment_id (`pm-*` referenced by orders/order_payments/expenses.payment_method_ref)
--   - Semantic keys: roles.ref, app_settings.ref, mail_templates.ref, sms_templates.ref, sync_metadata.ref

SET NAMES utf8mb4;
SET FOREIGN_KEY_CHECKS = 0;

DROP TEMPORARY TABLE IF EXISTS tmp_ref_map;
CREATE TEMPORARY TABLE tmp_ref_map (
  tbl VARCHAR(40) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL,
  old_ref VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL,
  new_ref VARCHAR(16) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL,
  KEY idx_tmp_ref_tbl_old (tbl, old_ref)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 1. Build old_ref -> new_ref mapping from AUTO_INCREMENT `id`
INSERT INTO tmp_ref_map (tbl, old_ref, new_ref)
SELECT 'brands', ref, CONCAT('BRD', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM brands
UNION ALL
SELECT 'categories', ref, CONCAT('CAT', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM categories
UNION ALL
SELECT 'sizes', ref, CONCAT('SIZ', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM sizes
UNION ALL
SELECT 'stocks', ref, CONCAT('STK', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM stocks
UNION ALL
SELECT 'products', ref, CONCAT('ITM', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM products
UNION ALL
SELECT 'product_variants', ref, CONCAT('VA', IF(id <= 999999, LPAD(id, 6, '0'), CONV(id - 1000000 + 604661760, 10, 36))) FROM product_variants
UNION ALL
SELECT 'stock_inventory', ref, CONCAT('INV', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM stock_inventory
UNION ALL
SELECT 'suppliers', ref, CONCAT('SUP', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM suppliers
UNION ALL
SELECT 'purchase_orders', ref, CONCAT('PO', IF(id <= 999999, LPAD(id, 6, '0'), CONV(id - 1000000 + 604661760, 10, 36))) FROM purchase_orders
UNION ALL
SELECT 'grns', ref, CONCAT('GRN', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM grns
UNION ALL
SELECT 'inventory_adjustments', ref, CONCAT('ADJ', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM inventory_adjustments
UNION ALL
SELECT 'exchanges', ref, CONCAT('EXG', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM exchanges
UNION ALL
SELECT 'combo_products', ref, CONCAT('CMB', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM combo_products
UNION ALL
SELECT 'promotions', ref, CONCAT('PRM', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM promotions
UNION ALL
SELECT 'coupons', ref, CONCAT('CPN', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM coupons
UNION ALL
SELECT 'coupon_usage', ref, CONCAT('CPU', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM coupon_usage
UNION ALL
SELECT 'bank_accounts', ref, CONCAT('BNK', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM bank_accounts
UNION ALL
SELECT 'expense_categories', ref, CONCAT('EXC', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM expense_categories
UNION ALL
SELECT 'payment_methods', ref, CONCAT('PM', IF(id <= 999999, LPAD(id, 6, '0'), CONV(id - 1000000 + 604661760, 10, 36))) FROM payment_methods
UNION ALL
SELECT 'expenses', ref, CONCAT('EXP', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM expenses
UNION ALL
SELECT 'supplier_invoices', ref, CONCAT('SI', IF(id <= 999999, LPAD(id, 6, '0'), CONV(id - 1000000 + 604661760, 10, 36))) FROM supplier_invoices
UNION ALL
SELECT 'payment_records', ref, CONCAT('PAY', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM payment_records
UNION ALL
SELECT 'reviews', ref, CONCAT('REV', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM reviews
UNION ALL
SELECT 'sliders', ref, CONCAT('SLD', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM sliders
UNION ALL
SELECT 'shipping_rules', ref, CONCAT('SHP', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM shipping_rules
UNION ALL
SELECT 'spammers', ref, CONCAT('SPM', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM spammers
UNION ALL
SELECT 'notifications_sent', ref, CONCAT('NTF', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM notifications_sent
UNION ALL
SELECT 'erp_notifications', ref, CONCAT('ERN', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM erp_notifications
UNION ALL
SELECT 'otp_verifications', ref, CONCAT('OTP', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM otp_verifications
UNION ALL
SELECT 'pos_cart', ref, CONCAT('CRT', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM pos_cart
UNION ALL
SELECT 'users', ref, CONCAT('USR', IF(id <= 99999, LPAD(id, 5, '0'), CONV(id - 100000 + 16796160, 10, 36))) FROM users;

-- 2. Prepare temporary stored procedure for JSON array/object ref cascades (before START TRANSACTION)
DROP PROCEDURE IF EXISTS tmp_migrate_json_refs;
DELIMITER $$
CREATE PROCEDURE tmp_migrate_json_refs()
BEGIN
  DECLARE v_done INT DEFAULT 0;
  DECLARE v_tbl VARCHAR(40) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
  DECLARE v_old VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
  DECLARE v_new VARCHAR(16) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;

  DECLARE cur CURSOR FOR
    SELECT tbl, old_ref, new_ref
    FROM tmp_ref_map
    WHERE tbl IN ('products', 'product_variants', 'promotions', 'exchanges', 'users')
      AND old_ref COLLATE utf8mb4_bin <> new_ref COLLATE utf8mb4_bin;

  DECLARE CONTINUE HANDLER FOR NOT FOUND SET v_done = 1;

  OPEN cur;
  read_loop: LOOP
    FETCH cur INTO v_tbl, v_old, v_new;
    IF v_done = 1 THEN
      LEAVE read_loop;
    END IF;

    IF v_tbl = 'products' THEN
      UPDATE promotions
      SET
        conditions = IF(conditions IS NOT NULL, REPLACE(conditions, CONCAT('"', v_old, '"'), CONCAT('"', v_new, '"')), NULL),
        applicable_products = IF(applicable_products IS NOT NULL, REPLACE(applicable_products, CONCAT('"', v_old, '"'), CONCAT('"', v_new, '"')), NULL),
        excluded_products = IF(excluded_products IS NOT NULL, REPLACE(excluded_products, CONCAT('"', v_old, '"'), CONCAT('"', v_new, '"')), NULL)
      WHERE LOCATE(CONCAT('"', v_old, '"'), conditions) > 0
         OR LOCATE(CONCAT('"', v_old, '"'), applicable_products) > 0
         OR LOCATE(CONCAT('"', v_old, '"'), excluded_products) > 0;

      UPDATE coupons
      SET
        applicable_products = IF(applicable_products IS NOT NULL, REPLACE(applicable_products, CONCAT('"', v_old, '"'), CONCAT('"', v_new, '"')), NULL),
        excluded_products = IF(excluded_products IS NOT NULL, REPLACE(excluded_products, CONCAT('"', v_old, '"'), CONCAT('"', v_new, '"')), NULL)
      WHERE LOCATE(CONCAT('"', v_old, '"'), applicable_products) > 0
         OR LOCATE(CONCAT('"', v_old, '"'), excluded_products) > 0;

      UPDATE erp_notifications
      SET metadata = JSON_REPLACE(metadata, '$.productId', v_new)
      WHERE JSON_UNQUOTE(JSON_EXTRACT(metadata, '$.productId')) COLLATE utf8mb4_bin = v_old COLLATE utf8mb4_bin;

      UPDATE erp_notifications
      SET metadata = JSON_REPLACE(metadata, '$.sku', v_new)
      WHERE JSON_UNQUOTE(JSON_EXTRACT(metadata, '$.sku')) COLLATE utf8mb4_bin = v_old COLLATE utf8mb4_bin;

    ELSEIF v_tbl = 'product_variants' THEN
      UPDATE promotions
      SET
        conditions = IF(conditions IS NOT NULL, REPLACE(conditions, CONCAT('"', v_old, '"'), CONCAT('"', v_new, '"')), NULL),
        applicable_product_variants = IF(applicable_product_variants IS NOT NULL, REPLACE(applicable_product_variants, CONCAT('"', v_old, '"'), CONCAT('"', v_new, '"')), NULL)
      WHERE LOCATE(CONCAT('"', v_old, '"'), conditions) > 0
         OR LOCATE(CONCAT('"', v_old, '"'), applicable_product_variants) > 0;

      UPDATE coupons
      SET applicable_product_variants = REPLACE(applicable_product_variants, CONCAT('"', v_old, '"'), CONCAT('"', v_new, '"'))
      WHERE LOCATE(CONCAT('"', v_old, '"'), applicable_product_variants) > 0;

      UPDATE combo_items
      SET variant_refs = REPLACE(variant_refs, CONCAT('"', v_old, '"'), CONCAT('"', v_new, '"'))
      WHERE LOCATE(CONCAT('"', v_old, '"'), variant_refs) > 0;

    ELSEIF v_tbl = 'promotions' THEN
      UPDATE orders
      SET applied_promotion_refs = REPLACE(applied_promotion_refs, CONCAT('"', v_old, '"'), CONCAT('"', v_new, '"'))
      WHERE LOCATE(CONCAT('"', v_old, '"'), applied_promotion_refs) > 0;

    ELSEIF v_tbl = 'exchanges' THEN
      UPDATE orders
      SET exchange_refs = REPLACE(exchange_refs, CONCAT('"', v_old, '"'), CONCAT('"', v_new, '"'))
      WHERE LOCATE(CONCAT('"', v_old, '"'), exchange_refs) > 0;

    ELSEIF v_tbl = 'users' THEN
      UPDATE coupons
      SET restricted_to_users = REPLACE(restricted_to_users, CONCAT('"', v_old, '"'), CONCAT('"', v_new, '"'))
      WHERE LOCATE(CONCAT('"', v_old, '"'), restricted_to_users) > 0;
    END IF;
  END LOOP;
  CLOSE cur;
END$$
DELIMITER ;

-- 3. Atomically cascade new_ref into all child reference columns and update primary refs
START TRANSACTION;

-- Child cascades: stocks
UPDATE orders t INNER JOIN tmp_ref_map m ON t.stock_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'stocks' SET t.stock_ref = m.new_ref;
UPDATE purchase_orders t INNER JOIN tmp_ref_map m ON t.stock_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'stocks' SET t.stock_ref = m.new_ref;
UPDATE grn_items t INNER JOIN tmp_ref_map m ON t.stock_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'stocks' SET t.stock_ref = m.new_ref;
UPDATE inventory_adjustment_items t INNER JOIN tmp_ref_map m ON t.stock_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'stocks' SET t.stock_ref = m.new_ref;
UPDATE inventory_adjustment_items t INNER JOIN tmp_ref_map m ON t.destination_stock_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'stocks' SET t.destination_stock_ref = m.new_ref;
UPDATE exchanges t INNER JOIN tmp_ref_map m ON t.stock_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'stocks' SET t.stock_ref = m.new_ref;
UPDATE exchange_items t INNER JOIN tmp_ref_map m ON t.stock_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'stocks' SET t.stock_ref = m.new_ref;
UPDATE expenses t INNER JOIN tmp_ref_map m ON t.stock_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'stocks' SET t.stock_ref = m.new_ref;

UPDATE app_settings s
INNER JOIN tmp_ref_map d
  ON JSON_UNQUOTE(JSON_EXTRACT(s.payload, '$.defaultStockId')) COLLATE utf8mb4_bin = d.old_ref COLLATE utf8mb4_bin
 AND d.tbl = 'stocks'
SET s.payload = JSON_SET(s.payload, '$.defaultStockId', d.new_ref)
WHERE s.ref = 'erp_settings';

UPDATE app_settings s
INNER JOIN tmp_ref_map o
  ON JSON_UNQUOTE(JSON_EXTRACT(s.payload, '$.onlineStockId')) COLLATE utf8mb4_bin = o.old_ref COLLATE utf8mb4_bin
 AND o.tbl = 'stocks'
SET s.payload = JSON_SET(s.payload, '$.onlineStockId', o.new_ref)
WHERE s.ref = 'erp_settings';

-- Child cascades: products
UPDATE reviews t INNER JOIN tmp_ref_map m ON t.product_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'products' SET t.product_ref = m.new_ref;
UPDATE purchase_order_items t INNER JOIN tmp_ref_map m ON t.product_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'products' SET t.product_ref = m.new_ref;
UPDATE grn_items t INNER JOIN tmp_ref_map m ON t.product_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'products' SET t.product_ref = m.new_ref;
UPDATE inventory_adjustment_items t INNER JOIN tmp_ref_map m ON t.product_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'products' SET t.product_ref = m.new_ref;
UPDATE order_items t INNER JOIN tmp_ref_map m ON t.item_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'products' SET t.item_ref = m.new_ref;
UPDATE exchange_items t INNER JOIN tmp_ref_map m ON t.item_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'products' SET t.item_ref = m.new_ref;
UPDATE pos_cart t INNER JOIN tmp_ref_map m ON t.item_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'products' SET t.item_ref = m.new_ref;

-- Child cascades: product_variants
UPDATE stock_inventory t INNER JOIN tmp_ref_map m ON t.variant_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'product_variants' SET t.variant_ref = m.new_ref;
UPDATE purchase_order_items t INNER JOIN tmp_ref_map m ON t.variant_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'product_variants' SET t.variant_ref = m.new_ref;
UPDATE grn_items t INNER JOIN tmp_ref_map m ON t.variant_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'product_variants' SET t.variant_ref = m.new_ref;
UPDATE inventory_adjustment_items t INNER JOIN tmp_ref_map m ON t.variant_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'product_variants' SET t.variant_ref = m.new_ref;
UPDATE order_items t INNER JOIN tmp_ref_map m ON t.variant_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'product_variants' SET t.variant_ref = m.new_ref;
UPDATE exchange_items t INNER JOIN tmp_ref_map m ON t.variant_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'product_variants' SET t.variant_ref = m.new_ref;
UPDATE pos_cart t INNER JOIN tmp_ref_map m ON t.variant_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'product_variants' SET t.variant_ref = m.new_ref;

-- Child cascades: suppliers, purchase_orders, supplier_invoices
UPDATE purchase_orders t INNER JOIN tmp_ref_map m ON t.supplier_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'suppliers' SET t.supplier_ref = m.new_ref;
UPDATE grns t INNER JOIN tmp_ref_map m ON t.supplier_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'suppliers' SET t.supplier_ref = m.new_ref;
UPDATE supplier_invoices t INNER JOIN tmp_ref_map m ON t.supplier_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'suppliers' SET t.supplier_ref = m.new_ref;

UPDATE grns t INNER JOIN tmp_ref_map m ON t.purchase_order_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'purchase_orders' SET t.purchase_order_ref = m.new_ref;
UPDATE supplier_invoices t INNER JOIN tmp_ref_map m ON t.purchase_order_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'purchase_orders' SET t.purchase_order_ref = m.new_ref;
UPDATE payment_records t INNER JOIN tmp_ref_map m ON t.related_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'purchase_orders' SET t.related_ref = m.new_ref WHERE t.related_collection = 'purchase_orders';
UPDATE payment_records t INNER JOIN tmp_ref_map m ON t.related_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'supplier_invoices' SET t.related_ref = m.new_ref WHERE t.related_collection = 'supplier_invoices';

-- Child cascades: finance, promotions, coupons, combos
UPDATE expenses t INNER JOIN tmp_ref_map m ON t.bank_account_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'bank_accounts' SET t.bank_account_ref = m.new_ref;
UPDATE payment_records t INNER JOIN tmp_ref_map m ON t.bank_account_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'bank_accounts' SET t.bank_account_ref = m.new_ref;
UPDATE expenses t INNER JOIN tmp_ref_map m ON t.category_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'expense_categories' SET t.category_ref = m.new_ref;
UPDATE expenses t INNER JOIN tmp_ref_map m ON t.sub_category_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'expense_categories' SET t.sub_category_ref = m.new_ref;

UPDATE orders t INNER JOIN tmp_ref_map m ON t.applied_promotion_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'promotions' SET t.applied_promotion_ref = m.new_ref;
UPDATE orders t INNER JOIN tmp_ref_map m ON t.applied_coupon_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'coupons' SET t.applied_coupon_ref = m.new_ref;
UPDATE order_items t INNER JOIN tmp_ref_map m ON t.combo_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'combo_products' SET t.combo_ref = m.new_ref;

-- Child cascades: users
UPDATE orders t INNER JOIN tmp_ref_map m ON t.user_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.user_ref = m.new_ref;
UPDATE orders t INNER JOIN tmp_ref_map m ON t.customer_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.customer_ref = m.new_ref;
UPDATE reviews t INNER JOIN tmp_ref_map m ON t.user_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.user_ref = m.new_ref;
UPDATE coupon_usage t INNER JOIN tmp_ref_map m ON t.user_ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.user_ref = m.new_ref;
UPDATE purchase_orders t INNER JOIN tmp_ref_map m ON t.created_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.created_by = m.new_ref;
UPDATE purchase_orders t INNER JOIN tmp_ref_map m ON t.approved_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.approved_by = m.new_ref;
UPDATE purchase_orders t INNER JOIN tmp_ref_map m ON t.rejected_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.rejected_by = m.new_ref;
UPDATE grns t INNER JOIN tmp_ref_map m ON t.received_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.received_by = m.new_ref;
UPDATE grns t INNER JOIN tmp_ref_map m ON t.approved_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.approved_by = m.new_ref;
UPDATE grns t INNER JOIN tmp_ref_map m ON t.rejected_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.rejected_by = m.new_ref;
UPDATE inventory_adjustments t INNER JOIN tmp_ref_map m ON t.adjusted_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.adjusted_by = m.new_ref;
UPDATE inventory_adjustments t INNER JOIN tmp_ref_map m ON t.approved_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.approved_by = m.new_ref;
UPDATE inventory_adjustments t INNER JOIN tmp_ref_map m ON t.rejected_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.rejected_by = m.new_ref;
UPDATE exchanges t INNER JOIN tmp_ref_map m ON t.processed_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.processed_by = m.new_ref;
UPDATE expenses t INNER JOIN tmp_ref_map m ON t.created_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.created_by = m.new_ref;
UPDATE expenses t INNER JOIN tmp_ref_map m ON t.updated_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.updated_by = m.new_ref;
UPDATE expenses t INNER JOIN tmp_ref_map m ON t.reviewed_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.reviewed_by = m.new_ref;
UPDATE supplier_invoices t INNER JOIN tmp_ref_map m ON t.created_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.created_by = m.new_ref;
UPDATE payment_records t INNER JOIN tmp_ref_map m ON t.created_by COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.created_by = m.new_ref;

-- Child cascades: JSON fields & arrays
CALL tmp_migrate_json_refs();

-- Update primary `ref` columns
UPDATE brands t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'brands' SET t.ref = m.new_ref;
UPDATE categories t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'categories' SET t.ref = m.new_ref;
UPDATE sizes t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'sizes' SET t.ref = m.new_ref;
UPDATE stocks t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'stocks' SET t.ref = m.new_ref;
UPDATE products t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'products' SET t.ref = m.new_ref;
UPDATE product_variants t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'product_variants' SET t.ref = m.new_ref;
UPDATE stock_inventory t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'stock_inventory' SET t.ref = m.new_ref;
UPDATE suppliers t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'suppliers' SET t.ref = m.new_ref;
UPDATE purchase_orders t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'purchase_orders' SET t.ref = m.new_ref;
UPDATE grns t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'grns' SET t.ref = m.new_ref;
UPDATE inventory_adjustments t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'inventory_adjustments' SET t.ref = m.new_ref;
UPDATE exchanges t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'exchanges' SET t.ref = m.new_ref;
UPDATE combo_products t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'combo_products' SET t.ref = m.new_ref;
UPDATE promotions t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'promotions' SET t.ref = m.new_ref;
UPDATE coupons t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'coupons' SET t.ref = m.new_ref;
UPDATE coupon_usage t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'coupon_usage' SET t.ref = m.new_ref;
UPDATE bank_accounts t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'bank_accounts' SET t.ref = m.new_ref;
UPDATE expense_categories t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'expense_categories' SET t.ref = m.new_ref;
UPDATE payment_methods t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'payment_methods' SET t.ref = m.new_ref;
UPDATE expenses t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'expenses' SET t.ref = m.new_ref;
UPDATE supplier_invoices t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'supplier_invoices' SET t.ref = m.new_ref;
UPDATE payment_records t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'payment_records' SET t.ref = m.new_ref;
UPDATE reviews t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'reviews' SET t.ref = m.new_ref;
UPDATE sliders t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'sliders' SET t.ref = m.new_ref;
UPDATE shipping_rules t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'shipping_rules' SET t.ref = m.new_ref;
UPDATE spammers t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'spammers' SET t.ref = m.new_ref;
UPDATE notifications_sent t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'notifications_sent' SET t.ref = m.new_ref;
UPDATE erp_notifications t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'erp_notifications' SET t.ref = m.new_ref;
UPDATE otp_verifications t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'otp_verifications' SET t.ref = m.new_ref;
UPDATE pos_cart t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'pos_cart' SET t.ref = m.new_ref;
UPDATE users t INNER JOIN tmp_ref_map m ON t.ref COLLATE utf8mb4_bin = m.old_ref COLLATE utf8mb4_bin AND m.tbl = 'users' SET t.ref = m.new_ref;

COMMIT;

DROP PROCEDURE IF EXISTS tmp_migrate_json_refs;
DROP TEMPORARY TABLE IF EXISTS tmp_ref_map;

-- 4. Drop redundant document number columns
ALTER TABLE purchase_orders
  DROP INDEX uq_purchase_orders_po_number,
  DROP COLUMN po_number;

ALTER TABLE grns
  DROP INDEX uq_grns_number,
  DROP COLUMN grn_number,
  DROP COLUMN po_number;

ALTER TABLE inventory_adjustments
  DROP INDEX uq_inv_adj_number,
  DROP COLUMN adjustment_number;

SET FOREIGN_KEY_CHECKS = 1;
