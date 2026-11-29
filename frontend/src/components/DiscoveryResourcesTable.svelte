<script lang="ts">
  import { t } from '#lib/i18n/index.ts';
  import type { DiscoveredResource, PreviewResource } from '#lib/types.ts';

  interface Props {
    /** Stored resources, or preview rows (no id/state) when `selectable` is false. */
    resources: (DiscoveredResource | PreviewResource)[];
    selected?: string[];
    onToggle?: (id: string) => void;
    onToggleAll?: () => void;
    /** Hide checkboxes (preview mode). */
    selectable?: boolean;
  }

  let { resources, selected = [], onToggle = () => {}, onToggleAll = () => {}, selectable = true }: Props = $props();

  const stored = (r: DiscoveredResource | PreviewResource): r is DiscoveredResource => 'id' in r;
  const rowKey = (r: DiscoveredResource | PreviewResource): string => (stored(r) ? r.id : r.listener_arn);
  const actionable = (r: DiscoveredResource | PreviewResource): r is DiscoveredResource =>
    stored(r) && (r.state === 'new' || r.state === 'ignored');
  let actionableIds = $derived(resources.filter(actionable).map((r) => r.id));
  let allSelected = $derived(actionableIds.length > 0 && actionableIds.every((id) => selected.includes(id)));
</script>

<div class="overflow-x-auto rounded-xl border border-[var(--color-border)] bg-surface">
  <table class="w-full text-start text-sm">
    <thead class="text-xs text-secondary">
      <tr>
        {#if selectable}
          <th scope="col" class="w-10 p-3 text-start">
            <input type="checkbox" aria-label={t('discovery.resources.selectAll')} checked={allSelected} disabled={actionableIds.length === 0} onchange={() => onToggleAll()} />
          </th>
        {/if}
        <th scope="col" class="p-3 text-start">{t('discovery.resources.name')}</th>
        <th scope="col" class="p-3 text-start">{t('discovery.resources.region')}</th>
        <th scope="col" class="p-3 text-start">{t('discovery.resources.listener')}</th>
        <th scope="col" class="p-3 text-start">{t('discovery.resources.scheme')}</th>
        <th scope="col" class="p-3 text-start">{t('discovery.resources.state')}</th>
        <th scope="col" class="p-3 text-start">{t('discovery.resources.monitor')}</th>
      </tr>
    </thead>
    <tbody>
      {#each resources as r (rowKey(r))}
        <tr class="border-block-start border-t border-[var(--color-border)]">
          {#if selectable}
            <td class="p-3">
              {#if actionable(r)}
                <input
                  type="checkbox"
                  aria-label={t('discovery.resources.select', { name: r.lb_name })}
                  checked={selected.includes(r.id)}
                  onchange={() => onToggle(r.id)}
                />
              {/if}
            </td>
          {/if}
          <td class="p-3 text-primary">{r.lb_name}</td>
          <td class="p-3">{r.region}</td>
          <td class="p-3">{r.protocol}:{r.port}</td>
          <td class="p-3">{r.scheme ? t(`discovery.scheme.${r.scheme}`) : ''}</td>
          <td class="p-3">{stored(r) && r.state ? t(`discovery.state.${r.state}`) : ''}</td>
          <td class="p-3">
            {#if stored(r) && r.monitor_id}
              <a class="text-[var(--color-brand-primary)] underline" href={`/monitors/${encodeURIComponent(r.monitor_id)}`}>{t('discovery.resources.openMonitor')}</a>
            {:else if !stored(r) && r.monitor}
              <span class="break-all font-mono text-xs">{r.monitor.target}</span>
            {/if}
          </td>
        </tr>
      {/each}
    </tbody>
  </table>
</div>
