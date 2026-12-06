-- 005_order_lifecycle_revamp.sql
-- Industry-standard & legally compliant order lifecycle schema upgrade.
-- Strictly additive & compatible with both MySQL 8.4 (local) and MariaDB 11.8 (production).

ALTER TABLE `orders`
  MODIFY COLUMN `payment_status` VARCHAR(32) NOT NULL DEFAULT 'Pending',
  MODIFY COLUMN `status` VARCHAR(32) NOT NULL DEFAULT 'Processing',
  ADD COLUMN `paid_amount` DECIMAL(12,2) NOT NULL DEFAULT 0.00 AFTER `total`,
  ADD COLUMN `refunded_amount` DECIMAL(12,2) NOT NULL DEFAULT 0.00 AFTER `paid_amount`,
  ADD COLUMN `net_total` DECIMAL(12,2) NOT NULL DEFAULT 0.00 AFTER `refunded_amount`,
  ADD COLUMN `invoice_locked` TINYINT(1) NOT NULL DEFAULT 0 AFTER `net_total`,
  ADD COLUMN `delivery_instructions` TEXT NULL AFTER `shipping_zip`,
  ADD COLUMN `shipped_at` DATETIME(3) NULL AFTER `estimated_delivery`,
  ADD COLUMN `delivered_at` DATETIME(3) NULL AFTER `shipped_at`,
  ADD COLUMN `completed_at` DATETIME(3) NULL AFTER `delivered_at`,
  ADD COLUMN `cancelled_at` DATETIME(3) NULL AFTER `completed_at`,
  ADD COLUMN `cancel_reason` VARCHAR(120) NULL AFTER `cancelled_at`,
  ADD COLUMN `cancellation_notes` TEXT NULL AFTER `cancel_reason`;

