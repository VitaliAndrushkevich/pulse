-- SNS notification channel: references a stored AWS credential by id.
BEGIN;
ALTER TABLE notification_channels
    DROP CONSTRAINT notification_channels_channel_type_check;
ALTER TABLE notification_channels
    ADD CONSTRAINT notification_channels_channel_type_check
    CHECK (channel_type IN ('email', 'webhook', 'slack', 'matrix', 'telegram', 'sns'));
ALTER TABLE notification_channels
    ADD COLUMN aws_credential_id UUID REFERENCES aws_credentials(id) ON DELETE RESTRICT;
ALTER TABLE notification_channels
    ADD CONSTRAINT notification_channels_sns_credential_check
    CHECK ((channel_type = 'sns') = (aws_credential_id IS NOT NULL));
CREATE INDEX idx_notification_channels_aws_credential_id
    ON notification_channels (aws_credential_id) WHERE aws_credential_id IS NOT NULL;
COMMIT;
