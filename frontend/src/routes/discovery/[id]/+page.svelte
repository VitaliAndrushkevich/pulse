<script lang="ts">
  import { untrack } from 'svelte';
  import PageHeader from '../../../components/PageHeader.svelte';
  import Pagination from '../../../components/Pagination.svelte';
  import SelectField from '../../../components/SelectField.svelte';
  import DiscoveryResourcesTable from '../../../components/DiscoveryResourcesTable.svelte';
  import { page as routePage } from '$app/state';
  import { goto } from '$app/navigation';
  import {
    getDiscoverySource, listDiscoveryResources, scanDiscoverySource, testDiscoverySource,
    deleteDiscoverySource, importDiscoveryResources, ignoreDiscoveryResources, unignoreDiscoveryResources,
  } from '#lib/api.ts';
  import { discoveryErrorKey } from '#lib/discovery.ts';
  import { toastStore } from '#lib/stores/toast.svelte.ts';
  import { formatDate } from '#lib/format.ts';
  import { t } from '#lib/i18n/index.ts';
  import type { DiscoverySource, DiscoveredResource, DiscoveryResourceState } from '#lib/types.ts';

  const LIMIT = 100; // matches the server's 100-id import/ignore cap

  let source = $state<DiscoverySource | null>(null);
  let loading = $state(true);
  let notFound = $state(false);
  let loadError = $state<string | null>(null);

  let resources = $state<DiscoveredResource[]>([]);
  let resourcesError = $state<string | null>(null);
  let stateFilter = $state<'' | DiscoveryResourceState>('');
  let resPage = $state(1);
  let resTotalPages = $state(1);
  let selected = $state<string[]>([]);

  let actionError = $state<string | null>(null);
  let busy = $state(false);
  let testResult = $state<string | null>(null);
  let testArn = $state<string | null>(null);
  let confirmingDelete = $state(false);

  let sourceId = $derived(routePage.params.id ?? '');

  const btn = 'min-h-10 rounded-md border border-[var(--color-border)] bg-surface px-4 py-2 text-sm font-medium text-primary disabled:opacity-50';

  async function loadSource() {
    loading = true;
    notFound = false;
    loadError = null;
    try {
      source = await getDiscoverySource(sourceId);
    } catch (err: unknown) {
      if ((err as { statusCode?: number })?.statusCode === 404) notFound = true;
      else loadError = t(discoveryErrorKey(err));
    } finally {
      loading = false;
    }
  }

  async function loadResources() {
    resourcesError = null;
    try {
      const result = await listDiscoveryResources(sourceId, {
        ...(stateFilter ? { state: stateFilter } : {}),
        page: resPage,
        limit: LIMIT,
      });
      resources = result.data;
      resTotalPages = result.total_pages;
      selected = [];
    } catch (err: unknown) {
      resourcesError = t(discoveryErrorKey(err));
    }
  }

  async function refresh() {
    await Promise.all([loadSource(), loadResources()]);
  }

  function changeFilter() {
    resPage = 1;
    void loadResources();
  }

  function toggle(id: string) {
    selected = selected.includes(id) ? selected.filter((s) => s !== id) : [...selected, id];
  }

  function toggleAll() {
    const ids = resources.filter((r) => r.state === 'new' || r.state === 'ignored').map((r) => r.id);
    selected = ids.every((id) => selected.includes(id)) ? [] : ids;
  }

  async function run(action: () => Promise<void>) {
    busy = true;
    actionError = null;
    try {
      await action();
    } catch (err: unknown) {
      actionError = t(discoveryErrorKey(err));
    } finally {
      busy = false;
    }
  }

  const scanNow = () => run(async () => {
    await scanDiscoverySource(sourceId);
    if (source) source = { ...source, scanning: true };
    toastStore.addToast({ type: 'success', message: t('discovery.scanStarted'), persistent: false });
  });

  const testNow = () => run(async () => {
    const result = await testDiscoverySource(sourceId);
    testResult = t('discovery.testOk', { account: result.account_id });
    testArn = t('discovery.testArn', { arn: result.arn });
  });

  const importSelected = () => run(async () => {
    const result = await importDiscoveryResources(sourceId, selected);
    toastStore.addToast({ type: 'success', message: t('discovery.resources.imported', { count: result.created.length }), persistent: false });
    if (result.skipped.length > 0) {
      toastStore.addToast({ type: 'info', message: t('discovery.resources.importSkipped', { count: result.skipped.length }), persistent: false });
    }
    await refresh();
  });

  // The API only moves new -> ignored and ignored -> new; other rows are no-ops.
  let selectedRows = $derived(resources.filter((r) => selected.includes(r.id)));
  let ignorable = $derived(selectedRows.filter((r) => r.state === 'new').map((r) => r.id));
  let unignorable = $derived(selectedRows.filter((r) => r.state === 'ignored').map((r) => r.id));

  const ignoreSelected = () => run(async () => {
    await ignoreDiscoveryResources(sourceId, ignorable);
    await refresh();
  });

  const unignoreSelected = () => run(async () => {
    await unignoreDiscoveryResources(sourceId, unignorable);
    await refresh();
  });

  const confirmDelete = () => run(async () => {
    await deleteDiscoverySource(sourceId);
    await goto('/discovery');
  });

  // While a scan runs, poll so the page picks up its result.
  $effect(() => {
    if (!source?.scanning) return;
    const timer = setInterval(() => void refresh(), 5000);
    return () => clearInterval(timer);
  });

  $effect(() => {
    sourceId;
    untrack(() => {
      void loadSource();
      void loadResources();
    });
  });
