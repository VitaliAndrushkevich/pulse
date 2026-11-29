import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import DiscoverySourceForm from './DiscoverySourceForm.svelte';
import * as api from '#lib/api.ts';
import { awsCredentialStore } from '#lib/stores/awsCredentials.svelte.ts';
import type { DiscoverySource } from '#lib/types.ts';

vi.mock('#lib/i18n/index.ts', () => ({ t: (key: string, p?: Record<string, string>) => (p ? `${key}${JSON.stringify(p)}` : key) }));
vi.mock('#lib/api.ts', () => ({ listAwsCredentials: vi.fn() }));

const cred = { id: 'c1', name: 'prod-keys', access_key_id_hint: 'x', secret_configured: true, created_at: '', updated_at: '' };
const ROLE = 'arn:aws:iam::123456789012:role/pulse-discovery';

const source: DiscoverySource = {
  id: 's1', name: 'prod', enabled: true, mode: 'auto', aws_credential_id: 'c1',
  role_arn: ROLE, external_id_configured: true, regions: ['eu-west-1'], lb_types: ['application'],
  schemes: ['internal'], include_tags: [{ key: 'env', values: ['prod'] }], exclude_tags: [],
  scan_interval_seconds: 1800, max_monitors: 50, allow_host_tag: true, scanning: false,
  monitor_template: { interval_seconds: 30, timeout_seconds: 5, http_path: '/health', use_target_group_health_path: false, skip_tls_verify: false, follow_redirects: true },
  last_scan_at: null, last_scan_status: null, last_scan_error: null, resource_counts: {}, created_at: '', updated_at: '',
};

beforeEach(() => {
  vi.clearAllMocks();
  awsCredentialStore.clear();
  vi.mocked(api.listAwsCredentials).mockResolvedValue({ data: [cred], total: 1, page: 1, limit: 100, total_pages: 1 });
});
afterEach(cleanup);

function setSelect(container: HTMLElement, testId: string, value: string) {
  const el = container.querySelector(`[data-testid="${testId}"]`) as HTMLSelectElement;
  el.value = value;
  return fireEvent.change(el);
}

async function fillMinimal(container: HTMLElement) {
  await waitFor(() => expect(container.querySelector('[data-testid="disc-credential"] option[value="c1"]')).toBeTruthy());
  await fireEvent.input(screen.getByLabelText('discovery.form.name'), { target: { value: ' my source ' } });
  await setSelect(container, 'disc-credential', 'c1');
  await fireEvent.input(screen.getByLabelText('discovery.form.regionsInput'), { target: { value: 'us-east-1' } });
  await fireEvent.click(screen.getByRole('button', { name: 'discovery.form.regionsAdd' }));
}

