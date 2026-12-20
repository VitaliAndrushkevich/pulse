import type { CheckTimings, HistoryPoint } from '#lib/types.ts';

export interface Phase {
  key: keyof CheckTimings;
  /** i18n key */
  label: string;
  color: string;
}

/** Stack order, bottom to top. */
export const PHASES: Phase[] = [
  { key: 'dns_ms', label: 'monitors.detail.breakdown.dns', color: '#8b5cf6' },
  { key: 'connect_ms', label: 'monitors.detail.breakdown.connect', color: '#f59e0b' },
  { key: 'tls_ms', label: 'monitors.detail.breakdown.tls', color: '#10b981' },
  { key: 'ttfb_ms', label: 'monitors.detail.breakdown.ttfb', color: '#3b82f6' },
  { key: 'transfer_ms', label: 'monitors.detail.breakdown.transfer', color: '#ec4899' }
];

/** Phases present in the timings object, in stack order. */
export function phaseEntries(
  t?: CheckTimings | null
): { key: keyof CheckTimings; label: string; value: number; color: string }[] {
  if (!t) return [];
  return PHASES.filter((p) => typeof t[p.key] === 'number').map((p) => ({
    key: p.key,
    label: p.label,
    color: p.color,
    value: t[p.key] as number
  }));
}

export function hasTimings(points: HistoryPoint[]): boolean {
  return points.some((p) => phaseEntries(p.timings).length > 0);
}

/** Phases that appear in at least one point. */
export function usedPhases(points: HistoryPoint[]): Phase[] {
  return PHASES.filter((ph) => points.some((p) => typeof p.timings?.[ph.key] === 'number'));
}

/**
 * Build uPlot data for a stacked area: [x, cum1, cum2, ...] where cumN is the running
 * sum of the first N phases; plus the raw per-phase values for tooltips.
 * Points without timings are dropped. Missing phases count as 0.
 */
export function buildStackedData(points: HistoryPoint[], phases: Phase[]) {
  const sorted = points
    .filter((p) => phaseEntries(p.timings).length > 0)
    .sort((a, b) => new Date(a.checked_at).getTime() - new Date(b.checked_at).getTime());
  const x = sorted.map((p) => Math.floor(new Date(p.checked_at).getTime() / 1000));
  const raw = sorted.map((p) => phases.map((ph) => p.timings?.[ph.key] ?? 0));
  const cols: number[][] = phases.map(() => []);
  for (const row of raw) {
    let acc = 0;
    row.forEach((v, i) => {
      acc += v;
      cols[i].push(acc);
    });
  }
  return { data: [x, ...cols] as [number[], ...number[][]], raw };
}
