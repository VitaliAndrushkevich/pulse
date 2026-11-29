<script lang="ts">
  import { onMount } from 'svelte';
  import { ApiRequestError } from '#lib/api.ts';
  import { awsCredentialStore } from '#lib/stores/awsCredentials.svelte.ts';
  import { toastStore } from '#lib/stores/toast.svelte.ts';
  import { t } from '#lib/i18n/index.ts';
  import { formatDate } from '#lib/format.ts';
  import type { AwsCredential, UpdateAwsCredentialRequest } from '#lib/types.ts';

  const KEY_ID_RE = /^AKIA[A-Z0-9]{16}$/;
  const SECRET_RE = /^[A-Za-z0-9/+=]{40}$/;
  const inputClass =
    'mt-1 block min-h-10 w-full rounded-md border border-[var(--color-border)] bg-surface px-3 py-2 text-sm text-primary';
  const btnClass =
    'min-h-10 rounded-md border border-[var(--color-border)] px-3 py-2 text-sm text-primary disabled:opacity-50';

  // Form state. mode null = hidden; 'create' or the credential being edited.
  let editing = $state<AwsCredential | null>(null);
  let creating = $state(false);
  let name = $state('');
  let keyId = $state('');
  let secret = $state('');
  let errors = $state<Record<string, string>>({});
  let formError = $state<string | null>(null);
  let busy = $state(false);

  // Delete / test state
  let deleteTarget = $state<AwsCredential | null>(null);
  let deleteError = $state<string | null>(null);
  let deleting = $state(false);
  let testingId = $state<string | null>(null);
  let testResults = $state<Record<string, { account_id: string; arn: string } | { error: string }>>({});

  const formOpen = $derived(creating || editing !== null);

  onMount(() => {
    awsCredentialStore.fetchCredentials();
  });

  function messageFor(err: unknown): string {
    if (err instanceof ApiRequestError) {
      switch (err.apiError?.code) {
        case 'CREDENTIAL_IN_USE':
          return t('awsCredentials.errors.inUse');
        case 'AWS_AUTH_FAILED':
          return t('awsCredentials.errors.authFailed');
        case 'AWS_UNREACHABLE':
          return t('awsCredentials.errors.unreachable');
        case 'TEST_BUSY':
          return t('awsCredentials.errors.busy');
        case 'NAME_CONFLICT':
          return t('awsCredentials.errors.nameConflict');
        case 'PAYLOAD_TOO_LARGE':
          return t('awsCredentials.errors.payloadTooLarge');
        case 'FORBIDDEN':
          return t('awsCredentials.errors.forbidden');
        case 'VALIDATION_ERROR':
          return t('awsCredentials.errors.validation');
      }
    }
    return t('awsCredentials.errors.generic');
  }

  function openCreate() {
    editing = null;
    creating = true;
    resetForm('');
  }

  function openEdit(c: AwsCredential) {
    creating = false;
    editing = c;
    resetForm(c.name);
  }

  function resetForm(initialName: string) {
    name = initialName;
    keyId = '';
    secret = '';
    errors = {};
    formError = null;
  }

  function closeForm() {
    creating = false;
    editing = null;
    resetForm('');
  }

  function validate(): boolean {
    const e: Record<string, string> = {};
    const trimmed = name.trim();
    if (trimmed.length < 1) e.name = t('awsCredentials.validation.nameRequired');
    else if ([...trimmed].length > 100) e.name = t('awsCredentials.validation.nameTooLong');

    const hasKey = keyId.length > 0;
    const hasSecret = secret.length > 0;
    if (creating || hasKey || hasSecret) {
      const trimmedKey = keyId.trim();
      if (trimmedKey.startsWith('ASIA')) e.keyId = t('awsCredentials.validation.keyIdTemporary');
      else if (!KEY_ID_RE.test(trimmedKey)) e.keyId = t('awsCredentials.validation.keyIdInvalid');
      if (!SECRET_RE.test(secret)) e.secret = t('awsCredentials.validation.secretInvalid');
      if (!creating && hasKey !== hasSecret) {
        e.pair = t('awsCredentials.validation.pairRequired');
        delete e.keyId;
        delete e.secret;
      }
    }
    errors = e;
    return Object.keys(e).length === 0;
  }

  async function submit(event: Event) {
    event.preventDefault();
    if (busy || !validate()) return;
    busy = true;
    formError = null;
    // The request body is never mutated after the call: callers may still hold a reference to it.
    const body: UpdateAwsCredentialRequest = { name: name.trim() };
    if (creating || (keyId && secret)) {
      body.access_key_id = keyId.trim();
      body.secret_access_key = secret;
    }
    try {
      if (creating) {
        await awsCredentialStore.create({
          name: body.name,
          access_key_id: body.access_key_id as string,
          secret_access_key: body.secret_access_key as string,
        });
      } else if (editing) {
        await awsCredentialStore.update(editing.id, body);
      }
      toastStore.addToast({ type: 'success', message: t('awsCredentials.saved'), persistent: false });
      closeForm();
    } catch (err: unknown) {
      formError = messageFor(err);
    } finally {
      // Wipe key material from component state on success and on failure.
      secret = '';
      keyId = '';
      busy = false;
    }
  }

  async function confirmDelete() {
    if (!deleteTarget || deleting) return;
    deleting = true;
    deleteError = null;
    try {
      await awsCredentialStore.remove(deleteTarget.id);
      toastStore.addToast({ type: 'success', message: t('awsCredentials.deleted'), persistent: false });
      deleteTarget = null;
    } catch (err: unknown) {
      deleteError = messageFor(err);
    } finally {
      deleting = false;
    }
  }

  async function runTest(c: AwsCredential) {
    if (testingId) return;
    testingId = c.id;
    const { [c.id]: _drop, ...rest } = testResults;
    testResults = rest;
    try {
      const r = await awsCredentialStore.test(c.id);
      testResults = { ...testResults, [c.id]: r };
    } catch (err: unknown) {
      testResults = { ...testResults, [c.id]: { error: messageFor(err) } };
    } finally {
      testingId = null;
    }
  }