describe('DiscoverySourceForm (create)', () => {
  it('defaults to safe values: manual mode, TLS verification on, warning visible', async () => {
    const { container } = render(DiscoverySourceForm, { mode: 'create', onSubmit: vi.fn(), onCancel: vi.fn() });
    expect((container.querySelector('[data-testid="disc-mode"]') as HTMLSelectElement).value).toBe('manual');
    expect((screen.getByLabelText('discovery.form.tplSkipTls') as HTMLInputElement).checked).toBe(false);
    expect(screen.getByTestId('disc-tls-warning').textContent).toBe('discovery.form.skipTlsWarning');
  });

  it('defaults allow_host_tag to false without a warning and sends it in the payload', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    const { container } = render(DiscoverySourceForm, { mode: 'create', onSubmit, onCancel: vi.fn() });
    expect((screen.getByLabelText('discovery.form.allowHostTag') as HTMLInputElement).checked).toBe(false);
    expect(screen.queryByTestId('disc-host-tag-warning')).toBeNull();
    await fillMinimal(container);
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    expect(onSubmit.mock.calls[0][0].allow_host_tag).toBe(false);
  });

  it('sends allow_host_tag true when toggled and shows the warning only then', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    const { container } = render(DiscoverySourceForm, { mode: 'create', onSubmit, onCancel: vi.fn() });
    await fillMinimal(container);
    await fireEvent.click(screen.getByLabelText('discovery.form.allowHostTag'));
    expect(screen.getByTestId('disc-host-tag-warning').textContent).toBe('discovery.form.allowHostTagWarning');
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    expect(onSubmit.mock.calls[0][0].allow_host_tag).toBe(true);
    await fireEvent.click(screen.getByLabelText('discovery.form.allowHostTag'));
    expect(screen.queryByTestId('disc-host-tag-warning')).toBeNull();
  });

  it('uses a password-style external id input that is empty', () => {
    render(DiscoverySourceForm, { mode: 'create', onSubmit: vi.fn(), onCancel: vi.fn() });
    const ext = screen.getByLabelText('discovery.form.externalId') as HTMLInputElement;
    expect(ext.type).toBe('password');
    expect(ext.value).toBe('');
    expect(ext.autocomplete).toBe('off');
  });

  it('submits a normalized payload', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    const { container } = render(DiscoverySourceForm, { mode: 'create', onSubmit, onCancel: vi.fn() });
    await fillMinimal(container);
    await fireEvent.input(screen.getByLabelText('discovery.form.roleArn'), { target: { value: ROLE } });
    await fireEvent.input(screen.getByLabelText('discovery.form.externalId'), { target: { value: 'ext-123' } });
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
    expect(onSubmit.mock.calls[0][0]).toEqual({
      name: 'my source', enabled: true, mode: 'manual', aws_credential_id: 'c1',
      role_arn: ROLE, external_id: 'ext-123', regions: ['us-east-1'],
      lb_types: ['application', 'network'], schemes: ['internet-facing'],
      include_tags: [], exclude_tags: [], scan_interval_seconds: 3600, max_monitors: 100, allow_host_tag: false,
      monitor_template: { interval_seconds: 60, timeout_seconds: 10, http_path: '/', use_target_group_health_path: true, skip_tls_verify: false, follow_redirects: false },
    });
  });

  it('omits role and external id when no role is given', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    const { container } = render(DiscoverySourceForm, { mode: 'create', onSubmit, onCancel: vi.fn() });
    await fillMinimal(container);
    await fireEvent.input(screen.getByLabelText('discovery.form.externalId'), { target: { value: 'ignored' } });
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    const body = onSubmit.mock.calls[0][0];
    expect(body.role_arn).toBeNull();
    expect('external_id' in body).toBe(false);
  });

  it('blocks submit and shows errors for missing name, credential and regions', async () => {
    const onSubmit = vi.fn();
    render(DiscoverySourceForm, { mode: 'create', onSubmit, onCancel: vi.fn() });
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByText('discovery.form.errors.name')).toBeTruthy();
    expect(screen.getByText('discovery.form.errors.credential')).toBeTruthy();
    expect(screen.getByText('discovery.form.errors.regions')).toBeTruthy();
  });

  it('rejects malformed region, role ARN and external id', async () => {
    const onSubmit = vi.fn();
    const { container } = render(DiscoverySourceForm, { mode: 'create', onSubmit, onCancel: vi.fn() });
    await fillMinimal(container);
    await fireEvent.input(screen.getByLabelText('discovery.form.regionsInput'), { target: { value: 'nope' } });
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.form.regionsAdd' }));
    expect(screen.getByText('discovery.form.errors.regionInvalid')).toBeTruthy();
    await fireEvent.input(screen.getByLabelText('discovery.form.roleArn'), { target: { value: 'arn:aws:iam::1:role/x' } });
    await fireEvent.input(screen.getByLabelText('discovery.form.externalId'), { target: { value: 'has space' } });
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByText('discovery.form.errors.roleArn')).toBeTruthy();
    expect(screen.getByText('discovery.form.errors.externalId')).toBeTruthy();
  });

  it('sends include tag filters with comma separated values', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    const { container } = render(DiscoverySourceForm, { mode: 'create', onSubmit, onCancel: vi.fn() });
    await fillMinimal(container);
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.tags.addInclude' }));
    await fireEvent.input(screen.getByLabelText('discovery.tags.key'), { target: { value: 'env' } });
    await fireEvent.input(screen.getByLabelText('discovery.tags.values'), { target: { value: 'prod, stage' } });
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    expect(onSubmit.mock.calls[0][0].include_tags).toEqual([{ key: 'env', values: ['prod', 'stage'] }]);
  });

  it('mentions the implicit pulse:ignore exclusion', () => {
    render(DiscoverySourceForm, { mode: 'create', onSubmit: vi.fn(), onCancel: vi.fn() });
    expect(screen.getByText('discovery.tags.implicitExclude')).toBeTruthy();
  });

  it('requires at least one LB type and one scheme', async () => {
    const onSubmit = vi.fn();
    const { container } = render(DiscoverySourceForm, { mode: 'create', onSubmit, onCancel: vi.fn() });
    await fillMinimal(container);
    await fireEvent.click(screen.getByLabelText('discovery.lbType.application'));
    await fireEvent.click(screen.getByLabelText('discovery.lbType.network'));
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByText('discovery.form.errors.lbTypes')).toBeTruthy();
  });

  it('previews the draft without saving and shows mapped monitors', async () => {
    const onSubmit = vi.fn();
    const onPreview = vi.fn().mockResolvedValue({
      resources: [{ listener_arn: 'arn:l1', lb_name: 'web', protocol: 'HTTPS', port: 443, region: 'us-east-1', scheme: 'internet-facing', monitor: { name: 'web HTTPS:443', type: 'http', target: 'https://web.example.com/', interval_seconds: 60, timeout_seconds: 10 } }],
      region_errors: [], truncated: false,
    });
    const { container } = render(DiscoverySourceForm, { mode: 'create', onSubmit, onCancel: vi.fn(), onPreview });
    await fillMinimal(container);
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.form.preview' }));
    await waitFor(() => expect(onPreview).toHaveBeenCalledTimes(1));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(await screen.findByText('https://web.example.com/')).toBeTruthy();
  });

  it('shows region errors and the truncation notice of a preview', async () => {
    const onPreview = vi.fn().mockResolvedValue({
      resources: [], region_errors: [{ region: 'eu-west-1', error: 'access denied' }], truncated: true,
    });
    const { container } = render(DiscoverySourceForm, { mode: 'create', onSubmit: vi.fn(), onCancel: vi.fn(), onPreview });
    await fillMinimal(container);
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.form.preview' }));
    expect(await screen.findByText('discovery.form.previewRegionError{"region":"eu-west-1","error":"access denied"}')).toBeTruthy();
    expect(screen.getByText('discovery.form.previewTruncated')).toBeTruthy();
  });

  it('accepts a check interval of 1 second but rejects a timeout above the interval', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    const { container } = render(DiscoverySourceForm, { mode: 'create', onSubmit, onCancel: vi.fn() });
    await fillMinimal(container);
    await fireEvent.input(screen.getByLabelText('discovery.form.tplInterval'), { target: { value: '5' } });
    await fireEvent.input(screen.getByLabelText('discovery.form.tplTimeout'), { target: { value: '6' } });
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByText('discovery.form.errors.tplTimeoutInterval')).toBeTruthy();
    await fireEvent.input(screen.getByLabelText('discovery.form.tplInterval'), { target: { value: '1' } });
    await fireEvent.input(screen.getByLabelText('discovery.form.tplTimeout'), { target: { value: '1' } });
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    expect(onSubmit.mock.calls[0][0].monitor_template).toMatchObject({ interval_seconds: 1, timeout_seconds: 1 });
  });

  it('shows a localized preview error', async () => {
    const onPreview = vi.fn().mockRejectedValue(Object.assign(new Error('raw'), { statusCode: 422, apiError: { code: 'AWS_AUTH_FAILED', message: 'raw' } }));
    const { container } = render(DiscoverySourceForm, { mode: 'create', onSubmit: vi.fn(), onCancel: vi.fn(), onPreview });
    await fillMinimal(container);
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.form.preview' }));
    expect((await screen.findByRole('alert')).textContent).toContain('discovery.errors.authFailed');
  });
});

