-- Refuse rollback while SNS channels exist; never silently remove channels.
-- The restored CHECK constraint fails (and the transaction aborts) if any
-- 'sns' row remains. Delete SNS channels explicitly before downgrading.
BEGIN;
DROP INDEX IF EXISTS idx_notification_channels_aws_credential_id;
ALTER TABLE notification_channels
    DROP CONSTRAINT notification_channels_sns_credential_check;
ALTER TABLE notification_channels
    DROP COLUMN aws_credential_id;
ALTER TABLE notification_channels
    DROP CONSTRAINT notification_channels_channel_type_check;
ALTER TABLE notification_channels
    ADD CONSTRAINT notification_channels_channel_type_check
    CHECK (channel_type IN ('email', 'webhook', 'slack', 'matrix', 'telegram'));
COMMIT;
