<script lang="ts">
  import { untrack } from 'svelte';
  import PageHeader from '../../components/PageHeader.svelte';
  import Pagination from '../../components/Pagination.svelte';
  import { discoveryStore } from '#lib/stores/discovery.svelte.ts';
  import { formatDate } from '#lib/format.ts';
  import { t } from '#lib/i18n/index.ts';

  let page = $state(1);

  function load(p: number = page) {
    page = p;
    return discoveryStore.fetchSources(p);
  }

  $effect(() => {
    untrack(() => load(1));
  });

  const linkBtn =
    'inline-flex min-h-10 items-center rounded-md bg-brand-600 px-4 py-2 text-sm font-medium text-white';

  function counts(source: { resource_counts: Partial<Record<string, number>> }): string {
    return (['new', 'monitored', 'ignored', 'vanished'] as const)
      .filter((s) => (source.resource_counts?.[s] ?? 0) > 0)
      .map((s) => `${t(`discovery.state.${s}`)}: ${source.resource_counts[s]}`)
      .join(' · ');
  }
</script>

<section class="space-y-6">
  <PageHeader eyebrow={t('nav.discovery')} title={t('discovery.title')} description={t('discovery.subtitle')}>
    {#snippet actions()}
      <a href="/discovery/create" class={linkBtn}>{t('discovery.create')}</a>
    {/snippet}
  </PageHeader>

  {#if discoveryStore.loading}
    <div class="rounded-xl border border-[var(--color-border)] bg-surface p-12 text-center" data-testid="loading-state">
      <span class="text-sm text-secondary">{t('common.loading')}</span>
    </div>
  {:else if discoveryStore.error}
    <div class="rounded-xl border border-[var(--color-error)] p-6 text-center" data-testid="error-state">
      <p class="text-sm text-[var(--color-error)]">{t('discovery.loadFailed')}</p>
      <button type="button" class="mt-3 min-h-10 rounded-md border border-[var(--color-border)] px-4 py-2 text-sm text-primary" onclick={() => load()}>{t('common.retry')}</button>
    </div>
  {:else if discoveryStore.total === 0}
    <div class="rounded-xl border border-dashed border-[var(--color-border)] bg-surface p-12 text-center" data-testid="empty-state">
      <p class="text-secondary">{t('discovery.empty')}</p>
      <a href="/discovery/create" class="mt-3 inline-block text-sm font-medium text-[var(--color-brand-primary)] underline">{t('discovery.create')}</a>
    </div>
  {:else}
    <div class="overflow-x-auto rounded-xl border border-[var(--color-border)] bg-surface" data-testid="discovery-list">
      <table class="w-full text-start text-sm">
        <thead class="text-xs text-secondary">
          <tr>
            <th scope="col" class="p-3 text-start">{t('discovery.form.name')}</th>
            <th scope="col" class="p-3 text-start">{t('discovery.form.mode')}</th>
            <th scope="col" class="p-3 text-start">{t('discovery.lastScan')}</th>
            <th scope="col" class="p-3 text-start">{t('discovery.resources.title')}</th>
          </tr>
        </thead>
        <tbody>
          {#each discoveryStore.sources as source (source.id)}
            <tr class="border-t border-[var(--color-border)]">
              <td class="p-3">
                <a class="font-medium text-[var(--color-brand-primary)] underline" href={`/discovery/${encodeURIComponent(source.id)}`}>{source.name}</a>
                {#if !source.enabled}<span class="ms-2 text-xs text-secondary">{t('common.paused')}</span>{/if}
                {#if source.scanning}<span class="ms-2 text-xs text-secondary">{t('discovery.scanning')}</span>{/if}
              </td>
              <td class="p-3">{t(`discovery.mode.${source.mode}`)}</td>
              <td class="p-3">
                {#if source.last_scan_status}
                  <span>{t(`discovery.scanStatus.${source.last_scan_status}`)}</span>
                  {#if source.last_scan_at}<span class="text-xs text-secondary"> · {formatDate(source.last_scan_at)}</span>{/if}
                {:else}
                  <span class="text-secondary">{t('discovery.neverScanned')}</span>
                {/if}
              </td>
              <td class="p-3 text-xs text-secondary">{counts(source)}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
    {#if discoveryStore.totalPages > 1}
      <Pagination {page} totalPages={discoveryStore.totalPages} onPageChange={load} />
    {/if}
  {/if}
</section>
