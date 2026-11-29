-- ALB/NLB auto-discovery. A discovery source scans AWS load balancer listeners
-- and creates ordinary monitors; it is not itself a monitor.
CREATE TABLE discovery_sources (
    id                    UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    name                  TEXT        NOT NULL,
    enabled               BOOLEAN     NOT NULL DEFAULT TRUE,
    mode                  TEXT        NOT NULL CHECK (mode IN ('auto', 'manual')),
    aws_credential_id     UUID        NOT NULL REFERENCES aws_credentials (id) ON DELETE RESTRICT,
    role_arn              TEXT,
    external_id_enc       BYTEA,
    regions               TEXT[]      NOT NULL CHECK (cardinality(regions) BETWEEN 1 AND 20),
    lb_types              TEXT[]      NOT NULL DEFAULT '{application,network}'
                          CHECK (cardinality(lb_types) >= 1 AND lb_types <@ ARRAY['application', 'network']),
    schemes               TEXT[]      NOT NULL DEFAULT '{internet-facing}'
                          CHECK (cardinality(schemes) >= 1 AND schemes <@ ARRAY['internet-facing', 'internal']),
    include_tags          JSONB       NOT NULL DEFAULT '[]',
    exclude_tags          JSONB       NOT NULL DEFAULT '[]',
    scan_interval_seconds INTEGER     NOT NULL DEFAULT 3600 CHECK (scan_interval_seconds BETWEEN 900 AND 86400),
    max_monitors          INTEGER     NOT NULL DEFAULT 100 CHECK (max_monitors BETWEEN 1 AND 1000),
    monitor_template      JSONB       NOT NULL DEFAULT '{}',
    -- Opt-in: honour the load balancer's pulse:host tag. Anyone who can tag a
    -- load balancer can set it, so it is off unless the admin accepts that.
    allow_host_tag        BOOLEAN     NOT NULL DEFAULT FALSE,
    last_scan_at          TIMESTAMPTZ,
    last_scan_status      TEXT        CHECK (last_scan_status IN ('ok', 'partial', 'error')),
    last_scan_error       TEXT,
    -- Scan lease: set while a scan runs so only one scan per source is active
    -- (across replicas and after a crash, the lease simply expires).
    scan_locked_until     TIMESTAMPTZ,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT discovery_external_id_needs_role CHECK (external_id_enc IS NULL OR role_arn IS NOT NULL)
);

CREATE UNIQUE INDEX idx_discovery_sources_name_lower ON discovery_sources (lower(name));
CREATE INDEX idx_discovery_sources_credential ON discovery_sources (aws_credential_id);

CREATE TABLE discovered_resources (
    id                    UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    source_id             UUID        NOT NULL REFERENCES discovery_sources (id) ON DELETE CASCADE,
    account_id            TEXT        NOT NULL,
    region                TEXT        NOT NULL,
    lb_arn                TEXT        NOT NULL,
    lb_name               TEXT        NOT NULL,
    lb_type               TEXT        NOT NULL,
    scheme                TEXT        NOT NULL,
    dns_name              TEXT        NOT NULL,
    listener_arn          TEXT        NOT NULL,
    protocol              TEXT        NOT NULL,
    port                  INTEGER     NOT NULL,
    host                  TEXT,
    health_path           TEXT,
    tags                  JSONB       NOT NULL DEFAULT '{}',
    state                 TEXT        NOT NULL CHECK (state IN ('new', 'ignored', 'monitored', 'vanished')),
    monitor_id            UUID        REFERENCES monitors (id) ON DELETE SET NULL,
    managed_hash          TEXT,
    paused_by_discovery   BOOLEAN     NOT NULL DEFAULT FALSE,
    first_seen_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (source_id, listener_arn)
);

CREATE INDEX idx_discovered_resources_source_state ON discovered_resources (source_id, state);
CREATE INDEX idx_discovered_resources_monitor ON discovered_resources (monitor_id);