</script>

<section class="space-y-6">
  {#if loading && !source}
    <div class="rounded-xl border border-[var(--color-border)] bg-surface p-12 text-center text-sm text-secondary" data-testid="loading-state">{t('common.loading')}</div>
  {:else if notFound}
    <div class="rounded-xl border border-[var(--color-border)] bg-surface p-12 text-center" data-testid="not-found-state">
      <p class="text-lg font-medium text-primary">{t('discovery.notFoundTitle')}</p>
      <a href="/discovery" class="mt-4 inline-block text-sm text-[var(--color-brand-primary)] underline">{t('discovery.notFoundAction')}</a>
    </div>
  {:else if loadError}
    <div class="rounded-xl border border-[var(--color-error)] p-6 text-center" data-testid="error-state">
      <p class="text-sm text-[var(--color-error)]">{loadError}</p>
      <button type="button" class={btn} onclick={refresh}>{t('common.retry')}</button>
    </div>
  {:else if source}
    <PageHeader eyebrow={t('nav.discovery')} title={source.name} description={t('discovery.detailSubtitle')}>
      {#snippet actions()}
        <div class="flex flex-wrap gap-2">
          <button type="button" class={btn} disabled={busy || !!source?.scanning} onclick={scanNow}>{t('discovery.scanNow')}</button>
          <button type="button" class={btn} disabled={busy} onclick={testNow}>{t('discovery.test')}</button>
          <a class={`${btn} inline-flex items-center`} href={`/discovery/${encodeURIComponent(sourceId)}/edit`}>{t('discovery.editAction')}</a>
          <button type="button" class={btn} disabled={busy} onclick={() => (confirmingDelete = true)}>{t('discovery.delete')}</button>
        </div>
      {/snippet}
    </PageHeader>

    {#if actionError}
      <div role="alert" class="rounded-md border border-[var(--color-error)] px-4 py-2 text-sm text-[var(--color-error)]">{actionError}</div>
    {/if}
    {#if testResult}
      <p class="text-sm text-[var(--color-success)]">{testResult}</p>
      {#if testArn}<p class="break-all font-mono text-xs text-secondary">{testArn}</p>{/if}
    {/if}

    {#if confirmingDelete}
      <div class="rounded-xl border border-[var(--color-error)] p-4" data-testid="delete-confirm">
        <p class="text-sm text-primary">{t('discovery.deleteDescription', { name: source.name })}</p>
        <div class="mt-3 flex gap-2">
          <button type="button" class={btn} disabled={busy} onclick={() => (confirmingDelete = false)}>{t('common.cancel')}</button>
          <button type="button" class="min-h-10 rounded-md bg-[var(--color-error)] px-4 py-2 text-sm font-medium text-white disabled:opacity-50" disabled={busy} onclick={confirmDelete}>{t('discovery.deleteConfirm')}</button>
        </div>
      </div>
    {/if}

    <dl class="pulse-panel grid grid-cols-1 gap-4 p-5 text-sm sm:grid-cols-4">
      <div>
        <dt class="text-xs text-secondary">{t('discovery.form.mode')}</dt>
        <dd class="text-primary">{t(`discovery.mode.${source.mode}`)}{#if !source.enabled} · {t('common.paused')}{/if}</dd>
      </div>
      <div>
        <dt class="text-xs text-secondary">{t('discovery.form.regions')}</dt>
        <dd class="text-primary">{source.regions.join(', ')}</dd>
      </div>
      <div data-testid="disc-allow-host-tag">
        <dt class="text-xs text-secondary">{t('discovery.hostTagLabel')}</dt>
        <dd class="text-primary">{t(source.allow_host_tag ? 'discovery.hostTagOn' : 'discovery.hostTagOff')}</dd>
      </div>
      <div>
        <dt class="text-xs text-secondary">{t('discovery.lastScan')}</dt>
        <dd class="text-primary">
          {#if source.last_scan_status}
            <span>{t(`discovery.scanStatus.${source.last_scan_status}`)}</span>
            <span class="text-xs text-secondary"> · {formatDate(source.last_scan_at)}</span>
          {:else}
            {t('discovery.neverScanned')}
          {/if}
          {#if source.scanning}<span class="ms-2 text-xs text-[var(--color-brand-primary)]">{t('discovery.scanning')}</span>{/if}
        </dd>
        {#if source.last_scan_error}
          <dd class="mt-1 text-xs text-[var(--color-warning)]">{source.last_scan_error}</dd>
        {/if}
      </div>
    </dl>

    <div class="flex flex-wrap items-end justify-between gap-3">
      <h2 class="text-lg font-semibold text-primary">{t('discovery.resources.title')}</h2>
      <div class="flex flex-wrap items-end gap-2">
        <div>
          <label for="disc-state-filter" class="block text-xs text-secondary">{t('discovery.resources.stateFilter')}</label>
          <SelectField id="disc-state-filter" data-testid="disc-state-filter" bind:value={stateFilter} onchange={changeFilter} class="w-44">
            <option value="">{t('discovery.state.all')}</option>
            <option value="new">{t('discovery.state.new')}</option>
            <option value="monitored">{t('discovery.state.monitored')}</option>
            <option value="ignored">{t('discovery.state.ignored')}</option>
            <option value="vanished">{t('discovery.state.vanished')}</option>
          </SelectField>
        </div>
        <button type="button" class={btn} disabled={busy || selected.length === 0} onclick={importSelected}>{t('discovery.resources.import')}</button>
        <button type="button" class={btn} disabled={busy || ignorable.length === 0} onclick={ignoreSelected}>{t('discovery.resources.ignore')}</button>
        <button type="button" class={btn} disabled={busy || unignorable.length === 0} onclick={unignoreSelected}>{t('discovery.resources.unignore')}</button>
      </div>
    </div>

    {#if resourcesError}
      <p role="status" class="text-sm text-[var(--color-error)]">{resourcesError}</p>
    {:else if resources.length === 0}
      <div class="rounded-xl border border-dashed border-[var(--color-border)] bg-surface p-8 text-center text-secondary" data-testid="resources-empty">{t('discovery.resources.empty')}</div>
    {:else}
      <DiscoveryResourcesTable {resources} {selected} onToggle={toggle} onToggleAll={toggleAll} />
    {/if}

    {#if resTotalPages > 1}
      <Pagination page={resPage} totalPages={resTotalPages} onPageChange={(p) => { resPage = p; void loadResources(); }} />
    {/if}
  {/if}
</section>
