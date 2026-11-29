<script lang="ts">
  import EditorPage from '../../../components/EditorPage.svelte';
  import DiscoverySourceForm from '../../../components/DiscoverySourceForm.svelte';
  import { goto } from '$app/navigation';
  import { createDiscoverySource, previewDiscoverySource } from '#lib/api.ts';
  import type { DiscoverySourceInput } from '#lib/types.ts';
  import { t } from '#lib/i18n/index.ts';

  async function handleSubmit(values: DiscoverySourceInput) {
    const created = await createDiscoverySource(values);
    await goto(`/discovery/${encodeURIComponent(created.id)}`);
  }
</script>

<EditorPage eyebrow={t('nav.discovery')} title={t('discovery.create')}>
  <DiscoverySourceForm
    mode="create"
    onSubmit={handleSubmit}
    onPreview={previewDiscoverySource}
    onCancel={() => goto('/discovery')}
  />
</EditorPage>
