<script lang="ts">
  import { untrack } from 'svelte';
  import EditorPage from '../../../../components/EditorPage.svelte';
  import DiscoverySourceForm from '../../../../components/DiscoverySourceForm.svelte';
  import { page } from '$app/state';
  import { goto } from '$app/navigation';
  import { getDiscoverySource, updateDiscoverySource, previewDiscoverySource } from '#lib/api.ts';
  import { discoveryErrorKey } from '#lib/discovery.ts';
  import type { DiscoverySource, DiscoverySourceInput } from '#lib/types.ts';
  import { t } from '#lib/i18n/index.ts';

  let source = $state<DiscoverySource | null>(null);
  let loading = $state(true);
  let error = $state<string | null>(null);
  let notFound = $state(false);

  let sourceId = $derived(page.params.id ?? '');

  async function fetchData() {
    loading = true;
    error = null;
    notFound = false;
    try {
      source = await getDiscoverySource(sourceId);
    } catch (err: unknown) {
      if ((err as { statusCode?: number })?.statusCode === 404) notFound = true;
      else error = t(discoveryErrorKey(err));
    } finally {
      loading = false;
    }
  }

  async function handleSubmit(values: DiscoverySourceInput) {
    await updateDiscoverySource(sourceId, values);
    await goto(`/discovery/${encodeURIComponent(sourceId)}`);
  }

  $effect(() => {
    sourceId;
    untrack(() => fetchData());
  });
</script>

<EditorPage eyebrow={t('nav.discovery')} title={t('discovery.edit')}>
  {#if loading}
    <div class="p-12 text-center text-sm text-secondary" data-testid="loading-state">{t('common.loading')}</div>
  {:else if notFound}
    <div class="rounded-xl border border-[var(--color-border)] bg-surface p-12 text-center" data-testid="not-found-state">
      <p class="text-lg font-medium text-primary">{t('discovery.notFoundTitle')}</p>
      <a href="/discovery" class="mt-4 inline-block text-sm text-[var(--color-brand-primary)] underline">{t('discovery.notFoundAction')}</a>
    </div>
  {:else if error}
    <div class="rounded-xl border border-[var(--color-error)] p-6 text-center" data-testid="error-state">
      <p class="text-sm text-[var(--color-error)]">{error}</p>
      <button type="button" class="mt-3 min-h-10 rounded-md border border-[var(--color-border)] px-4 py-2 text-sm text-primary" onclick={fetchData}>{t('common.retry')}</button>
    </div>
  {:else if source}
    <DiscoverySourceForm
      mode="edit"
      initial={source}
      onSubmit={handleSubmit}
      onPreview={previewDiscoverySource}
      onCancel={() => goto(`/discovery/${encodeURIComponent(sourceId)}`)}
    />
  {/if}
</EditorPage>
