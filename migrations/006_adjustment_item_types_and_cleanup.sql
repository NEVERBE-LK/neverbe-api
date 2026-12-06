-- 006_adjustment_item_types_and_cleanup.sql
-- 1. Add per-item adjustment type support to inventory_adjustment_items
-- 2. Drop unused legacy tables (reviews, sync_metadata)

ALTER TABLE `inventory_adjustment_items`
  ADD COLUMN `type` VARCHAR(24) NULL AFTER `adjustment_id`;

UPDATE `inventory_adjustment_items` iai
JOIN `inventory_adjustments` ia ON ia.id = iai.adjustment_id
SET iai.`type` = ia.`type`
WHERE iai.`type` IS NULL;

DROP TABLE IF EXISTS `reviews`;
DROP TABLE IF EXISTS `sync_metadata`;
