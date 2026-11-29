<script lang="ts">
  import { onMount } from 'svelte';
  import SelectField from './SelectField.svelte';
  import DiscoveryTagFilterEditor from './DiscoveryTagFilterEditor.svelte';
  import DiscoveryResourcesTable from './DiscoveryResourcesTable.svelte';
  import { awsCredentialStore } from '#lib/stores/awsCredentials.svelte.ts';
  import { t } from '#lib/i18n/index.ts';
  import {
    COMMON_REGIONS, MAX_REGIONS, MIN_SCAN_INTERVAL, MAX_SCAN_INTERVAL, MAX_MONITORS_LIMIT,
    isValidRegion, isValidRoleArn, isValidExternalId, parseStatusCodes, validateTagFilters,
    rowsToFilters, filtersToRows, discoveryErrorKey, type TagRow,
  } from '#lib/discovery.ts';
  import type {
    DiscoverySource, DiscoverySourceInput, DiscoveryMode, DiscoveryLbType, DiscoveryScheme,
    DiscoveryPreviewInput, DiscoveryPreviewResult,
  } from '#lib/types.ts';

  interface Props {
    mode: 'create' | 'edit';
    initial?: DiscoverySource;
    onSubmit: (values: DiscoverySourceInput) => Promise<void>;
    onCancel: () => void;
    onPreview?: (values: DiscoveryPreviewInput) => Promise<DiscoveryPreviewResult>;
  }

  let { mode: formMode, initial, onSubmit, onCancel, onPreview }: Props = $props();

  const inputClass =
    'mt-1 block min-h-10 w-full rounded-md border border-[var(--color-border)] bg-surface px-3 py-2 text-sm text-primary';
  const btnClass =
    'min-h-10 rounded-md border border-[var(--color-border)] bg-surface px-4 py-2 text-sm font-medium text-primary disabled:opacity-50';
  const errClass = 'mt-1 text-xs text-[var(--color-error)]';

  const tpl = initial?.monitor_template;

  let name = $state(initial?.name ?? '');
  let enabled = $state(initial?.enabled ?? true);
  let sourceMode = $state<DiscoveryMode>(initial?.mode ?? 'manual');
  let credentialId = $state<string>(initial?.aws_credential_id ?? '');
  let roleArn = $state(initial?.role_arn ?? '');
  // Write-only: never prefilled, even when one is stored.
  let externalId = $state('');
  let clearExternalId = $state(false);
  let regions = $state<string[]>(initial?.regions ? [...initial.regions] : []);
  let regionInput = $state('');
  let lbApplication = $state(initial ? initial.lb_types.includes('application') : true);
  let lbNetwork = $state(initial ? initial.lb_types.includes('network') : true);
  let schemeInternet = $state(initial ? initial.schemes.includes('internet-facing') : true);
  let schemeInternal = $state(initial ? initial.schemes.includes('internal') : false);
  let includeRows = $state<TagRow[]>(filtersToRows(initial?.include_tags ?? []));
  let excludeRows = $state<TagRow[]>(filtersToRows(initial?.exclude_tags ?? []));
  let scanInterval = $state<number>(initial?.scan_interval_seconds ?? 3600);
  let maxMonitors = $state<number>(initial?.max_monitors ?? 100);
  let tplInterval = $state<number>(tpl?.interval_seconds ?? 60);
  let tplTimeout = $state<number>(tpl?.timeout_seconds ?? 10);
  let tplPath = $state(tpl?.http_path ?? '/');
  let tplUseTgPath = $state(tpl?.use_target_group_health_path ?? true);
  let tplExpected = $state((tpl?.expected_statuses ?? []).join(', '));
  let tplSkipTls = $state(tpl?.skip_tls_verify ?? false);
  let allowHostTag = $state(initial?.allow_host_tag ?? false);
  let tplFollow = $state(tpl?.follow_redirects ?? false);

  let errors = $state<Record<string, string>>({});
  let formError = $state<string | null>(null);
  let submitting = $state(false);
  let previewing = $state(false);
  let preview = $state<DiscoveryPreviewResult | null>(null);

  const hadExternalId = initial?.external_id_configured ?? false;

  onMount(() => {
    awsCredentialStore.fetchCredentials();
  });

  function addRegion() {
    const value = regionInput.trim();
    if (!value) return;
    if (!isValidRegion(value)) {
      errors = { ...errors, regionInput: t('discovery.form.errors.regionInvalid') };
      return;
    }
    if (regions.length >= MAX_REGIONS) {
      errors = { ...errors, regionInput: t('discovery.form.errors.regionsMax') };
      return;
    }
    if (!regions.includes(value)) regions = [...regions, value];
    regionInput = '';
    const { regionInput: _drop, regions: _drop2, ...rest } = errors;
    void _drop; void _drop2;
    errors = rest;
  }

  function removeRegion(region: string) {
    regions = regions.filter((r) => r !== region);
  }

  function onRegionKeydown(event: KeyboardEvent) {
    if (event.key === 'Enter') {
      event.preventDefault();
      addRegion();
    }
  }

  function inRange(value: number, min: number, max: number): boolean {
    return Number.isInteger(value) && value >= min && value <= max;
  }

  /** Validates, and returns the request body or null when invalid. */
  function build(): DiscoverySourceInput | null {
    const next: Record<string, string> = {};
    const trimmedName = name.trim();
    if (!trimmedName || trimmedName.length > 100) next.name = t('discovery.form.errors.name');
    if (!credentialId) next.credential = t('discovery.form.errors.credential');
    if (regions.length < 1) next.regions = t('discovery.form.errors.regions');

    const role = roleArn.trim();
    if (role && !isValidRoleArn(role)) next.roleArn = t('discovery.form.errors.roleArn');
    if (role && externalId && !isValidExternalId(externalId)) next.externalId = t('discovery.form.errors.externalId');

    const lbTypes: DiscoveryLbType[] = [];
    if (lbApplication) lbTypes.push('application');
    if (lbNetwork) lbTypes.push('network');
    if (lbTypes.length === 0) next.lbTypes = t('discovery.form.errors.lbTypes');

    const schemes: DiscoveryScheme[] = [];
    if (schemeInternet) schemes.push('internet-facing');
    if (schemeInternal) schemes.push('internal');
    if (schemes.length === 0) next.schemes = t('discovery.form.errors.schemes');

    const include = rowsToFilters(includeRows);
    const exclude = rowsToFilters(excludeRows);
    if (validateTagFilters(include) || validateTagFilters(exclude)) next.tags = t('discovery.form.errors.tags');

    if (!inRange(scanInterval, MIN_SCAN_INTERVAL, MAX_SCAN_INTERVAL)) next.scanInterval = t('discovery.form.errors.scanInterval');
    if (!inRange(maxMonitors, 1, MAX_MONITORS_LIMIT)) next.maxMonitors = t('discovery.form.errors.maxMonitors');
    if (!inRange(tplInterval, 1, 86400)) next.tplInterval = t('discovery.form.errors.tplInterval');
    if (!inRange(tplTimeout, 1, 300)) next.tplTimeout = t('discovery.form.errors.tplTimeout');
    else if (inRange(tplInterval, 1, 86400) && tplTimeout > tplInterval) next.tplTimeout = t('discovery.form.errors.tplTimeoutInterval');
    if (!tplPath.startsWith('/')) next.tplPath = t('discovery.form.errors.tplPath');
    const statuses = parseStatusCodes(tplExpected);
    if (statuses === null) next.tplExpected = t('discovery.form.errors.tplExpected');

    errors = next;
    if (Object.keys(next).length > 0) return null;

    const body: DiscoverySourceInput = {
      name: trimmedName,
      enabled,
      mode: sourceMode,
      aws_credential_id: credentialId,
      role_arn: role || null,
      regions,
      lb_types: lbTypes,
      schemes,
      include_tags: include,
      exclude_tags: exclude,
      scan_interval_seconds: scanInterval,
      max_monitors: maxMonitors,
      allow_host_tag: allowHostTag,
      monitor_template: {
        interval_seconds: tplInterval,
        timeout_seconds: tplTimeout,
        http_path: tplPath,
        use_target_group_health_path: tplUseTgPath,
        ...(statuses && statuses.length > 0 ? { expected_statuses: statuses } : {}),
        skip_tls_verify: tplSkipTls,
        follow_redirects: tplFollow,
      },
    };

    // external_id: omitted = keep (edit), "" = clear, value = replace.
    if (role) {
      if (clearExternalId && formMode === 'edit') body.external_id = '';
      else if (externalId) body.external_id = externalId;
    } else if (formMode === 'edit' && hadExternalId) {
      body.external_id = '';
    }
    return body;
  }

  async function handleSubmit(event: SubmitEvent) {
    event.preventDefault();
    formError = null;
    const body = build();
    if (!body) return;
    submitting = true;
    try {
      await onSubmit(body);
      externalId = '';
    } catch (err: unknown) {
      formError = t(discoveryErrorKey(err));
    } finally {
      submitting = false;
    }
  }

  async function handlePreview() {
    formError = null;
    const body = build();
    if (!body || !onPreview) return;
    previewing = true;
    preview = null;
    try {
      // On edit, source_id lets the server reuse the stored external id
      // (external_id stays omitted unless the user typed or cleared it).
      preview = await onPreview(formMode === 'edit' && initial ? { ...body, source_id: initial.id } : body);
    } catch (err: unknown) {
      formError = t(discoveryErrorKey(err));
    } finally {
      previewing = false;
    }
  }