describe('DiscoverySourceForm (edit)', () => {
  it('previews with source_id and without external_id when the external id is untouched', async () => {
    const onPreview = vi.fn().mockResolvedValue({ resources: [], region_errors: [], truncated: false });
    render(DiscoverySourceForm, { mode: 'edit', initial: source, onSubmit: vi.fn(), onCancel: vi.fn(), onPreview });
    await waitFor(() => expect(awsCredentialStore.credentials).toHaveLength(1));
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.form.preview' }));
    await waitFor(() => expect(onPreview).toHaveBeenCalledTimes(1));
    const body = onPreview.mock.calls[0][0];
    expect(body.source_id).toBe('s1');
    expect('external_id' in body).toBe(false);
  });

  it('prefills allow_host_tag from the source and shows the warning', () => {
    render(DiscoverySourceForm, { mode: 'edit', initial: source, onSubmit: vi.fn(), onCancel: vi.fn() });
    expect((screen.getByLabelText('discovery.form.allowHostTag') as HTMLInputElement).checked).toBe(true);
    expect(screen.getByTestId('disc-host-tag-warning')).toBeTruthy();
  });

  it('does not send source_id on save', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    render(DiscoverySourceForm, { mode: 'edit', initial: source, onSubmit, onCancel: vi.fn() });
    await waitFor(() => expect(awsCredentialStore.credentials).toHaveLength(1));
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    expect('source_id' in onSubmit.mock.calls[0][0]).toBe(false);
  });

  it('prefills config but never the external id', async () => {
    render(DiscoverySourceForm, { mode: 'edit', initial: source, onSubmit: vi.fn(), onCancel: vi.fn() });
    expect((screen.getByLabelText('discovery.form.name') as HTMLInputElement).value).toBe('prod');
    expect((screen.getByLabelText('discovery.form.roleArn') as HTMLInputElement).value).toBe(ROLE);
    const ext = screen.getByLabelText('discovery.form.externalId') as HTMLInputElement;
    expect(ext.value).toBe('');
    expect(ext.placeholder).toBe('discovery.form.externalIdConfigured');
    expect((screen.getByLabelText('discovery.form.tplPath') as HTMLInputElement).value).toBe('/health');
  });

  it('omits external_id when untouched (keep)', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    render(DiscoverySourceForm, { mode: 'edit', initial: source, onSubmit, onCancel: vi.fn() });
    await waitFor(() => expect(awsCredentialStore.credentials).toHaveLength(1));
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    expect('external_id' in onSubmit.mock.calls[0][0]).toBe(false);
    expect(onSubmit.mock.calls[0][0].role_arn).toBe(ROLE);
  });

  it('sends a replacement external id when typed', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    render(DiscoverySourceForm, { mode: 'edit', initial: source, onSubmit, onCancel: vi.fn() });
    await waitFor(() => expect(awsCredentialStore.credentials).toHaveLength(1));
    await fireEvent.input(screen.getByLabelText('discovery.form.externalId'), { target: { value: 'new-ext' } });
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    expect(onSubmit.mock.calls[0][0].external_id).toBe('new-ext');
  });

  it('sends an empty external_id when the clear box is ticked', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    render(DiscoverySourceForm, { mode: 'edit', initial: source, onSubmit, onCancel: vi.fn() });
    await waitFor(() => expect(awsCredentialStore.credentials).toHaveLength(1));
    await fireEvent.click(screen.getByLabelText('discovery.form.externalIdClear'));
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    expect(onSubmit.mock.calls[0][0].external_id).toBe('');
  });

  it('clears the external id when the role is removed', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    render(DiscoverySourceForm, { mode: 'edit', initial: source, onSubmit, onCancel: vi.fn() });
    await waitFor(() => expect(awsCredentialStore.credentials).toHaveLength(1));
    await fireEvent.input(screen.getByLabelText('discovery.form.roleArn'), { target: { value: '' } });
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    expect(onSubmit.mock.calls[0][0].role_arn).toBeNull();
    expect(onSubmit.mock.calls[0][0].external_id).toBe('');
  });

  it('shows a localized submit error from the API code', async () => {
    const onSubmit = vi.fn().mockRejectedValue(Object.assign(new Error('raw'), { statusCode: 409, apiError: { code: 'NAME_CONFLICT', message: 'raw' } }));
    render(DiscoverySourceForm, { mode: 'edit', initial: source, onSubmit, onCancel: vi.fn() });
    await waitFor(() => expect(awsCredentialStore.credentials).toHaveLength(1));
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect((await screen.findByRole('alert')).textContent).toContain('discovery.errors.nameConflict');
  });
});
