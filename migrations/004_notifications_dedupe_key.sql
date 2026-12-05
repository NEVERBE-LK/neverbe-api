-- 004_notifications_dedupe_key.sql
-- Adds nullable dedupe_key with UNIQUE constraint on notifications_sent
-- so automated SMS/Email sends claim delivery atomically before dispatch.

ALTER TABLE `notifications_sent`
  ADD COLUMN `dedupe_key` VARCHAR(128) NULL DEFAULT NULL AFTER `hash_value`,
  ADD UNIQUE KEY `uq_notifications_sent_dedupe` (`dedupe_key`);