</script>

<div class="space-y-4">
  <div class="flex justify-end">
    {#if !formOpen}
      <button type="button" class="{btnClass} bg-brand-600 text-white" onclick={openCreate}>
        {t('awsCredentials.add')}
      </button>
    {/if}
  </div>

  {#if formOpen}
    <form onsubmit={submit} class="grid gap-4 sm:grid-cols-2" aria-label={t('awsCredentials.title')}>
      <div class="text-sm text-primary sm:col-span-2">
        <label for="aws-name">{t('awsCredentials.name')}</label>
        <input class={inputClass} id="aws-name" type="text" maxlength="100" autocomplete="off" bind:value={name} disabled={busy} />
        {#if errors.name}<span class="mt-1 block text-xs text-[var(--color-error)]">{errors.name}</span>{/if}
      </div>
      <div class="text-sm text-primary">
        <label for="aws-key-id">{t('awsCredentials.keyId')}</label>
        <input class="{inputClass} font-mono" id="aws-key-id" type="text" autocomplete="off" spellcheck="false" autocapitalize="off" bind:value={keyId} disabled={busy} />
        {#if editing}<span class="mt-1 block text-xs text-secondary">{t('awsCredentials.keyHint', { hint: editing.access_key_id_hint })}</span>{/if}
        {#if errors.keyId}<span class="mt-1 block text-xs text-[var(--color-error)]">{errors.keyId}</span>{/if}
      </div>
      <div class="text-sm text-primary">
        <label for="aws-secret">{t('awsCredentials.secret')}</label>
        <input class="{inputClass} font-mono" id="aws-secret" type="password" autocomplete="new-password" spellcheck="false" autocapitalize="off" bind:value={secret} disabled={busy} />
        {#if editing?.secret_configured}<span class="mt-1 block text-xs text-secondary">{t('awsCredentials.secretSaved')}</span>{/if}
        {#if errors.secret}<span class="mt-1 block text-xs text-[var(--color-error)]">{errors.secret}</span>{/if}
      </div>
      {#if editing}<p class="text-xs text-secondary sm:col-span-2">{t('awsCredentials.editHelp')}</p>{/if}
      {#if errors.pair}<p role="alert" class="text-xs text-[var(--color-error)] sm:col-span-2">{errors.pair}</p>{/if}
      {#if formError}<p role="alert" class="text-sm text-[var(--color-error)] sm:col-span-2">{formError}</p>{/if}
      <div class="flex gap-2 sm:col-span-2">
        <button type="submit" class="{btnClass} bg-brand-600 text-white" disabled={busy}>
          {creating ? t('awsCredentials.create') : t('awsCredentials.save')}
        </button>
        <button type="button" class={btnClass} onclick={closeForm} disabled={busy}>{t('awsCredentials.cancel')}</button>
      </div>
    </form>
  {/if}

  {#if awsCredentialStore.loading && awsCredentialStore.credentials.length === 0}
    <p class="text-sm text-secondary">{t('common.loading')}</p>
  {:else if awsCredentialStore.error}
    <div role="alert" class="text-sm text-[var(--color-error)]">
      <p>{t('awsCredentials.loadError')}</p>
      <button type="button" class="{btnClass} mt-2" onclick={() => awsCredentialStore.fetchCredentials()}>{t('common.retry')}</button>
    </div>
  {:else if awsCredentialStore.credentials.length === 0}
    <p class="text-sm text-secondary">{t('awsCredentials.empty')}</p>
  {:else}
    <ul class="divide-y divide-[var(--color-border)]" aria-label={t('awsCredentials.list')}>
      {#each awsCredentialStore.credentials as c (c.id)}
        {@const result = testResults[c.id]}
        <li class="flex flex-wrap items-center justify-between gap-3 py-3">
          <div class="min-w-0">
            <p class="text-sm font-medium text-primary">{c.name}</p>
            <p class="font-mono text-xs text-secondary">{t('awsCredentials.keyHint', { hint: c.access_key_id_hint })}</p>
            <p class="text-xs text-secondary">{t('awsCredentials.createdAt', { date: formatDate(c.created_at) })}</p>
            {#if result}
              {#if 'error' in result}
                <p role="alert" class="text-xs text-[var(--color-error)]">{result.error}</p>
              {:else}
                <p role="status" class="font-mono text-xs text-[var(--color-success)]">
                  <span data-testid="aws-test-account">{t('awsCredentials.testAccount', { account: result.account_id })}</span><br />
                  <span>{t('awsCredentials.testArn', { arn: result.arn })}</span>
                </p>
              {/if}
            {/if}
          </div>
          <div class="flex flex-wrap gap-2">
            <button type="button" class={btnClass} disabled={testingId !== null} onclick={() => runTest(c)}>
              {testingId === c.id ? t('awsCredentials.testing') : t('awsCredentials.test')}
            </button>
            <button type="button" class={btnClass} onclick={() => openEdit(c)}>{t('awsCredentials.edit')}</button>
            <button type="button" class={btnClass} onclick={() => { deleteError = null; deleteTarget = c; }}>{t('common.delete')}</button>
          </div>
        </li>
      {/each}
    </ul>
  {/if}

  {#if deleteTarget}
    <div class="fixed inset-0 z-50 flex items-center justify-center bg-black/50" role="dialog" aria-modal="true" aria-labelledby="aws-delete-title">
      <div class="mx-4 w-full max-w-md rounded-lg border border-[var(--color-border)] bg-surface p-6 shadow-xl">
        <h3 id="aws-delete-title" class="text-lg font-medium text-primary">{t('awsCredentials.deleteTitle')}</h3>
        <p class="mt-2 text-sm text-secondary">{t('awsCredentials.deleteDescription', { name: deleteTarget.name })}</p>
        {#if deleteError}<p role="alert" class="mt-2 text-sm text-[var(--color-error)]">{deleteError}</p>{/if}
        <div class="mt-4 flex justify-end gap-3">
          <button type="button" class={btnClass} onclick={() => (deleteTarget = null)}>{t('awsCredentials.cancel')}</button>
          <button type="button" class="{btnClass} bg-[var(--color-error)] text-white" disabled={deleting} onclick={confirmDelete}>
            {deleting ? t('common.deleting') : t('awsCredentials.deleteConfirm')}
          </button>
        </div>
      </div>
    </div>
  {/if}
</div>
