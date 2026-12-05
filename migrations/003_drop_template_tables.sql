-- 003_drop_template_tables.sql
-- Removes legacy mail_templates and sms_templates tables after centralizing
-- single-language English messaging in service.MessagingService.

DROP TABLE IF EXISTS `mail_templates`;
DROP TABLE IF EXISTS `sms_templates`;
