-- Overlapping checks could open several incidents for one monitor and resolve only one,
-- leaving stale open rows that inflated incident durations in notifications.

-- 1. Open incidents of monitors that are not down are stale: close them.
UPDATE incidents i
SET resolved_at = GREATEST(i.started_at, COALESCE(m.last_checked_at, now()))
FROM monitors m
WHERE i.monitor_id = m.id
  AND i.resolved_at IS NULL
  AND m.state <> 'down';

-- 2. Keep only the earliest open incident per monitor; close the duplicates with zero length.
UPDATE incidents i
SET resolved_at = i.started_at
WHERE i.resolved_at IS NULL
  AND EXISTS (
    SELECT 1 FROM incidents o
    WHERE o.monitor_id = i.monitor_id
      AND o.resolved_at IS NULL
      AND (o.started_at, o.id) < (i.started_at, i.id)
  );

-- 3. Enforce at most one open incident per monitor.
CREATE UNIQUE INDEX idx_incidents_one_open_per_monitor ON incidents (monitor_id)
    WHERE resolved_at IS NULL;
