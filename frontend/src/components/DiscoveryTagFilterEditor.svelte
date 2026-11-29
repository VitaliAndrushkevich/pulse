<script lang="ts">
  import { t } from '#lib/i18n/index.ts';
  import { MAX_TAG_FILTERS, type TagRow } from '#lib/discovery.ts';

  interface Props {
    rows: TagRow[];
    legend: string;
    addLabel: string;
    hint?: string;
    error?: string | null;
  }

  let { rows = $bindable(), legend, addLabel, hint, error = null }: Props = $props();

  const inputClass =
    'block min-h-10 w-full rounded-md border border-[var(--color-border)] bg-surface px-3 py-2 text-sm text-primary';

  function add() {
    if (rows.length < MAX_TAG_FILTERS) rows = [...rows, { key: '', raw: '' }];
  }

  function remove(index: number) {
    rows = rows.filter((_, i) => i !== index);
  }
</script>

<fieldset class="space-y-2">
  <legend class="text-sm font-medium text-primary">{legend}</legend>
  {#if hint}<p class="text-xs text-secondary">{hint}</p>{/if}
  {#each rows as row, index (index)}
    <div class="grid grid-cols-1 items-center gap-2 sm:grid-cols-[1fr_2fr_auto]">
      <input type="text" class={inputClass} aria-label={t('discovery.tags.key')} placeholder={t('discovery.tags.key')} maxlength="128" bind:value={row.key} />
      <input type="text" class={inputClass} aria-label={t('discovery.tags.values')} placeholder={t('discovery.tags.valuesHint')} bind:value={row.raw} />
      <button
        type="button"
        class="min-h-10 rounded-md border border-[var(--color-border)] px-3 py-2 text-sm text-primary"
        aria-label={t('discovery.tags.remove')}
        onclick={() => remove(index)}
      >{t('common.remove')}</button>
    </div>
  {/each}
  {#if error}<p class="text-xs text-[var(--color-error)]">{error}</p>{/if}
  <button
    type="button"
    class="min-h-10 rounded-md border border-[var(--color-border)] px-3 py-2 text-sm text-primary disabled:opacity-50"
    disabled={rows.length >= MAX_TAG_FILTERS}
    onclick={add}
  >{addLabel}</button>
</fieldset>
