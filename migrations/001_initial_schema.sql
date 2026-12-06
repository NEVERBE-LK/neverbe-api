-- NEVERBE MySQL 8.4 / MariaDB 11.8 Schema (45 tables)
-- Standard: BIGINT UNSIGNED AUTO_INCREMENT `id` PK + UNIQUE `ref` on all entity tables
-- Stateful JWT sessions via `user_sessions`
-- Charset: utf8mb4 / utf8mb4_unicode_ci

SET NAMES utf8mb4;
SET FOREIGN_KEY_CHECKS = 0;

-- ============================================================
-- 1. AUTH, SESSIONS, STAFF & USERS (5 tables)
-- ============================================================

CREATE TABLE IF NOT EXISTS `roles` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(32) NOT NULL,
  `name` VARCHAR(80) NOT NULL,
  `description` VARCHAR(500) NULL,
  `permissions` JSON NOT NULL,
  `is_system` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_roles_ref` (`ref`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `users` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `username` VARCHAR(120) NOT NULL,
  `email` VARCHAR(255) NOT NULL,
  `phone_number` VARCHAR(32) NULL,
  `role_id` BIGINT UNSIGNED NOT NULL,
  `role_ref` VARCHAR(32) NOT NULL,
  `password_hash` VARCHAR(255) NULL,
  `photo_url` VARCHAR(512) NULL,
  `auth_provider` VARCHAR(32) NOT NULL DEFAULT 'password',
  `email_verified` TINYINT(1) NOT NULL DEFAULT 0,
  `status` TINYINT(1) NOT NULL DEFAULT 1,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `last_login_at` DATETIME(3) NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_users_ref` (`ref`),
  UNIQUE KEY `uq_users_email` (`email`),
  KEY `idx_users_role_status` (`role_id`, `status`, `is_deleted`),
  KEY `idx_users_role_ref` (`role_ref`),
  CONSTRAINT `fk_users_role` FOREIGN KEY (`role_id`) REFERENCES `roles` (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `user_sessions` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `jti` VARCHAR(64) NOT NULL,
  `user_id` BIGINT UNSIGNED NOT NULL,
  `user_agent` VARCHAR(255) NULL,
  `ip_address` VARCHAR(45) NULL,
  `expires_at` DATETIME(3) NOT NULL,
  `revoked_at` DATETIME(3) NULL,
  `last_used_at` DATETIME(3) NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_user_sessions_jti` (`jti`),
  KEY `idx_user_sessions_user_active` (`user_id`, `revoked_at`, `expires_at`),
  CONSTRAINT `fk_user_sessions_user` FOREIGN KEY (`user_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `otp_verifications` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `phone` VARCHAR(32) NOT NULL,
  `email` VARCHAR(255) NULL,
  `otp_hash` CHAR(64) NOT NULL,
  `purpose` VARCHAR(48) NOT NULL DEFAULT 'cod',
  `attempts` TINYINT UNSIGNED NOT NULL DEFAULT 0,
  `verified` TINYINT(1) NOT NULL DEFAULT 0,
  `verified_at` DATETIME(3) NULL,
  `consumed` TINYINT(1) NOT NULL DEFAULT 0,
  `consumed_at` DATETIME(3) NULL,
  `expires_at` DATETIME(3) NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_otp_verifications_ref` (`ref`),
  KEY `idx_otp_phone_expires` (`phone`, `expires_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `spammers` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `name` VARCHAR(150) NULL,
  `phone` VARCHAR(32) NULL,
  `email` VARCHAR(255) NULL,
  `address` VARCHAR(300) NULL,
  `city` VARCHAR(100) NULL,
  `reason` TEXT NULL,
  `severity` VARCHAR(24) NOT NULL DEFAULT 'HIGH',
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_spammers_ref` (`ref`),
  KEY `idx_spammers_phone` (`phone`),
  KEY `idx_spammers_email` (`email`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- 2. CATALOG & REVIEWS (9 tables)
-- ============================================================

CREATE TABLE IF NOT EXISTS `brands` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `name` VARCHAR(100) NOT NULL,
  `description` TEXT NULL,
  `logo_url` VARCHAR(512) NULL,
  `status` TINYINT(1) NOT NULL DEFAULT 1,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_brands_ref` (`ref`),
  KEY `idx_brands_status_deleted` (`status`, `is_deleted`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `categories` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `name` VARCHAR(100) NOT NULL,
  `description` TEXT NULL,
  `image_url` VARCHAR(512) NULL,
  `is_featured` TINYINT(1) NOT NULL DEFAULT 0,
  `status` TINYINT(1) NOT NULL DEFAULT 1,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_categories_ref` (`ref`),
  KEY `idx_categories_status_deleted_featured` (`status`, `is_deleted`, `is_featured`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `sizes` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `name` VARCHAR(24) NOT NULL,
  `name_lower` VARCHAR(24) NOT NULL,
  `status` TINYINT(1) NOT NULL DEFAULT 1,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_sizes_ref` (`ref`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `products` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `name` VARCHAR(200) NOT NULL,
  `name_lower` VARCHAR(200) NOT NULL,
  `category` VARCHAR(100) NULL,
  `brand` VARCHAR(100) NULL,
  `description` TEXT NULL,
  `thumbnail_url` VARCHAR(512) NULL,
  `thumbnail_file` VARCHAR(255) NULL,
  `thumbnail_order` INT NULL,
  `weight` DECIMAL(8,3) NOT NULL DEFAULT 0.000,
  `buying_price` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `selling_price` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `market_price` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `discount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `listing` TINYINT(1) NOT NULL DEFAULT 1,
  `status` TINYINT(1) NOT NULL DEFAULT 1,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `tags` JSON NULL,
  `gender` JSON NULL,
  `occasion` JSON NULL,
  `style` JSON NULL,
  `season` JSON NULL,
  `fit` VARCHAR(48) NULL,
  `material` VARCHAR(64) NULL,
  `available_sizes` JSON NULL,
  `total_stock` INT NOT NULL DEFAULT 0,
  `in_stock` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_products_ref` (`ref`),
  FULLTEXT KEY `ft_products_search` (`name`, `description`),
  KEY `idx_products_listing_status` (`listing`, `status`, `is_deleted`, `in_stock`),
  KEY `idx_products_cat_brand` (`category`, `brand`),
  CONSTRAINT `chk_products_prices` CHECK (`weight` >= 0 AND `buying_price` >= 0 AND `selling_price` >= 0 AND `market_price` >= 0 AND `discount` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `product_variants` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `product_id` BIGINT UNSIGNED NOT NULL,
  `variant_name` VARCHAR(150) NOT NULL,
  `sizes` JSON NULL,
  `status` TINYINT(1) NOT NULL DEFAULT 1,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_pv_product_ref` (`product_id`, `ref`),
  KEY `idx_pv_ref` (`ref`),
  CONSTRAINT `fk_product_variants_product` FOREIGN KEY (`product_id`) REFERENCES `products` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `product_variant_images` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `product_variant_id` BIGINT UNSIGNED NOT NULL,
  `sort_order` INT NOT NULL DEFAULT 0,
  `url` VARCHAR(512) NOT NULL,
  `file_key` VARCHAR(255) NULL,
  PRIMARY KEY (`id`),
  KEY `idx_pvi_variant_sort` (`product_variant_id`, `sort_order`),
  CONSTRAINT `fk_pvi_variant` FOREIGN KEY (`product_variant_id`) REFERENCES `product_variants` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `combo_products` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `name` VARCHAR(200) NOT NULL,
  `description` TEXT NULL,
  `thumbnail_url` VARCHAR(512) NULL,
  `thumbnail_file` VARCHAR(255) NULL,
  `original_price` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `combo_price` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `savings` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `type` VARCHAR(24) NOT NULL,
  `buy_quantity` INT NULL,
  `get_quantity` INT NULL,
  `get_discount` DECIMAL(5,2) NULL,
  `status` VARCHAR(24) NOT NULL DEFAULT 'ACTIVE',
  `start_date` DATETIME(3) NULL,
  `end_date` DATETIME(3) NULL,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_combo_products_ref` (`ref`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `combo_items` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `combo_id` BIGINT UNSIGNED NOT NULL,
  `product_id` BIGINT UNSIGNED NOT NULL,
  `variant_mode` VARCHAR(24) NULL,
  `variant_refs` JSON NULL,
  `quantity` INT NOT NULL DEFAULT 1,
  `required` TINYINT(1) NOT NULL DEFAULT 1,
  PRIMARY KEY (`id`),
  KEY `idx_combo_items_combo` (`combo_id`),
  KEY `idx_combo_items_product` (`product_id`),
  CONSTRAINT `fk_combo_items_combo` FOREIGN KEY (`combo_id`) REFERENCES `combo_products` (`id`) ON DELETE CASCADE,
  CONSTRAINT `fk_combo_items_product` FOREIGN KEY (`product_id`) REFERENCES `products` (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `reviews` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `product_id` BIGINT UNSIGNED NULL,
  `product_ref` VARCHAR(64) NULL,
  `user_id` BIGINT UNSIGNED NULL,
  `user_ref` VARCHAR(64) NULL,
  `user_name` VARCHAR(150) NOT NULL DEFAULT 'Customer',
  `rating` TINYINT UNSIGNED NOT NULL DEFAULT 5,
  `review` TEXT NULL,
  `images` JSON NULL,
  `source` VARCHAR(24) NOT NULL DEFAULT 'WEB',
  `external_id` VARCHAR(255) NULL,
  `status` VARCHAR(24) NOT NULL DEFAULT 'PENDING',
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_reviews_ref` (`ref`),
  KEY `idx_reviews_product_status` (`product_id`, `status`, `is_deleted`),
  KEY `idx_reviews_product_ref` (`product_ref`),
  KEY `idx_reviews_user` (`user_id`),
  KEY `idx_reviews_external_id` (`external_id`),
  CONSTRAINT `fk_reviews_product` FOREIGN KEY (`product_id`) REFERENCES `products` (`id`) ON DELETE SET NULL,
  CONSTRAINT `fk_reviews_user` FOREIGN KEY (`user_id`) REFERENCES `users` (`id`) ON DELETE SET NULL,
  CONSTRAINT `chk_reviews_rating` CHECK (`rating` BETWEEN 1 AND 5)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- 3. WAREHOUSES, INVENTORY & PROCUREMENT (9 tables)
-- ============================================================

CREATE TABLE IF NOT EXISTS `stocks` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `name` VARCHAR(100) NOT NULL,
  `address` VARCHAR(300) NULL,
  `tags` JSON NULL,
  `status` TINYINT(1) NOT NULL DEFAULT 1,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_stocks_ref` (`ref`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `stock_inventory` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `product_id` BIGINT UNSIGNED NOT NULL,
  `variant_ref` VARCHAR(64) NOT NULL,
  `size` VARCHAR(24) NOT NULL,
  `stock_id` BIGINT UNSIGNED NOT NULL,
  `quantity` INT NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_stock_inventory_ref` (`ref`),
  UNIQUE KEY `uq_stock_inv` (`product_id`, `variant_ref`, `size`, `stock_id`),
  KEY `idx_stock_inv_stock_qty` (`stock_id`, `quantity`),
  KEY `idx_stock_inv_prod_var` (`product_id`, `variant_ref`),
  CONSTRAINT `fk_stock_inv_product` FOREIGN KEY (`product_id`) REFERENCES `products` (`id`),
  CONSTRAINT `fk_stock_inv_stock` FOREIGN KEY (`stock_id`) REFERENCES `stocks` (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `suppliers` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `name` VARCHAR(200) NOT NULL,
  `contact_person` VARCHAR(150) NULL,
  `email` VARCHAR(255) NULL,
  `phone` VARCHAR(32) NULL,
  `address` VARCHAR(300) NULL,
  `city` VARCHAR(100) NULL,
  `payment_terms` VARCHAR(64) NULL,
  `notes` TEXT NULL,
  `status` TINYINT(1) NOT NULL DEFAULT 1,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_suppliers_ref` (`ref`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `purchase_orders` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `supplier_id` BIGINT UNSIGNED NULL,
  `supplier_ref` VARCHAR(64) NOT NULL,
  `supplier_name` VARCHAR(200) NULL,
  `stock_id` BIGINT UNSIGNED NULL,
  `stock_ref` VARCHAR(64) NULL,
  `stock_name` VARCHAR(100) NULL,
  `status` VARCHAR(24) NOT NULL DEFAULT 'DRAFT',
  `total_amount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `notes` TEXT NULL,
  `expected_date` DATE NULL,
  `created_by` VARCHAR(64) NULL,
  `created_by_name` VARCHAR(120) NULL,
  `approved_by` VARCHAR(64) NULL,
  `approved_by_name` VARCHAR(120) NULL,
  `approved_at` DATETIME(3) NULL,
  `rejected_by` VARCHAR(64) NULL,
  `rejected_by_name` VARCHAR(120) NULL,
  `rejected_at` DATETIME(3) NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_purchase_orders_ref` (`ref`),
  KEY `idx_po_supplier` (`supplier_id`),
  KEY `idx_po_stock` (`stock_id`),
  CONSTRAINT `fk_po_supplier` FOREIGN KEY (`supplier_id`) REFERENCES `suppliers` (`id`) ON DELETE SET NULL,
  CONSTRAINT `fk_po_stock` FOREIGN KEY (`stock_id`) REFERENCES `stocks` (`id`) ON DELETE SET NULL,
  CONSTRAINT `chk_po_amount` CHECK (`total_amount` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `purchase_order_items` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `purchase_order_id` BIGINT UNSIGNED NOT NULL,
  `product_ref` VARCHAR(64) NOT NULL,
  `product_name` VARCHAR(200) NULL,
  `variant_ref` VARCHAR(64) NULL,
  `variant_name` VARCHAR(150) NULL,
  `size` VARCHAR(24) NULL,
  `quantity` INT NOT NULL DEFAULT 0,
  `received_quantity` INT NOT NULL DEFAULT 0,
  `unit_cost` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `total_cost` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  PRIMARY KEY (`id`),
  KEY `idx_poi_po` (`purchase_order_id`),
  CONSTRAINT `fk_poi_po` FOREIGN KEY (`purchase_order_id`) REFERENCES `purchase_orders` (`id`) ON DELETE CASCADE,
  CONSTRAINT `chk_poi_nonneg` CHECK (`quantity` >= 0 AND `received_quantity` >= 0 AND `unit_cost` >= 0 AND `total_cost` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `grns` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `purchase_order_id` BIGINT UNSIGNED NULL,
  `purchase_order_ref` VARCHAR(64) NULL,
  `supplier_ref` VARCHAR(64) NULL,
  `supplier_name` VARCHAR(200) NULL,
  `total_amount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `notes` TEXT NULL,
  `received_by` VARCHAR(64) NULL,
  `received_date` DATE NULL,
  `inventory_updated` TINYINT(1) NOT NULL DEFAULT 0,
  `status` VARCHAR(24) NOT NULL DEFAULT 'DRAFT',
  `approved_by` VARCHAR(64) NULL,
  `approved_by_name` VARCHAR(120) NULL,
  `approved_at` DATETIME(3) NULL,
  `rejected_by` VARCHAR(64) NULL,
  `rejected_by_name` VARCHAR(120) NULL,
  `rejected_at` DATETIME(3) NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_grns_ref` (`ref`),
  KEY `idx_grns_po` (`purchase_order_id`),
  CONSTRAINT `fk_grns_po` FOREIGN KEY (`purchase_order_id`) REFERENCES `purchase_orders` (`id`) ON DELETE SET NULL,
  CONSTRAINT `chk_grns_amount` CHECK (`total_amount` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `grn_items` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `grn_id` BIGINT UNSIGNED NOT NULL,
  `product_ref` VARCHAR(64) NOT NULL,
  `product_name` VARCHAR(200) NULL,
  `variant_ref` VARCHAR(64) NULL,
  `variant_name` VARCHAR(150) NULL,
  `size` VARCHAR(24) NULL,
  `ordered_quantity` INT NOT NULL DEFAULT 0,
  `received_quantity` INT NOT NULL DEFAULT 0,
  `unit_cost` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `total_cost` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `stock_ref` VARCHAR(64) NULL,
  PRIMARY KEY (`id`),
  KEY `idx_grn_items_grn` (`grn_id`),
  CONSTRAINT `fk_grn_items_grn` FOREIGN KEY (`grn_id`) REFERENCES `grns` (`id`) ON DELETE CASCADE,
  CONSTRAINT `chk_grn_items_nonneg` CHECK (`ordered_quantity` >= 0 AND `received_quantity` >= 0 AND `unit_cost` >= 0 AND `total_cost` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `inventory_adjustments` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `type` VARCHAR(24) NOT NULL,
  `reason` VARCHAR(255) NULL,
  `notes` TEXT NULL,
  `adjusted_by` VARCHAR(64) NULL,
  `adjusted_by_name` VARCHAR(120) NULL,
  `approved_by` VARCHAR(64) NULL,
  `approved_by_name` VARCHAR(120) NULL,
  `approved_at` DATETIME(3) NULL,
  `rejected_by` VARCHAR(64) NULL,
  `rejected_by_name` VARCHAR(120) NULL,
  `rejected_at` DATETIME(3) NULL,
  `status` VARCHAR(24) NOT NULL DEFAULT 'DRAFT',
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_inv_adj_ref` (`ref`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `inventory_adjustment_items` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `adjustment_id` BIGINT UNSIGNED NOT NULL,
  `product_ref` VARCHAR(64) NOT NULL,
  `product_name` VARCHAR(200) NULL,
  `variant_ref` VARCHAR(64) NULL,
  `variant_name` VARCHAR(150) NULL,
  `size` VARCHAR(24) NULL,
  `quantity` INT NOT NULL DEFAULT 0,
  `stock_ref` VARCHAR(64) NULL,
  `stock_name` VARCHAR(100) NULL,
  `destination_stock_ref` VARCHAR(64) NULL,
  `destination_stock_name` VARCHAR(100) NULL,
  PRIMARY KEY (`id`),
  KEY `idx_iai_adj` (`adjustment_id`),
  CONSTRAINT `fk_iai_adj` FOREIGN KEY (`adjustment_id`) REFERENCES `inventory_adjustments` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- 4. ORDERS, POS & EXCHANGES (7 tables)
-- ============================================================

CREATE TABLE IF NOT EXISTS `orders` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `user_id` BIGINT UNSIGNED NULL,
  `user_ref` VARCHAR(64) NULL,
  `payment_id` VARCHAR(64) NULL,
  `payment_status` VARCHAR(32) NOT NULL DEFAULT 'Pending',
  `payment_method` VARCHAR(64) NULL,
  `payment_method_ref` VARCHAR(64) NULL,
  `total` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `paid_amount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `refunded_amount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `net_total` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `invoice_locked` TINYINT(1) NOT NULL DEFAULT 0,
  `discount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `shipping_fee` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `transaction_fee_charge` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `fee` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `status` VARCHAR(32) NOT NULL DEFAULT 'Processing',
  `source_from` VARCHAR(48) NULL,
  `source_name` VARCHAR(80) NULL,
  `store_name` VARCHAR(80) NULL,
  `stock_id` BIGINT UNSIGNED NULL,
  `stock_ref` VARCHAR(64) NULL,
  `customer_ref` VARCHAR(64) NULL,
  `customer_name` VARCHAR(150) NULL,
  `customer_email` VARCHAR(255) NULL,
  `customer_phone` VARCHAR(120) NULL,
  `customer_address` VARCHAR(300) NULL,
  `customer_city` VARCHAR(120) NULL,
  `customer_zip` VARCHAR(24) NULL,
  `shipping_name` VARCHAR(150) NULL,
  `shipping_phone` VARCHAR(120) NULL,
  `shipping_address` VARCHAR(300) NULL,
  `shipping_city` VARCHAR(120) NULL,
  `shipping_zip` VARCHAR(24) NULL,
  `delivery_instructions` TEXT NULL,
  `coupon_code` VARCHAR(48) NULL,
  `applied_coupon_ref` VARCHAR(64) NULL,
  `applied_promotion_ref` VARCHAR(64) NULL,
  `applied_promotion_refs` JSON NULL,
  `coupon_discount` DECIMAL(12,2) NULL,
  `promotion_discount` DECIMAL(12,2) NULL,
  `exchange_refs` JSON NULL,
  `tracking_number` VARCHAR(64) NULL,
  `courier` VARCHAR(48) NULL,
  `estimated_delivery` DATETIME(3) NULL,
  `shipped_at` DATETIME(3) NULL,
  `delivered_at` DATETIME(3) NULL,
  `completed_at` DATETIME(3) NULL,
  `cancelled_at` DATETIME(3) NULL,
  `cancel_reason` VARCHAR(120) NULL,
  `cancellation_notes` TEXT NULL,
  `restocked` TINYINT(1) NOT NULL DEFAULT 0,
  `restocked_at` DATETIME(3) NULL,
  `return_reason` TEXT NULL,
  `return_notes` TEXT NULL,
  `risk_status` VARCHAR(24) NULL,
  `ipqs_fraud_score` DECIMAL(5,2) NULL,
  `ipqs_risk_level` VARCHAR(24) NULL,
  `ipqs_line_type` VARCHAR(48) NULL,
  `ipqs_reasons` JSON NULL,
  `delivery_fee_prepaid` TINYINT(1) NOT NULL DEFAULT 0,
  `delivery_fee_txn_id` VARCHAR(64) NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_orders_ref` (`ref`),
  KEY `idx_orders_created_at` (`created_at`),
  KEY `idx_orders_status_created` (`status`, `created_at`),
  KEY `idx_orders_payment_status_created` (`payment_status`, `created_at`),
  KEY `idx_orders_user` (`user_id`),
  KEY `idx_orders_user_created` (`user_ref`, `created_at`),
  KEY `idx_orders_stock_created` (`stock_id`, `created_at`),
  KEY `idx_orders_customer_phone` (`customer_phone`),
  KEY `idx_orders_tracking_number` (`tracking_number`),
  CONSTRAINT `fk_orders_user` FOREIGN KEY (`user_id`) REFERENCES `users` (`id`) ON DELETE SET NULL,
  CONSTRAINT `fk_orders_stock` FOREIGN KEY (`stock_id`) REFERENCES `stocks` (`id`) ON DELETE SET NULL,
  CONSTRAINT `chk_orders_amounts` CHECK (`total` >= 0 AND `discount` >= 0 AND `shipping_fee` >= 0 AND `transaction_fee_charge` >= 0 AND `fee` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `order_items` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `order_id` BIGINT UNSIGNED NOT NULL,
  `item_ref` VARCHAR(64) NOT NULL,
  `variant_ref` VARCHAR(64) NULL,
  `name` VARCHAR(200) NULL,
  `variant_name` VARCHAR(150) NULL,
  `size` VARCHAR(24) NULL,
  `quantity` INT NOT NULL DEFAULT 0,
  `price` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `buying_price` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `discount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `thumbnail` VARCHAR(512) NULL,
  `item_type` VARCHAR(32) NULL,
  `brand` VARCHAR(100) NULL,
  `category` VARCHAR(100) NULL,
  `weight` DECIMAL(8,3) NULL,
  `max_quantity` INT NULL,
  `combo_ref` VARCHAR(64) NULL,
  `combo_name` VARCHAR(200) NULL,
  `is_combo_item` TINYINT(1) NOT NULL DEFAULT 0,
  PRIMARY KEY (`id`),
  KEY `idx_order_items_order` (`order_id`),
  KEY `idx_order_items_item` (`item_ref`),
  CONSTRAINT `fk_order_items_order` FOREIGN KEY (`order_id`) REFERENCES `orders` (`id`) ON DELETE CASCADE,
  CONSTRAINT `chk_order_items_nonneg` CHECK (`quantity` > 0 AND `price` >= 0 AND `buying_price` >= 0 AND `discount` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `order_payments` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `order_id` BIGINT UNSIGNED NOT NULL,
  `external_payment_id` VARCHAR(64) NULL,
  `payment_type` VARCHAR(32) NOT NULL DEFAULT 'SALE',
  `payment_method` VARCHAR(64) NULL,
  `payment_method_ref` VARCHAR(64) NULL,
  `amount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `card_number` VARCHAR(32) NULL,
  `reference_id` VARCHAR(128) NULL,
  `bank_account_ref` VARCHAR(64) NULL,
  `notes` TEXT NULL,
  `recorded_by` VARCHAR(64) NULL,
  `recorded_by_name` VARCHAR(120) NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  KEY `idx_order_payments_order` (`order_id`),
  CONSTRAINT `fk_order_payments_order` FOREIGN KEY (`order_id`) REFERENCES `orders` (`id`) ON DELETE CASCADE,
  CONSTRAINT `chk_order_payments_amount` CHECK (`amount` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `order_status_history` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `order_id` BIGINT UNSIGNED NOT NULL,
  `from_status` VARCHAR(32) NULL,
  `status` VARCHAR(32) NOT NULL,
  `payment_status` VARCHAR(32) NULL,
  `action_type` VARCHAR(32) NOT NULL DEFAULT 'STATUS_CHANGE',
  `actor_ref` VARCHAR(64) NULL,
  `actor_name` VARCHAR(120) NULL,
  `actor_role` VARCHAR(64) NULL,
  `reason` VARCHAR(255) NULL,
  `notes` TEXT NULL,
  `metadata` JSON NULL,
  `changed_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  KEY `idx_osh_order_changed` (`order_id`, `changed_at`),
  CONSTRAINT `fk_osh_order` FOREIGN KEY (`order_id`) REFERENCES `orders` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pos_cart` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `stock_id` BIGINT UNSIGNED NOT NULL,
  `user_id` BIGINT UNSIGNED NULL,
  `item_ref` VARCHAR(64) NOT NULL,
  `variant_ref` VARCHAR(64) NULL,
  `name` VARCHAR(200) NULL,
  `variant_name` VARCHAR(150) NULL,
  `thumbnail` VARCHAR(512) NULL,
  `size` VARCHAR(24) NULL,
  `discount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `type` VARCHAR(48) NULL,
  `quantity` INT NOT NULL DEFAULT 1,
  `price` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `buying_price` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `is_minus_stock` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_pos_cart_ref` (`ref`),
  KEY `idx_pos_cart_stock_user` (`stock_id`, `user_id`),
  CONSTRAINT `fk_pos_cart_stock` FOREIGN KEY (`stock_id`) REFERENCES `stocks` (`id`) ON DELETE CASCADE,
  CONSTRAINT `fk_pos_cart_user` FOREIGN KEY (`user_id`) REFERENCES `users` (`id`) ON DELETE CASCADE,
  CONSTRAINT `chk_pos_cart_nonneg` CHECK (`quantity` > 0 AND `price` >= 0 AND `buying_price` >= 0 AND `discount` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `exchanges` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `original_order_id` BIGINT UNSIGNED NULL,
  `original_order_ref` VARCHAR(64) NOT NULL,
  `stock_id` BIGINT UNSIGNED NULL,
  `stock_ref` VARCHAR(64) NULL,
  `return_total` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `replacement_total` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `price_difference` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `credit_issued` DECIMAL(12,2) NULL,
  `payment_method` VARCHAR(64) NULL,
  `payment_received` DECIMAL(12,2) NULL,
  `refund_given` DECIMAL(12,2) NULL,
  `status` VARCHAR(24) NOT NULL DEFAULT 'completed',
  `processed_by` VARCHAR(64) NULL,
  `processed_by_name` VARCHAR(120) NULL,
  `notes` TEXT NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_exchanges_ref` (`ref`),
  KEY `idx_exchanges_order_id` (`original_order_id`),
  KEY `idx_exchanges_original_order` (`original_order_ref`),
  KEY `idx_exchanges_stock` (`stock_id`),
  CONSTRAINT `fk_exchanges_order` FOREIGN KEY (`original_order_id`) REFERENCES `orders` (`id`) ON DELETE SET NULL,
  CONSTRAINT `fk_exchanges_stock` FOREIGN KEY (`stock_id`) REFERENCES `stocks` (`id`) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `exchange_items` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `exchange_id` BIGINT UNSIGNED NOT NULL,
  `direction` VARCHAR(16) NOT NULL,
  `item_ref` VARCHAR(64) NOT NULL,
  `variant_ref` VARCHAR(64) NULL,
  `name` VARCHAR(200) NULL,
  `variant_name` VARCHAR(150) NULL,
  `size` VARCHAR(24) NULL,
  `quantity` INT NOT NULL DEFAULT 0,
  `price` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `discount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `buying_price` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `stock_ref` VARCHAR(64) NULL,
  `thumbnail` VARCHAR(512) NULL,
  `item_type` VARCHAR(48) NULL,
  `max_quantity` INT NULL,
  `item_condition` VARCHAR(24) NOT NULL DEFAULT 'RESTOCKABLE',
  `restocked` TINYINT(1) NOT NULL DEFAULT 1,
  PRIMARY KEY (`id`),
  KEY `idx_exchange_items_exchange` (`exchange_id`),
  CONSTRAINT `fk_exchange_items_exchange` FOREIGN KEY (`exchange_id`) REFERENCES `exchanges` (`id`) ON DELETE CASCADE,
  CONSTRAINT `chk_exchange_items_nonneg` CHECK (`quantity` > 0 AND `price` >= 0 AND `discount` >= 0 AND `buying_price` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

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

-- ============================================================
-- 5. PROMOTIONS & COUPONS (3 tables)
-- ============================================================

CREATE TABLE IF NOT EXISTS `promotions` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `name` VARCHAR(200) NOT NULL,
  `description` TEXT NULL,
  `type` VARCHAR(24) NOT NULL,
  `status` VARCHAR(24) NOT NULL DEFAULT 'ACTIVE',
  `start_date` DATETIME(3) NULL,
  `end_date` DATETIME(3) NULL,
  `banner_url` VARCHAR(512) NULL,
  `banner_title` VARCHAR(200) NULL,
  `banner_description` TEXT NULL,
  `conditions` JSON NULL,
  `actions` JSON NULL,
  `usage_limit` INT NULL,
  `usage_count` INT NOT NULL DEFAULT 0,
  `per_user_limit` INT NULL,
  `applicable_products` JSON NULL,
  `applicable_product_variants` JSON NULL,
  `applicable_categories` JSON NULL,
  `applicable_brands` JSON NULL,
  `excluded_products` JSON NULL,
  `stackable` TINYINT(1) NOT NULL DEFAULT 0,
  `priority` INT NOT NULL DEFAULT 0,
  `is_active` TINYINT(1) NOT NULL DEFAULT 1,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_promotions_ref` (`ref`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `coupons` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `code` VARCHAR(48) NOT NULL,
  `name` VARCHAR(200) NOT NULL,
  `description` TEXT NULL,
  `discount_type` VARCHAR(24) NOT NULL,
  `discount_value` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `max_discount` DECIMAL(12,2) NULL,
  `min_order_amount` DECIMAL(12,2) NULL,
  `min_quantity` INT NULL,
  `applicable_products` JSON NULL,
  `applicable_product_variants` JSON NULL,
  `applicable_categories` JSON NULL,
  `excluded_products` JSON NULL,
  `restricted_to_users` JSON NULL,
  `usage_limit` INT NULL,
  `usage_count` INT NOT NULL DEFAULT 0,
  `per_user_limit` INT NULL,
  `first_order_only` TINYINT(1) NOT NULL DEFAULT 0,
  `start_date` DATETIME(3) NULL,
  `end_date` DATETIME(3) NULL,
  `status` VARCHAR(24) NOT NULL DEFAULT 'ACTIVE',
  `is_active` TINYINT(1) NOT NULL DEFAULT 1,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_coupons_ref` (`ref`),
  UNIQUE KEY `uq_coupons_code` (`code`),
  CONSTRAINT `chk_coupons` CHECK (`discount_value` >= 0 AND `usage_count` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `coupon_usage` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `coupon_id` BIGINT UNSIGNED NOT NULL,
  `user_ref` VARCHAR(64) NOT NULL,
  `order_ref` VARCHAR(64) NOT NULL,
  `discount_applied` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `used_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_coupon_usage_ref` (`ref`),
  KEY `idx_coupon_usage_coupon_user` (`coupon_id`, `user_ref`),
  KEY `idx_coupon_usage_order` (`order_ref`),
  CONSTRAINT `fk_coupon_usage_coupon` FOREIGN KEY (`coupon_id`) REFERENCES `coupons` (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- 6. FINANCE & ACCOUNTING (6 tables)
-- ============================================================

CREATE TABLE IF NOT EXISTS `bank_accounts` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `account_name` VARCHAR(200) NOT NULL,
  `bank_name` VARCHAR(150) NOT NULL,
  `account_number` VARCHAR(48) NOT NULL,
  `account_type` VARCHAR(24) NOT NULL DEFAULT 'checking',
  `current_balance` DECIMAL(14,2) NOT NULL DEFAULT 0.00,
  `currency` CHAR(3) NOT NULL DEFAULT 'LKR',
  `status` TINYINT(1) NOT NULL DEFAULT 1,
  `notes` TEXT NULL,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_bank_accounts_ref` (`ref`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `expense_categories` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `name` VARCHAR(100) NOT NULL,
  `description` TEXT NULL,
  `type` VARCHAR(24) NOT NULL DEFAULT 'expense',
  `status` TINYINT(1) NOT NULL DEFAULT 1,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_expense_categories_ref` (`ref`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `payment_methods` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `payment_id` VARCHAR(32) NOT NULL,
  `name` VARCHAR(100) NOT NULL,
  `description` TEXT NULL,
  `fee` DECIMAL(6,2) NOT NULL DEFAULT 0.00,
  `customer_fee` DECIMAL(6,2) NOT NULL DEFAULT 0.00,
  `image_url` VARCHAR(512) NULL,
  `available` JSON NULL,
  `status` TINYINT(1) NOT NULL DEFAULT 1,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_payment_methods_ref` (`ref`),
  UNIQUE KEY `uq_payment_methods_payment_id` (`payment_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `expenses` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `expense_date` DATETIME(3) NULL,
  `amount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `attachment` VARCHAR(512) NULL,
  `category` VARCHAR(100) NULL,
  `category_ref` VARCHAR(64) NULL,
  `sub_category` VARCHAR(100) NULL,
  `sub_category_ref` VARCHAR(64) NULL,
  `expense_for` VARCHAR(120) NULL,
  `note` TEXT NULL,
  `payment_method` VARCHAR(64) NULL,
  `payment_method_ref` VARCHAR(64) NULL,
  `bank_account_ref` VARCHAR(64) NULL,
  `bank_account_name` VARCHAR(120) NULL,
  `type` VARCHAR(24) NOT NULL DEFAULT 'expense',
  `status` VARCHAR(24) NOT NULL DEFAULT 'APPROVED',
  `voucher_no` VARCHAR(48) NULL,
  `payee` VARCHAR(200) NULL,
  `rejection_reason` TEXT NULL,
  `stock_ref` VARCHAR(64) NULL,
  `created_by` VARCHAR(120) NULL,
  `updated_by` VARCHAR(120) NULL,
  `reviewed_by` VARCHAR(120) NULL,
  `reviewed_at` DATETIME(3) NULL,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_expenses_ref` (`ref`),
  KEY `idx_expenses_date_status` (`expense_date`, `status`, `is_deleted`),
  KEY `idx_expenses_category` (`category`),
  CONSTRAINT `chk_expenses_amount` CHECK (`amount` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `supplier_invoices` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `invoice_number` VARCHAR(48) NOT NULL,
  `supplier_id` BIGINT UNSIGNED NULL,
  `supplier_ref` VARCHAR(64) NOT NULL,
  `supplier_name` VARCHAR(200) NULL,
  `purchase_order_id` BIGINT UNSIGNED NULL,
  `purchase_order_ref` VARCHAR(64) NULL,
  `issue_date` DATE NULL,
  `due_date` DATE NULL,
  `amount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `paid_amount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `balance` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `currency` CHAR(3) NOT NULL DEFAULT 'LKR',
  `status` VARCHAR(24) NOT NULL DEFAULT 'PENDING',
  `notes` TEXT NULL,
  `attachment` VARCHAR(512) NULL,
  `is_deleted` TINYINT(1) NOT NULL DEFAULT 0,
  `created_by` VARCHAR(64) NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_supplier_invoices_ref` (`ref`),
  UNIQUE KEY `uq_supplier_invoices_number` (`invoice_number`),
  KEY `idx_si_supplier` (`supplier_id`),
  KEY `idx_si_po` (`purchase_order_id`),
  CONSTRAINT `fk_si_supplier` FOREIGN KEY (`supplier_id`) REFERENCES `suppliers` (`id`) ON DELETE SET NULL,
  CONSTRAINT `fk_si_po` FOREIGN KEY (`purchase_order_id`) REFERENCES `purchase_orders` (`id`) ON DELETE SET NULL,
  CONSTRAINT `chk_si_amounts` CHECK (`amount` >= 0 AND `paid_amount` >= 0 AND `balance` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `payment_records` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `type` VARCHAR(24) NOT NULL,
  `amount` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `record_date` DATETIME(3) NULL,
  `category` VARCHAR(100) NULL,
  `description` TEXT NULL,
  `related_ref` VARCHAR(64) NULL,
  `related_collection` VARCHAR(48) NULL,
  `bank_account_ref` VARCHAR(64) NULL,
  `bank_account_name` VARCHAR(120) NULL,
  `payment_method` VARCHAR(64) NULL,
  `created_by` VARCHAR(64) NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_payment_records_ref` (`ref`),
  CONSTRAINT `chk_payment_records_amount` CHECK (`amount` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================
-- 7. WEBSITE, SETTINGS & NOTIFICATIONS (6 tables)
-- ============================================================

CREATE TABLE IF NOT EXISTS `sliders` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `file_name` VARCHAR(255) NOT NULL,
  `url` VARCHAR(512) NOT NULL,
  `sort_order` INT NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_sliders_ref` (`ref`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `app_settings` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `namespace` VARCHAR(48) NOT NULL,
  `payload` JSON NOT NULL,
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_app_settings_ref` (`ref`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `shipping_rules` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `name` VARCHAR(150) NOT NULL,
  `min_weight` DECIMAL(8,3) NOT NULL DEFAULT 0.000,
  `max_weight` DECIMAL(8,3) NOT NULL DEFAULT 0.000,
  `rate` DECIMAL(12,2) NOT NULL DEFAULT 0.00,
  `is_active` TINYINT(1) NOT NULL DEFAULT 1,
  `is_incremental` TINYINT(1) NOT NULL DEFAULT 0,
  `base_weight` DECIMAL(8,3) NULL,
  `per_kg_rate` DECIMAL(12,2) NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_shipping_rules_ref` (`ref`),
  CONSTRAINT `chk_shipping_rules` CHECK (`min_weight` >= 0 AND `max_weight` >= `min_weight` AND `rate` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `notifications_sent` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `order_ref` VARCHAR(64) NULL,
  `type` VARCHAR(24) NOT NULL,
  `to_recipient` VARCHAR(255) NOT NULL,
  `content` TEXT NULL,
  `status` VARCHAR(24) NULL,
  `hash_value` CHAR(64) NULL,
  `dedupe_key` VARCHAR(128) NULL DEFAULT NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_notifications_sent_ref` (`ref`),
  UNIQUE KEY `uq_notifications_sent_dedupe` (`dedupe_key`),
  KEY `idx_notifications_sent_order` (`order_ref`),
  KEY `idx_notifications_sent_type_created` (`type`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `erp_notifications` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `type` VARCHAR(24) NOT NULL,
  `title` VARCHAR(255) NOT NULL,
  `message` TEXT NULL,
  `metadata` JSON NULL,
  `is_read` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_erp_notifications_ref` (`ref`),
  KEY `idx_erp_notifications_read_created` (`is_read`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `sync_metadata` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `is_syncing` TINYINT(1) NOT NULL DEFAULT 0,
  `last_sync_at` DATETIME(3) NULL,
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_sync_metadata_ref` (`ref`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

SET FOREIGN_KEY_CHECKS = 1;