</script>

<form onsubmit={handleSubmit} class="space-y-6" data-testid="discovery-form" autocomplete="off" novalidate>
  <div class="pulse-panel space-y-6 p-5 sm:p-6">
    <div class="grid grid-cols-1 gap-5 sm:grid-cols-2">
      <div>
        <label for="disc-name" class="block text-sm font-medium text-primary">{t('discovery.form.name')}</label>
        <input id="disc-name" type="text" class={inputClass} maxlength="100" bind:value={name} />
        {#if errors.name}<p class={errClass}>{errors.name}</p>{/if}
      </div>
      <div>
        <label for="disc-mode" class="block text-sm font-medium text-primary">{t('discovery.form.mode')}</label>
        <SelectField id="disc-mode" data-testid="disc-mode" bind:value={sourceMode} class="mt-1 w-full">
          <option value="manual">{t('discovery.mode.manual')}</option>
          <option value="auto">{t('discovery.mode.auto')}</option>
        </SelectField>
        <p class="mt-1 text-xs text-secondary">{t(sourceMode === 'auto' ? 'discovery.form.modeAutoHelp' : 'discovery.form.modeManualHelp')}</p>
      </div>
    </div>

    <label class="flex items-center gap-2 text-sm text-primary">
      <input type="checkbox" bind:checked={enabled} />
      {t('discovery.form.enabled')}
    </label>

    <div>
      <label for="disc-credential" class="block text-sm font-medium text-primary">{t('discovery.form.credential')}</label>
      <SelectField id="disc-credential" data-testid="disc-credential" bind:value={credentialId} class="mt-1 w-full">
        <option value="">{t('discovery.form.credentialPlaceholder')}</option>
        {#each awsCredentialStore.credentials as cred (cred.id)}
          <option value={cred.id}>{cred.name}</option>
        {/each}
      </SelectField>
      {#if errors.credential}<p class={errClass}>{errors.credential}</p>{/if}
      {#if !awsCredentialStore.loading && awsCredentialStore.credentials.length === 0}
        <p class="mt-1 text-xs text-secondary">{t('discovery.form.noCredentials')}</p>
      {/if}
    </div>

    <div class="grid grid-cols-1 gap-5 sm:grid-cols-2">
      <div>
        <label for="disc-role" class="block text-sm font-medium text-primary">{t('discovery.form.roleArn')}</label>
        <input id="disc-role" type="text" class={inputClass} placeholder="arn:aws:iam::123456789012:role/…" spellcheck="false" autocomplete="off" bind:value={roleArn} />
        <p class="mt-1 text-xs text-secondary">{t('discovery.form.roleArnHelp')}</p>
        {#if errors.roleArn}<p class={errClass}>{errors.roleArn}</p>{/if}
      </div>
      <div>
        <label for="disc-external" class="block text-sm font-medium text-primary">{t('discovery.form.externalId')}</label>
        <input
          id="disc-external"
          type="password"
          class={inputClass}
          autocomplete="off"
          spellcheck="false"
          placeholder={hadExternalId ? t('discovery.form.externalIdConfigured') : ''}
          bind:value={externalId}
        />
        <p class="mt-1 text-xs text-secondary">{t('discovery.form.externalIdHelp')}</p>
        {#if hadExternalId && formMode === 'edit'}
          <label class="mt-2 flex items-center gap-2 text-xs text-primary">
            <input type="checkbox" bind:checked={clearExternalId} />
            {t('discovery.form.externalIdClear')}
          </label>
        {/if}
        {#if errors.externalId}<p class={errClass}>{errors.externalId}</p>{/if}
      </div>
    </div>

    <fieldset>
      <legend class="text-sm font-medium text-primary">{t('discovery.form.regions')}</legend>
      <div class="mt-1 flex flex-wrap items-center gap-2">
        {#each regions as region (region)}
          <span class="inline-flex items-center gap-1 rounded-full border border-[var(--color-border)] px-3 py-1 text-xs text-primary">
            {region}
            <button type="button" class="min-h-6 px-1" aria-label={t('discovery.form.regionRemove', { region })} onclick={() => removeRegion(region)}>×</button>
          </span>
        {/each}
      </div>
      <div class="mt-2 flex gap-2">
        <input
          type="text"
          class="block min-h-10 w-full rounded-md border border-[var(--color-border)] bg-surface px-3 py-2 text-sm text-primary sm:max-w-xs"
          aria-label={t('discovery.form.regionsInput')}
          placeholder="us-east-1"
          list="disc-region-list"
          spellcheck="false"
          bind:value={regionInput}
          onkeydown={onRegionKeydown}
        />
        <datalist id="disc-region-list">
          {#each COMMON_REGIONS as r (r)}<option value={r}></option>{/each}
        </datalist>
        <button type="button" class={btnClass} onclick={addRegion}>{t('discovery.form.regionsAdd')}</button>
      </div>
      {#if errors.regionInput}<p class={errClass}>{errors.regionInput}</p>{/if}
      {#if errors.regions}<p class={errClass}>{errors.regions}</p>{/if}
    </fieldset>

    <div class="grid grid-cols-1 gap-5 sm:grid-cols-2">
      <fieldset>
        <legend class="text-sm font-medium text-primary">{t('discovery.form.lbTypes')}</legend>
        <label class="mt-1 flex items-center gap-2 text-sm text-primary"><input type="checkbox" bind:checked={lbApplication} />{t('discovery.lbType.application')}</label>
        <label class="mt-1 flex items-center gap-2 text-sm text-primary"><input type="checkbox" bind:checked={lbNetwork} />{t('discovery.lbType.network')}</label>
        {#if errors.lbTypes}<p class={errClass}>{errors.lbTypes}</p>{/if}
      </fieldset>
      <fieldset>
        <legend class="text-sm font-medium text-primary">{t('discovery.form.schemes')}</legend>
        <label class="mt-1 flex items-center gap-2 text-sm text-primary"><input type="checkbox" bind:checked={schemeInternet} />{t('discovery.scheme.internet-facing')}</label>
        <label class="mt-1 flex items-center gap-2 text-sm text-primary"><input type="checkbox" bind:checked={schemeInternal} />{t('discovery.scheme.internal')}</label>
        {#if errors.schemes}<p class={errClass}>{errors.schemes}</p>{/if}
      </fieldset>
    </div>

    <DiscoveryTagFilterEditor
      bind:rows={includeRows}
      legend={t('discovery.tags.include')}
      addLabel={t('discovery.tags.addInclude')}
      hint={t('discovery.tags.includeHelp')}
      error={errors.tags ?? null}
    />
    <DiscoveryTagFilterEditor
      bind:rows={excludeRows}
      legend={t('discovery.tags.exclude')}
      addLabel={t('discovery.tags.addExclude')}
      hint={t('discovery.tags.implicitExclude')}
    />

    <div>
      <label class="flex items-center gap-2 text-sm text-primary"><input type="checkbox" bind:checked={allowHostTag} />{t('discovery.form.allowHostTag')}</label>
      <p class="mt-1 text-xs text-secondary">{t('discovery.form.allowHostTagHelp')}</p>
      {#if allowHostTag}
        <p
          data-testid="disc-host-tag-warning"
          class="mt-2 rounded-md border border-[var(--color-warning)] px-3 py-2 text-xs text-[var(--color-warning)]"
        >{t('discovery.form.allowHostTagWarning')}</p>
      {/if}
    </div>

    <div class="grid grid-cols-1 gap-5 sm:grid-cols-2">
      <div>
        <label for="disc-interval" class="block text-sm font-medium text-primary">{t('discovery.form.scanInterval')}</label>
        <input id="disc-interval" type="number" class={inputClass} min={MIN_SCAN_INTERVAL} max={MAX_SCAN_INTERVAL} bind:value={scanInterval} />
        {#if errors.scanInterval}<p class={errClass}>{errors.scanInterval}</p>{/if}
      </div>
      <div>
        <label for="disc-max" class="block text-sm font-medium text-primary">{t('discovery.form.maxMonitors')}</label>
        <input id="disc-max" type="number" class={inputClass} min="1" max={MAX_MONITORS_LIMIT} bind:value={maxMonitors} />
        {#if errors.maxMonitors}<p class={errClass}>{errors.maxMonitors}</p>{/if}
      </div>
    </div>
  </div>

  <fieldset class="pulse-panel space-y-5 p-5 sm:p-6">
    <legend class="px-1 text-sm font-semibold text-primary">{t('discovery.form.template')}</legend>
    <p class="text-xs text-secondary">{t('discovery.form.templateHelp')}</p>
    <div class="grid grid-cols-1 gap-5 sm:grid-cols-2">
      <div>
        <label for="disc-tpl-interval" class="block text-sm font-medium text-primary">{t('discovery.form.tplInterval')}</label>
        <input id="disc-tpl-interval" type="number" class={inputClass} min="1" max="86400" bind:value={tplInterval} />
        {#if errors.tplInterval}<p class={errClass}>{errors.tplInterval}</p>{/if}
      </div>
      <div>
        <label for="disc-tpl-timeout" class="block text-sm font-medium text-primary">{t('discovery.form.tplTimeout')}</label>
        <input id="disc-tpl-timeout" type="number" class={inputClass} min="1" max="300" bind:value={tplTimeout} />
        {#if errors.tplTimeout}<p class={errClass}>{errors.tplTimeout}</p>{/if}
      </div>
      <div>
        <label for="disc-tpl-path" class="block text-sm font-medium text-primary">{t('discovery.form.tplPath')}</label>
        <input id="disc-tpl-path" type="text" class={inputClass} bind:value={tplPath} />
        {#if errors.tplPath}<p class={errClass}>{errors.tplPath}</p>{/if}
      </div>
      <div>
        <label for="disc-tpl-expected" class="block text-sm font-medium text-primary">{t('discovery.form.tplExpected')}</label>
        <input id="disc-tpl-expected" type="text" class={inputClass} placeholder="200, 204" bind:value={tplExpected} />
        {#if errors.tplExpected}<p class={errClass}>{errors.tplExpected}</p>{/if}
      </div>
    </div>
    <label class="flex items-center gap-2 text-sm text-primary"><input type="checkbox" bind:checked={tplUseTgPath} />{t('discovery.form.tplUseTgPath')}</label>
    <label class="flex items-center gap-2 text-sm text-primary"><input type="checkbox" bind:checked={tplFollow} />{t('discovery.form.tplFollow')}</label>
    <div>
      <label class="flex items-center gap-2 text-sm text-primary"><input type="checkbox" bind:checked={tplSkipTls} />{t('discovery.form.tplSkipTls')}</label>
      <p
        data-testid="disc-tls-warning"
        class="mt-2 rounded-md border border-[var(--color-warning)] px-3 py-2 text-xs text-[var(--color-warning)]"
      >{t('discovery.form.skipTlsWarning')}</p>
    </div>
  </fieldset>

  {#if formError}
    <div role="alert" class="rounded-md border border-[var(--color-error)] px-4 py-2 text-sm text-[var(--color-error)]">{formError}</div>
  {/if}

  {#if preview}
    <section class="space-y-2" aria-label={t('discovery.form.previewTitle')}>
      <h2 class="text-sm font-semibold text-primary">{t('discovery.form.previewTitle')}</h2>
      {#each preview.region_errors ?? [] as regionError (regionError.region)}
        <p role="status" class="text-sm text-[var(--color-warning)]">{t('discovery.form.previewRegionError', { region: regionError.region, error: regionError.error })}</p>
      {/each}
      {#if preview.truncated}
        <p role="status" class="text-sm text-[var(--color-warning)]">{t('discovery.form.previewTruncated')}</p>
      {/if}
      {#if preview.resources.length === 0}
        <p class="text-sm text-secondary">{t('discovery.form.previewEmpty')}</p>
      {:else}
        <DiscoveryResourcesTable resources={preview.resources} selectable={false} />
      {/if}
    </section>
  {/if}

  <div class="flex flex-wrap justify-end gap-3">
    {#if onPreview}
      <button type="button" class={btnClass} disabled={previewing || submitting} onclick={handlePreview}>
        {previewing ? t('discovery.form.previewing') : t('discovery.form.preview')}
      </button>
    {/if}
    <button type="button" class={btnClass} disabled={submitting} onclick={onCancel}>{t('common.cancel')}</button>
    <button type="submit" class="min-h-10 rounded-md bg-brand-600 px-4 py-2 text-sm font-medium text-white disabled:opacity-50" disabled={submitting}>
      {#if submitting}{formMode === 'create' ? t('common.creating') : t('common.saving')}{:else}{t('common.save')}{/if}
    </button>
  </div>
</form>
