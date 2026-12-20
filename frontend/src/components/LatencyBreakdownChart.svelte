<script lang="ts">
  import { onMount, onDestroy } from 'svelte';
  import uPlot from 'uplot';
  import 'uplot/dist/uPlot.min.css';
  import type { HistoryPoint, CheckTimings } from '#lib/types.ts';
  import { formatLatency } from '#lib/format.ts';
  import { t } from '#lib/i18n/index.ts';
  import { buildStackedData, hasTimings, usedPhases, phaseEntries } from '#lib/timings.ts';

  interface Props {
    points?: HistoryPoint[];
    p95?: CheckTimings;
  }

  let { points = [], p95 }: Props = $props();

  let container: HTMLElement | undefined = $state(undefined);
  let chart: uPlot | null = null;
  let tip = $state<{
    x: number;
    y: number;
    time: string;
    rows: { label: string; color: string; value: string }[];
  } | null>(null);

  let show = $derived(hasTimings(points));
  let phases = $derived(usedPhases(points));
  let p95Entries = $derived(phaseEntries(p95));

  function destroy() {
    chart?.destroy();
    chart = null;
    tip = null;
  }

  function create() {
    destroy();
    if (!container || !show) return;
    const { data, raw } = buildStackedData(points, phases);
    if (data[0].length === 0) return;

    const styles = getComputedStyle(document.documentElement);
    const axisStroke = styles.getPropertyValue('--color-text-muted').trim() || '#64748b';
    const gridStroke = styles.getPropertyValue('--color-border').trim() || '#e2e8f0';

    const series: uPlot.Series[] = [
      {},
      ...phases.map((ph, i) => ({
        label: t(ph.label),
        stroke: ph.color,
        width: 1,
        // lowest phase fills down to the axis; the others fill via bands
        fill: i === 0 ? ph.color + '99' : undefined,
        points: { show: false }
      }))
    ];
    const bands: uPlot.Band[] = phases
      .slice(1)
      .map((ph, i) => ({ series: [i + 2, i + 1], fill: ph.color + '99' }));

    chart = new uPlot(
      {
        width: container.clientWidth || 600,
        height: 250,
        padding: [16, 8, 0, 8],
        series,
        bands,
        legend: { show: false },
        axes: [
          { stroke: axisStroke, grid: { stroke: gridStroke + '40' }, font: '12px system-ui, sans-serif' },
          {
            stroke: axisStroke,
            grid: { stroke: gridStroke + '40' },
            font: '12px system-ui, sans-serif',
            size: 64,
            values: (_u: uPlot, splits: number[]) =>
              splits.map((v) => (v == null ? '' : formatLatency(v)))
          }
        ],
        scales: { x: { time: true }, y: { auto: true, range: (_u, _min, max) => [0, max || 1] } },
        cursor: { drag: { x: false, y: false } },
        hooks: {
          setCursor: [
            (u: uPlot) => {
              const idx = u.cursor.idx;
              if (idx == null || !u.data[0] || idx >= u.data[0].length) {
                tip = null;
                return;
              }
              tip = {
                x: u.cursor.left ?? 0,
                y: u.cursor.top ?? 0,
                time: new Date(u.data[0][idx] * 1000).toLocaleString(),
                rows: phases.map((ph, i) => ({
                  label: t(ph.label),
                  color: ph.color,
                  value: formatLatency(raw[idx][i])
                }))
              };
            }
          ]
        }
      },
      data as uPlot.AlignedData,
      container
    );
  }

  let ro: ResizeObserver | null = null;
  onMount(() => {
    if (container) {
      ro = new ResizeObserver(
        () => chart && container && chart.setSize({ width: container.clientWidth, height: 250 })
      );
      ro.observe(container);
    }
  });
  onDestroy(() => {
    destroy();
    ro?.disconnect();
  });

  $effect(() => {
    points;
    container;
    queueMicrotask(create);
  });
</script>

{#if show}
  <div class="rounded-xl border border-[var(--color-border)] bg-surface p-5" data-testid="latency-breakdown">
    <h2 class="mb-4 text-sm font-semibold text-primary">{t('monitors.detail.breakdown.title')}</h2>
    <div class="relative">
      <div bind:this={container} class="w-full"></div>
      {#if tip}
        <div
          class="pointer-events-none absolute z-20 rounded border border-[var(--color-border)] bg-[var(--color-bg-surface)] px-2 py-1 text-sm shadow-md"
          style="left: {tip.x + 12}px; top: {tip.y - 10}px;"
          data-testid="breakdown-tooltip"
        >
          <div class="font-mono">{tip.time}</div>
          {#each tip.rows as r (r.label)}
            <div class="flex items-center gap-1.5">
              <span class="inline-block h-2 w-2 rounded-full" style="background:{r.color}"></span>{r.label}: {r.value}
            </div>
          {/each}
        </div>
      {/if}
    </div>
    <ul
      class="mt-3 flex flex-wrap items-center justify-center gap-x-5 gap-y-1 text-sm text-secondary"
      data-testid="breakdown-legend"
    >
      {#each phases as ph (ph.key)}
        <li class="flex items-center gap-1.5">
          <span class="inline-block h-2.5 w-2.5 rounded-full" style="background:{ph.color}"></span>{t(ph.label)}
        </li>
      {/each}
    </ul>
    {#if p95Entries.length > 0}
      <p class="mt-2 text-center text-xs text-[var(--color-text-muted)]" data-testid="breakdown-p95">
        {t('monitors.detail.breakdown.p95')}:
        {#each p95Entries as e, i (e.key)}{i > 0 ? ' · ' : ' '}{t(e.label)} {formatLatency(e.value)}{/each}
      </p>
    {/if}
  </div>
{/if}
