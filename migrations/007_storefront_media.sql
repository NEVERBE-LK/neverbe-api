-- 007_storefront_media.sql
-- Store dynamic homepage hero slides, category showcase cards, and editorial feature media in DB (R2 backed).

CREATE TABLE IF NOT EXISTS `storefront_media` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ref` VARCHAR(64) NOT NULL,
  `slot` VARCHAR(48) NOT NULL,
  `eyebrow` VARCHAR(160) NULL,
  `title` VARCHAR(200) NOT NULL,
  `subtitle` VARCHAR(512) NULL,
  `cta_label` VARCHAR(80) NULL,
  `cta_href` VARCHAR(255) NULL,
  `secondary_cta_label` VARCHAR(80) NULL,
  `secondary_cta_href` VARCHAR(255) NULL,
  `image_url` VARCHAR(512) NOT NULL,
  `alt_text` VARCHAR(255) NOT NULL DEFAULT '',
  `file_name` VARCHAR(255) NOT NULL DEFAULT '',
  `sort_order` INT NOT NULL DEFAULT 0,
  `is_active` TINYINT(1) NOT NULL DEFAULT 1,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_storefront_media_ref` (`ref`),
  KEY `idx_storefront_media_slot_sort` (`slot`, `is_active`, `sort_order`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
