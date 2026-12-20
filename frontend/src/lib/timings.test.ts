import { describe, it, expect } from 'vitest';
import { PHASES, phaseEntries, hasTimings, usedPhases, buildStackedData } from '#lib/timings.ts';
import type { HistoryPoint } from '#lib/types.ts';

function pt(checked_at: string, timings?: HistoryPoint['timings']): HistoryPoint {
  return {
    state: 'up',
    latency_ms: 10,
    status_code: 200,
    error: null,
    ssl_days_remaining: null,
    checked_at,
    timings
  };
}

describe('timings helpers', () => {
  it('phaseEntries returns only present phases in stack order', () => {
    const e = phaseEntries({ ttfb_ms: 5, dns_ms: 2 });
    expect(e.map((x) => x.key)).toEqual(['dns_ms', 'ttfb_ms']);
    expect(phaseEntries(undefined)).toEqual([]);
  });

  it('hasTimings is false without timings', () => {
    expect(hasTimings([pt('2026-01-01T00:00:00Z'), pt('2026-01-01T00:01:00Z', {})])).toBe(false);
    expect(hasTimings([pt('2026-01-01T00:00:00Z', { dns_ms: 1 })])).toBe(true);
  });

  it('usedPhases skips phases absent everywhere', () => {
    const used = usedPhases([pt('2026-01-01T00:00:00Z', { connect_ms: 3 })]);
    expect(used.map((p) => p.key)).toEqual(['connect_ms']);
  });

  it('buildStackedData accumulates, sorts, and treats missing phases as 0', () => {
    const pts = [
      pt('2026-01-01T00:01:00Z', { dns_ms: 1, ttfb_ms: 4 }),
      pt('2026-01-01T00:00:00Z', { dns_ms: 2, connect_ms: 3, ttfb_ms: 5 }),
      pt('2026-01-01T00:02:00Z')
    ];
    const phases = PHASES.filter((p) => ['dns_ms', 'connect_ms', 'ttfb_ms'].includes(p.key));
    const { data, raw } = buildStackedData(pts, phases);
    expect(data[0]).toHaveLength(2);
    expect(data[1]).toEqual([2, 1]);
    expect(data[2]).toEqual([5, 1]);
    expect(data[3]).toEqual([10, 5]);
    expect(raw[1]).toEqual([1, 0, 4]);
  });
});
