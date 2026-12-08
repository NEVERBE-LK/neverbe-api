-- Add HMAC-SHA256 blind-index columns & indexes on orders for O(1) encrypted email/phone lookup.
-- Compatible with MySQL 8.4 and MariaDB 11.8 (cmd/server also invokes database.EnsureOrderBlindIndexes idempotently on boot).

ALTER TABLE `orders`
  ADD COLUMN `customer_email_hash` CHAR(64) NULL AFTER `customer_phone`,
  ADD COLUMN `customer_phone_hash` CHAR(64) NULL AFTER `customer_email_hash`,
  ADD COLUMN `shipping_phone_hash` CHAR(64) NULL AFTER `shipping_phone`;

CREATE INDEX `idx_orders_customer_email_hash` ON `orders` (`customer_email_hash`);
CREATE INDEX `idx_orders_customer_phone_hash` ON `orders` (`customer_phone_hash`);
CREATE INDEX `idx_orders_shipping_phone_hash` ON `orders` (`shipping_phone_hash`);
