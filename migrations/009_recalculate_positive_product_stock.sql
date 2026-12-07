-- 009_recalculate_positive_product_stock.sql
-- Recalculate products.total_stock and products.in_stock using positive sellable inventory
-- across active stock locations and active product variants so minus stock in one size
-- never cancels positive availability in another size.

UPDATE products p
SET p.total_stock = COALESCE((
        SELECT SUM(CASE WHEN si.quantity > 0 THEN si.quantity ELSE 0 END)
        FROM stock_inventory si
        INNER JOIN stocks s ON s.id = si.stock_id
        LEFT JOIN product_variants pv ON pv.product_id = si.product_id AND pv.ref = si.variant_ref
        WHERE si.product_id = p.id
          AND s.is_deleted = 0 AND s.status = 1
          AND (pv.id IS NULL OR (pv.is_deleted = 0 AND pv.status = 1))
    ), 0),
    p.in_stock = CASE WHEN EXISTS (
        SELECT 1
        FROM stock_inventory si
        INNER JOIN stocks s ON s.id = si.stock_id
        LEFT JOIN product_variants pv ON pv.product_id = si.product_id AND pv.ref = si.variant_ref
        WHERE si.product_id = p.id
          AND s.is_deleted = 0 AND s.status = 1
          AND (pv.id IS NULL OR (pv.is_deleted = 0 AND pv.status = 1))
          AND si.quantity > 0
    ) THEN 1 ELSE 0 END
WHERE p.is_deleted = 0;
