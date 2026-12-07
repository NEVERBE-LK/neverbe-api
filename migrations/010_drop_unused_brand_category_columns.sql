-- 010_drop_unused_brand_category_columns.sql
-- Drop unused brand logo and category featured/image columns.

ALTER TABLE `brands`
  DROP COLUMN `logo_url`;

ALTER TABLE `categories`
  DROP INDEX `idx_categories_status_deleted_featured`,
  DROP COLUMN `image_url`,
  DROP COLUMN `is_featured`,
  ADD KEY `idx_categories_status_deleted` (`status`, `is_deleted`);
