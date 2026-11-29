-- AWS key store for AWS integrations (SNS channel, ALB/NLB discovery).
CREATE TABLE aws_credentials (
    id                    UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    name                  TEXT        NOT NULL,
    access_key_id_enc     BYTEA       NOT NULL,
    secret_access_key_enc BYTEA       NOT NULL,
    access_key_id_hint    TEXT        NOT NULL,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX idx_aws_credentials_name_lower ON aws_credentials (lower(name));