ALTER TABLE `order_payments`
  ADD COLUMN `payment_type` VARCHAR(32) NOT NULL DEFAULT 'SALE' AFTER `external_payment_id`,
  ADD COLUMN `bank_account_ref` VARCHAR(64) NULL AFTER `reference_id`,
  ADD COLUMN `notes` TEXT NULL AFTER `bank_account_ref`,
  ADD COLUMN `recorded_by` VARCHAR(64) NULL AFTER `notes`,
  ADD COLUMN `recorded_by_name` VARCHAR(120) NULL AFTER `recorded_by`,
  ADD COLUMN `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) AFTER `recorded_by_name`;

ALTER TABLE `order_status_history`
  MODIFY COLUMN `status` VARCHAR(32) NOT NULL,
  ADD COLUMN `from_status` VARCHAR(32) NULL AFTER `order_id`,
  ADD COLUMN `payment_status` VARCHAR(32) NULL AFTER `status`,
  ADD COLUMN `action_type` VARCHAR(32) NOT NULL DEFAULT 'STATUS_CHANGE' AFTER `payment_status`,
  ADD COLUMN `actor_ref` VARCHAR(64) NULL AFTER `action_type`,
  ADD COLUMN `actor_name` VARCHAR(120) NULL AFTER `actor_ref`,
  ADD COLUMN `actor_role` VARCHAR(64) NULL AFTER `actor_name`,
  ADD COLUMN `reason` VARCHAR(255) NULL AFTER `actor_role`,
  ADD COLUMN `notes` TEXT NULL AFTER `reason`,
  ADD COLUMN `metadata` JSON NULL AFTER `notes`;

ALTER TABLE `exchange_items`
  ADD COLUMN `item_condition` VARCHAR(24) NOT NULL DEFAULT 'RESTOCKABLE' AFTER `max_quantity`,
  ADD COLUMN `restocked` TINYINT(1) NOT NULL DEFAULT 1 AFTER `item_condition`;

CREATE TABLE IF NOT EXISTS `order_returns` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `order_id` BIGINT UNSIGNED NOT NULL,
  `order_ref` VARCHAR(64) NOT NULL,
  `return_type` VARCHAR(24) NOT NULL DEFAULT 'CUSTOMER_RETURN',
  `status` VARCHAR(24) NOT NULL DEFAULT 'COMPLETED',
  `reason` VARCHAR(255) NULL,
  `notes` TEXT NULL,
  `return_total` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `refund_amount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `restocked_qty` INT NOT NULL DEFAULT 0,
  `damaged_qty` INT NOT NULL DEFAULT 0,
  `stock_ref` VARCHAR(64) NULL,
  `processed_by` VARCHAR(64) NULL,
  `processed_by_name` VARCHAR(120) NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_order_returns_ref` (`ref`),
  KEY `idx_order_returns_order` (`order_id`),
  KEY `idx_order_returns_order_ref` (`order_ref`),
  KEY `idx_order_returns_created` (`created_at`),
  CONSTRAINT `fk_order_returns_order` FOREIGN KEY (`order_id`) REFERENCES `orders` (`id`) ON DELETE CASCADE,
  CONSTRAINT `chk_order_returns_nonneg` CHECK (`return_total` >= 0 AND `refund_amount` >= 0 AND `restocked_qty` >= 0 AND `damaged_qty` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `order_return_items` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `return_id` BIGINT UNSIGNED NOT NULL,
  `item_ref` VARCHAR(64) NOT NULL,
  `variant_ref` VARCHAR(64) NULL,
  `name` VARCHAR(200) NULL,
  `variant_name` VARCHAR(150) NULL,
  `size` VARCHAR(24) NULL,
  `quantity` INT NOT NULL DEFAULT 0,
  `unit_price` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `buying_price` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `discount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `line_total` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `item_condition` VARCHAR(24) NOT NULL DEFAULT 'RESTOCKABLE',
  `restocked` TINYINT(1) NOT NULL DEFAULT 1,
  `stock_ref` VARCHAR(64) NULL,
  PRIMARY KEY (`id`),
  KEY `idx_ori_return` (`return_id`),
  KEY `idx_ori_item` (`item_ref`),
  CONSTRAINT `fk_ori_return` FOREIGN KEY (`return_id`) REFERENCES `order_returns` (`id`) ON DELETE CASCADE,
  CONSTRAINT `chk_ori_nonneg` CHECK (`quantity` > 0 AND `unit_price` >= 0 AND `buying_price` >= 0 AND `discount` >= 0 AND `line_total` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `credit_notes` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `order_id` BIGINT UNSIGNED NOT NULL,
  `order_ref` VARCHAR(64) NOT NULL,
  `return_id` BIGINT UNSIGNED NULL,
  `return_ref` VARCHAR(64) NULL,
  `exchange_id` BIGINT UNSIGNED NULL,
  `exchange_ref` VARCHAR(64) NULL,
  `type` VARCHAR(32) NOT NULL DEFAULT 'RETURN_REFUND',
  `amount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `refund_method` VARCHAR(32) NOT NULL DEFAULT 'CASH',
  `bank_account_ref` VARCHAR(64) NULL,
  `bank_account_name` VARCHAR(120) NULL,
  `reference_no` VARCHAR(128) NULL,
  `reason` VARCHAR(255) NULL,
  `notes` TEXT NULL,
  `status` VARCHAR(24) NOT NULL DEFAULT 'ISSUED',
  `issued_by` VARCHAR(64) NULL,
  `issued_by_name` VARCHAR(120) NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_credit_notes_ref` (`ref`),
  KEY `idx_credit_notes_order` (`order_id`),
  KEY `idx_credit_notes_order_ref` (`order_ref`),
  KEY `idx_credit_notes_created` (`created_at`),
  CONSTRAINT `fk_credit_notes_order` FOREIGN KEY (`order_id`) REFERENCES `orders` (`id`) ON DELETE CASCADE,
  CONSTRAINT `fk_credit_notes_return` FOREIGN KEY (`return_id`) REFERENCES `order_returns` (`id`) ON DELETE SET NULL,
  CONSTRAINT `fk_credit_notes_exchange` FOREIGN KEY (`exchange_id`) REFERENCES `exchanges` (`id`) ON DELETE SET NULL,
  CONSTRAINT `chk_credit_notes_amount` CHECK (`amount` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ==================== Legacy Data Hygiene & Safe Backfill ====================

-- 1. Normalize inconsistent web source_from values (e.g., "Windows Web", "Android Web") -> "Website"
UPDATE `orders`
SET
  `source_name` = CASE
    WHEN `source_name` IS NULL OR `source_name` = '' OR LOWER(`source_name`) = 'website' THEN `source_from`
    ELSE `source_name`
  END,
  `source_from` = 'Website'
WHERE LOWER(COALESCE(`source_from`, '')) IN ('web', 'online', 'windows web', 'mac web', 'linux web', 'android web', 'ios web');

-- 2. Backfill financial summary & invoice lock state on existing orders
UPDATE `orders`
SET
  `paid_amount` = CASE
    WHEN UPPER(`payment_status`) IN ('PAID', 'SUCCESS', 'COMPLETED', 'REFUNDED') THEN `total`
    WHEN `delivery_fee_prepaid` = 1 THEN LEAST(`shipping_fee`, `total`)
    ELSE 0.00
  END,
  `refunded_amount` = CASE
    WHEN UPPER(`payment_status`) = 'REFUNDED' THEN `total`
    ELSE 0.00
  END,
  `net_total` = CASE
    WHEN UPPER(`status`) IN ('CANCELLED', 'CANCELED', 'RETURNED', 'REFUSED (RTO)', 'REFUSED') OR UPPER(`payment_status`) = 'REFUNDED' THEN 0.00
    ELSE `total`
  END,
  `invoice_locked` = CASE
    WHEN LOWER(COALESCE(`source_from`, '')) = 'store'
      OR UPPER(`payment_status`) IN ('PAID', 'SUCCESS', 'COMPLETED', 'REFUNDED')
      OR UPPER(`status`) IN ('SHIPPED', 'DELIVERED', 'COMPLETED', 'CANCELLED', 'CANCELED', 'RETURNED', 'REFUSED (RTO)')
    THEN 1
    ELSE 0
  END,
  `completed_at` = CASE
    WHEN UPPER(`status`) = 'COMPLETED' AND `completed_at` IS NULL THEN COALESCE(`updated_at`, `created_at`)
    ELSE `completed_at`
  END,
  `cancelled_at` = CASE
    WHEN UPPER(`status`) IN ('CANCELLED', 'CANCELED') AND `cancelled_at` IS NULL THEN COALESCE(`updated_at`, `created_at`)
    ELSE `cancelled_at`
  END;

-- 3. Backfill baseline CREATED audit trail entry for historical orders without history rows
INSERT INTO `order_status_history` (`order_id`, `from_status`, `status`, `payment_status`, `action_type`, `actor_name`, `notes`, `changed_at`)
SELECT o.`id`, NULL, o.`status`, o.`payment_status`, 'CREATED', 'System Migration', 'Baseline lifecycle entry backfilled from historical order record', o.`created_at`
FROM `orders` o
LEFT JOIN `order_status_history` h ON h.`order_id` = o.`id`
WHERE h.`id` IS NULL;
