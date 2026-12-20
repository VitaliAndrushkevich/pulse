-- name: CreateCheckResult :one
INSERT INTO check_results (monitor_id, checked_at, state, latency_ms, status_code, error, ssl_days_remaining, timings)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING *;

-- name: ListCheckResultsByMonitor :many
SELECT * FROM check_results
WHERE monitor_id = $1
ORDER BY checked_at DESC
LIMIT $2 OFFSET $3;

-- name: CountCheckResultsByMonitor :one
SELECT COUNT(*) FROM check_results WHERE monitor_id = $1;

-- name: GetLatestCheckResult :one
SELECT * FROM check_results
WHERE monitor_id = $1
ORDER BY checked_at DESC
LIMIT 1;

-- name: DeleteOldCheckResults :exec
DELETE FROM check_results
WHERE monitor_id = $1
  AND checked_at < $2;

-- name: GetMonitorUptimeStats :one
SELECT
  COUNT(*) AS total_checks,
  COUNT(*) FILTER (WHERE state = 'up') AS up_checks,
  COALESCE(AVG(latency_ms) FILTER (WHERE state = 'up'), 0)::INTEGER AS avg_latency_ms
FROM check_results
WHERE monitor_id = $1
  AND checked_at >= $2;

-- name: GetLatestSSLDaysRemaining :one
SELECT ssl_days_remaining FROM check_results
WHERE monitor_id = $1
  AND ssl_days_remaining IS NOT NULL
ORDER BY checked_at DESC
LIMIT 1;

-- name: GetMonitorTimingsP95 :one
-- p95 per phase as a JSON object; phases never observed in the window are omitted.
SELECT COALESCE(jsonb_strip_nulls(jsonb_build_object(
  'dns_ms',      round(percentile_cont(0.95) WITHIN GROUP (ORDER BY (timings->>'dns_ms')::numeric)      FILTER (WHERE timings ? 'dns_ms'))::int,
  'connect_ms',  round(percentile_cont(0.95) WITHIN GROUP (ORDER BY (timings->>'connect_ms')::numeric)  FILTER (WHERE timings ? 'connect_ms'))::int,
  'tls_ms',      round(percentile_cont(0.95) WITHIN GROUP (ORDER BY (timings->>'tls_ms')::numeric)      FILTER (WHERE timings ? 'tls_ms'))::int,
  'ttfb_ms',     round(percentile_cont(0.95) WITHIN GROUP (ORDER BY (timings->>'ttfb_ms')::numeric)     FILTER (WHERE timings ? 'ttfb_ms'))::int,
  'transfer_ms', round(percentile_cont(0.95) WITHIN GROUP (ORDER BY (timings->>'transfer_ms')::numeric) FILTER (WHERE timings ? 'transfer_ms'))::int
)), '{}'::jsonb)::jsonb AS p95
FROM check_results
WHERE monitor_id = $1
  AND checked_at >= $2
  AND timings IS NOT NULL;
