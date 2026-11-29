import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import CreatePage from '../create/+page.svelte';
import EditPage from '../[id]/edit/+page.svelte';
import * as api from '#lib/api.ts';
import { goto } from '$app/navigation';
import { page } from '$app/state';
import { awsCredentialStore } from '#lib/stores/awsCredentials.svelte.ts';

vi.mock('#lib/i18n/index.ts', () => ({ t: (key: string, p?: Record<string, string | number>) => (p ? `${key}${JSON.stringify(p)}` : key) }));
vi.mock('#lib/api.ts', () => ({
  listAwsCredentials: vi.fn(), createDiscoverySource: vi.fn(), updateDiscoverySource: vi.fn(),
  getDiscoverySource: vi.fn(), previewDiscoverySource: vi.fn(),
}));

const cred = { id: 'c1', name: 'prod-keys', access_key_id_hint: 'x', secret_configured: true, created_at: '', updated_at: '' };
const source = {
  id: 's1', name: 'prod', enabled: true, mode: 'auto', aws_credential_id: 'c1', role_arn: null, external_id_configured: false,
  regions: ['us-east-1'], lb_types: ['application'], schemes: ['internet-facing'], include_tags: [], exclude_tags: [],
  scan_interval_seconds: 3600, max_monitors: 100,
  monitor_template: { interval_seconds: 60, timeout_seconds: 10, http_path: '/', use_target_group_health_path: true, skip_tls_verify: false, follow_redirects: false },
  scanning: false, last_scan_at: null, last_scan_status: null, last_scan_error: null, resource_counts: {}, created_at: '', updated_at: '',
};

beforeEach(() => {
  vi.clearAllMocks();
  awsCredentialStore.clear();
  page.params = { id: 's1' };
  vi.mocked(api.listAwsCredentials).mockResolvedValue({ data: [cred], total: 1, page: 1, limit: 100, total_pages: 1 });
  vi.mocked(api.getDiscoverySource).mockResolvedValue(source as never);
});
afterEach(cleanup);

describe('discovery editor pages', () => {
  it('creates a source and navigates to its detail page', async () => {
    vi.mocked(api.createDiscoverySource).mockResolvedValue({ ...source, id: 'new1' } as never);
    const { container } = render(CreatePage);
    await waitFor(() => expect(container.querySelector('[data-testid="disc-credential"] option[value="c1"]')).toBeTruthy());
    await fireEvent.input(screen.getByLabelText('discovery.form.name'), { target: { value: 'n' } });
    const sel = container.querySelector('[data-testid="disc-credential"]') as HTMLSelectElement;
    sel.value = 'c1';
    await fireEvent.change(sel);
    await fireEvent.input(screen.getByLabelText('discovery.form.regionsInput'), { target: { value: 'us-east-1' } });
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.form.regionsAdd' }));
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    await waitFor(() => expect(api.createDiscoverySource).toHaveBeenCalled());
    await waitFor(() => expect(goto).toHaveBeenCalledWith('/discovery/new1'));
  });

  it('updates a source with PUT and returns to detail', async () => {
    vi.mocked(api.updateDiscoverySource).mockResolvedValue(source as never);
    render(EditPage);
    await screen.findByDisplayValue('prod');
    await waitFor(() => expect(awsCredentialStore.credentials).toHaveLength(1));
    await fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    await waitFor(() => expect(api.updateDiscoverySource).toHaveBeenCalledWith('s1', expect.objectContaining({ name: 'prod' })));
    await waitFor(() => expect(goto).toHaveBeenCalledWith('/discovery/s1'));
  });

  it('offers preview on edit even when an external id is stored, sending source_id', async () => {
    vi.mocked(api.getDiscoverySource).mockResolvedValue({ ...source, role_arn: 'arn:aws:iam::123456789012:role/r', external_id_configured: true } as never);
    vi.mocked(api.previewDiscoverySource).mockResolvedValue({ resources: [], region_errors: [], truncated: false });
    render(EditPage);
    await screen.findByDisplayValue('prod');
    await waitFor(() => expect(awsCredentialStore.credentials).toHaveLength(1));
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.form.preview' }));
    await waitFor(() => expect(api.previewDiscoverySource).toHaveBeenCalledWith(expect.objectContaining({ source_id: 's1' })));
    expect('external_id' in vi.mocked(api.previewDiscoverySource).mock.calls[0][0]).toBe(false);
  });

  it('shows not found when the source is missing', async () => {
    vi.mocked(api.getDiscoverySource).mockRejectedValue(Object.assign(new Error('x'), { statusCode: 404 }));
    render(EditPage);
    expect(await screen.findByTestId('not-found-state')).toBeTruthy();
  });
});
