-- name: CreateDiscoverySource :one
INSERT INTO discovery_sources (
    name, enabled, mode, aws_credential_id, role_arn, external_id_enc, regions,
    lb_types, schemes, include_tags, exclude_tags, scan_interval_seconds,
    max_monitors, monitor_template, allow_host_tag
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15
)
RETURNING *;

-- name: GetDiscoverySource :one
SELECT * FROM discovery_sources WHERE id = $1;

-- name: ListDiscoverySources :many
SELECT * FROM discovery_sources ORDER BY lower(name), id LIMIT $1 OFFSET $2;

-- name: CountDiscoverySources :one
SELECT count(*) FROM discovery_sources;

-- name: UpdateDiscoverySource :one
UPDATE discovery_sources
SET name                  = $2,
    enabled               = $3,
    mode                  = $4,
    aws_credential_id     = $5,
    role_arn              = $6,
    external_id_enc       = $7,
    regions               = $8,
    lb_types              = $9,
    schemes               = $10,
    include_tags          = $11,
    exclude_tags          = $12,
    scan_interval_seconds = $13,
    max_monitors          = $14,
    monitor_template      = $15,
    allow_host_tag        = $16,
    updated_at            = now()
WHERE id = $1
RETURNING *;

-- name: DeleteDiscoverySource :exec
DELETE FROM discovery_sources WHERE id = $1;

-- name: ClaimDueDiscoverySources :many
-- Atomically leases up to max_sources enabled sources whose scan is due. A concurrent
-- claimer skips rows already locked, so one scan runs per source.
UPDATE discovery_sources
SET scan_locked_until = now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
WHERE id IN (
    SELECT s.id FROM discovery_sources s
    WHERE s.enabled
      AND (s.scan_locked_until IS NULL OR s.scan_locked_until < now())
      AND (s.last_scan_at IS NULL OR s.last_scan_at + make_interval(secs => s.scan_interval_seconds) <= now())
    ORDER BY s.last_scan_at NULLS FIRST, s.id
    LIMIT sqlc.arg(max_sources)
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: ClaimDiscoverySource :one
-- Leases one source for a manual scan; no row means missing or already scanning.
UPDATE discovery_sources
SET scan_locked_until = now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
WHERE id = sqlc.arg(id)
  AND (scan_locked_until IS NULL OR scan_locked_until < now())
RETURNING *;

-- name: FinishDiscoveryScan :exec
UPDATE discovery_sources
SET last_scan_at      = now(),
    last_scan_status  = $2,
    last_scan_error   = $3,
    scan_locked_until = NULL
WHERE id = $1;

-- name: ListDiscoveredResourcesBySource :many
SELECT * FROM discovered_resources WHERE source_id = $1 ORDER BY id;

-- name: ListDiscoveredResourcesFiltered :many
SELECT * FROM discovered_resources
WHERE source_id = sqlc.arg(source_id) AND (sqlc.arg(state)::text = '' OR state = sqlc.arg(state))
ORDER BY lb_name, port, id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountDiscoveredResourcesFiltered :one
SELECT count(*) FROM discovered_resources
WHERE source_id = sqlc.arg(source_id) AND (sqlc.arg(state)::text = '' OR state = sqlc.arg(state));

-- name: GetDiscoveredResourcesByIDs :many
SELECT * FROM discovered_resources
WHERE source_id = sqlc.arg(source_id) AND id = ANY(sqlc.arg(ids)::uuid[])
ORDER BY id;

-- name: InsertDiscoveredResource :one
INSERT INTO discovered_resources (
    source_id, account_id, region, lb_arn, lb_name, lb_type, scheme, dns_name,
    listener_arn, protocol, port, host, health_path, tags, state, monitor_id,
    managed_hash, paused_by_discovery
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18
)
RETURNING *;

-- name: UpdateDiscoveredResource :exec
UPDATE discovered_resources
SET lb_name             = $2,
    lb_type             = $3,
    scheme              = $4,
    dns_name            = $5,
    protocol            = $6,
    port                = $7,
    host                = $8,
    health_path         = $9,
    tags                = $10,
    state               = $11,
    monitor_id          = $12,
    managed_hash        = $13,
    paused_by_discovery = $14,
    last_seen_at        = $15
WHERE id = $1;

-- name: SetDiscoveredResourceStates :execrows
UPDATE discovered_resources
SET state = sqlc.arg(new_state)
WHERE source_id = sqlc.arg(source_id) AND id = ANY(sqlc.arg(ids)::uuid[])
  AND state = ANY(sqlc.arg(from_states)::text[]);

-- name: PruneVanishedDiscoveredResources :execrows
-- Removes stale vanished rows that never had a monitor. Rows that have or had a
-- monitor (monitor_id or managed_hash set) and ignored rows record user
-- decisions and are never deleted.
DELETE FROM discovered_resources
WHERE source_id = sqlc.arg(source_id)
  AND state = 'vanished'
  AND monitor_id IS NULL
  AND managed_hash IS NULL
  AND last_seen_at < sqlc.arg(cutoff)::timestamptz;

-- name: CountDiscoveredResourcesBySource :many
SELECT source_id, state, count(*) AS total
FROM discovered_resources
WHERE source_id = ANY(sqlc.arg(source_ids)::uuid[])
GROUP BY source_id, state;

-- name: CountDiscoveredResourcesByState :many
SELECT state, count(*) AS total FROM discovered_resources GROUP BY state;

-- name: UpdateMonitorManaged :execrows
-- Conditional on updated_at so a user edit made after the monitor was read is
-- never overwritten (zero rows affected).
UPDATE monitors
SET name             = $2,
    target           = $3,
    interval_seconds = $4,
    timeout_seconds  = $5,
    settings         = $6,
    updated_at       = now()
WHERE id = $1 AND updated_at = sqlc.arg(expected_updated_at);

-- name: FindDiscoveryMonitor :one
-- Finds the monitor discovery created for one listener (stable identity tags),
-- so a failed link is repaired instead of creating a duplicate.
SELECT m.* FROM monitors m
WHERE EXISTS (SELECT 1 FROM monitor_tags t WHERE t.monitor_id = m.id AND t.key = 'aws_discovery_source' AND t.value = sqlc.arg(source_id)::text)
  AND EXISTS (SELECT 1 FROM monitor_tags t WHERE t.monitor_id = m.id AND t.key = 'aws_discovery_listener' AND t.value = sqlc.arg(listener_id)::text)
ORDER BY m.created_at, m.id
LIMIT 1;

-- name: SetMonitorStatus :exec
UPDATE monitors SET status = $2, updated_at = now() WHERE id = $1;

-- name: ReleaseDiscoveryScanLease :exec
UPDATE discovery_sources SET scan_locked_until = NULL WHERE id = $1;

-- name: ListDiscoveryExternalIDsForRotation :many
SELECT id, external_id_enc FROM discovery_sources WHERE external_id_enc IS NOT NULL ORDER BY id;

-- name: UpdateDiscoveryExternalIDCiphertext :exec
UPDATE discovery_sources SET external_id_enc = $2 WHERE id = $1;
