import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import Page from '../[id]/+page.svelte';
import * as api from '#lib/api.ts';
import { page } from '$app/state';

vi.mock('#lib/i18n/index.ts', () => ({ t: (key: string, p?: Record<string, string | number>) => (p ? `${key}${JSON.stringify(p)}` : key) }));
vi.mock('#lib/stores/toast.svelte.ts', () => ({ toastStore: { addToast: vi.fn() } }));
import { toastStore } from '#lib/stores/toast.svelte.ts';
vi.mock('#lib/api.ts', () => ({
  getDiscoverySource: vi.fn(),
  listDiscoveryResources: vi.fn(),
  scanDiscoverySource: vi.fn(),
  testDiscoverySource: vi.fn(),
  deleteDiscoverySource: vi.fn(),
  importDiscoveryResources: vi.fn(),
  ignoreDiscoveryResources: vi.fn(),
  unignoreDiscoveryResources: vi.fn(),
}));

const source = {
  id: 's1', name: 'prod', enabled: true, mode: 'manual', aws_credential_id: 'c1', role_arn: null, external_id_configured: false,
  regions: ['us-east-1'], lb_types: ['application'], schemes: ['internet-facing'], include_tags: [], exclude_tags: [],
  scan_interval_seconds: 3600, max_monitors: 100, allow_host_tag: false,
  monitor_template: { interval_seconds: 60, timeout_seconds: 10, http_path: '/', use_target_group_health_path: true, skip_tls_verify: false, follow_redirects: false },
  scanning: false, last_scan_at: '2026-01-02T00:00:00Z', last_scan_status: 'partial', last_scan_error: 'region eu-west-1 failed', resource_counts: { new: 2, monitored: 1 },
  created_at: '', updated_at: '',
};
const resource = (id: string, state: string) => ({
  id, source_id: 's1', account_id: '1', region: 'us-east-1', lb_arn: 'a', lb_name: `lb-${id}`, lb_type: 'application', scheme: 'internet-facing',
  dns_name: 'd', listener_arn: `l-${id}`, paused_by_discovery: false, protocol: 'HTTPS', port: 443, host: null, health_path: null, tags: {}, state, monitor_id: null,
  first_seen_at: '', last_seen_at: '',
});

beforeEach(() => {
  vi.clearAllMocks();
  page.params = { id: 's1' };
  vi.mocked(api.getDiscoverySource).mockResolvedValue(source as never);
  vi.mocked(api.listDiscoveryResources).mockResolvedValue({ data: [resource('r1', 'new'), resource('r2', 'new')], total: 2, page: 1, limit: 100, total_pages: 1 } as never);
});
afterEach(cleanup);

describe('discovery source detail', () => {
  it('shows last scan status and error', async () => {
    render(Page);
    expect(await screen.findByText('prod')).toBeTruthy();
    expect(screen.getByText('discovery.scanStatus.partial')).toBeTruthy();
    expect(screen.getByText('region eu-west-1 failed')).toBeTruthy();
  });

  it('shows whether the pulse:host tag is honored', async () => {
    render(Page);
    await screen.findByText('prod');
    expect(screen.getByTestId('disc-allow-host-tag').textContent).toContain('discovery.hostTagOff');
    cleanup();
    vi.mocked(api.getDiscoverySource).mockResolvedValue({ ...source, allow_host_tag: true } as never);
    render(Page);
    await screen.findByText('prod');
    expect(screen.getByTestId('disc-allow-host-tag').textContent).toContain('discovery.hostTagOn');
  });

  it('scan now triggers a scan', async () => {
    vi.mocked(api.scanDiscoverySource).mockResolvedValue({ status: 'started' });
    render(Page);
    await screen.findByText('prod');
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.scanNow' }));
    await waitFor(() => expect(api.scanDiscoverySource).toHaveBeenCalledWith('s1'));
  });

  it('disables scan now and shows the scanning state while a scan is running', async () => {
    vi.mocked(api.getDiscoverySource).mockResolvedValue({ ...source, scanning: true } as never);
    render(Page);
    await screen.findByText('prod');
    expect((screen.getByRole('button', { name: 'discovery.scanNow' }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByText('discovery.scanning')).toBeTruthy();
  });

  it('shows a localized message when the scanner is not running', async () => {
    vi.mocked(api.scanDiscoverySource).mockRejectedValue(Object.assign(new Error('raw'), { statusCode: 503, apiError: { code: 'SERVICE_UNAVAILABLE', message: 'raw' } }));
    render(Page);
    await screen.findByText('prod');
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.scanNow' }));
    expect((await screen.findByRole('alert')).textContent).toContain('discovery.errors.serviceUnavailable');
  });

  it('shows a localized message when a scan is already running', async () => {
    vi.mocked(api.scanDiscoverySource).mockRejectedValue(Object.assign(new Error('raw'), { statusCode: 409, apiError: { code: 'SCAN_IN_PROGRESS', message: 'raw' } }));
    render(Page);
    await screen.findByText('prod');
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.scanNow' }));
    expect((await screen.findByRole('alert')).textContent).toContain('discovery.errors.scanInProgress');
  });

  it('imports selected resources', async () => {
    vi.mocked(api.importDiscoveryResources).mockResolvedValue({
      created: [{ resource_id: 'r1', monitor_id: 'm1' }], skipped: [{ resource_id: 'r2', reason: 'max_monitors reached' }],
    });
    render(Page);
    await screen.findByText('lb-r1');
    await fireEvent.click(screen.getByLabelText('discovery.resources.select{"name":"lb-r1"}'));
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.resources.import' }));
    await waitFor(() => expect(api.importDiscoveryResources).toHaveBeenCalledWith('s1', ['r1']));
    await waitFor(() => expect(toastStore.addToast).toHaveBeenCalledWith(expect.objectContaining({ message: 'discovery.resources.imported{"count":1}' })));
    expect(toastStore.addToast).toHaveBeenCalledWith(expect.objectContaining({ message: 'discovery.resources.importSkipped{"count":1}' }));
  });

  it('ignores and unignores selected resources', async () => {
    vi.mocked(api.ignoreDiscoveryResources).mockResolvedValue({ updated: 1 });
    vi.mocked(api.unignoreDiscoveryResources).mockResolvedValue({ updated: 1 });
    vi.mocked(api.listDiscoveryResources).mockResolvedValue({ data: [resource('r1', 'new'), resource('r2', 'ignored')], total: 2, page: 1, limit: 100, total_pages: 1 } as never);
    render(Page);
    await screen.findByText('lb-r1');
    await fireEvent.click(screen.getByLabelText('discovery.resources.selectAll'));
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.resources.ignore' }));
    await waitFor(() => expect(api.ignoreDiscoveryResources).toHaveBeenCalledWith('s1', ['r1']));
    await fireEvent.click(screen.getByLabelText('discovery.resources.selectAll'));
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.resources.unignore' }));
    await waitFor(() => expect(api.unignoreDiscoveryResources).toHaveBeenCalledWith('s1', ['r2']));
  });

  it('enables ignore only for new rows and unignore only for ignored rows', async () => {
    vi.mocked(api.listDiscoveryResources).mockResolvedValue({ data: [resource('r1', 'new'), resource('r2', 'ignored')], total: 2, page: 1, limit: 100, total_pages: 1 } as never);
    render(Page);
    await screen.findByText('lb-r1');
    const ignore = screen.getByRole('button', { name: 'discovery.resources.ignore' }) as HTMLButtonElement;
    const unignore = screen.getByRole('button', { name: 'discovery.resources.unignore' }) as HTMLButtonElement;
    await fireEvent.click(screen.getByLabelText('discovery.resources.select{"name":"lb-r1"}'));
    expect(ignore.disabled).toBe(false);
    expect(unignore.disabled).toBe(true);
    await fireEvent.click(screen.getByLabelText('discovery.resources.select{"name":"lb-r1"}'));
    await fireEvent.click(screen.getByLabelText('discovery.resources.select{"name":"lb-r2"}'));
    expect(ignore.disabled).toBe(true);
    expect(unignore.disabled).toBe(false);
  });

  it('disables bulk actions with nothing selected', async () => {
    render(Page);
    await screen.findByText('lb-r1');
    expect((screen.getByRole('button', { name: 'discovery.resources.import' }) as HTMLButtonElement).disabled).toBe(true);
  });

  it('reloads resources when the state filter changes', async () => {
    const { container } = render(Page);
    await screen.findByText('lb-r1');
    const select = container.querySelector('[data-testid="disc-state-filter"]') as HTMLSelectElement;
    select.value = 'ignored';
    await fireEvent.change(select);
    await waitFor(() => expect(api.listDiscoveryResources).toHaveBeenLastCalledWith('s1', { state: 'ignored', page: 1, limit: 100 }));
  });

  it('tests the credentials and shows the account id', async () => {
    vi.mocked(api.testDiscoverySource).mockResolvedValue({ account_id: '123456789012', arn: 'arn:aws:sts::123456789012:assumed-role/r/s' });
    render(Page);
    await screen.findByText('prod');
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.test' }));
    expect(await screen.findByText('discovery.testOk{"account":"123456789012"}')).toBeTruthy();
    expect(screen.getByText('discovery.testArn{"arn":"arn:aws:sts::123456789012:assumed-role/r/s"}')).toBeTruthy();
  });

  it('confirms before deleting and explains monitors are kept', async () => {
    vi.mocked(api.deleteDiscoverySource).mockResolvedValue(undefined as never);
    render(Page);
    await screen.findByText('prod');
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.delete' }));
    expect(api.deleteDiscoverySource).not.toHaveBeenCalled();
    expect(screen.getByText('discovery.deleteDescription{"name":"prod"}')).toBeTruthy();
    await fireEvent.click(screen.getByRole('button', { name: 'discovery.deleteConfirm' }));
    await waitFor(() => expect(api.deleteDiscoverySource).toHaveBeenCalledWith('s1'));
  });

  it('shows not found for a 404', async () => {
    vi.mocked(api.getDiscoverySource).mockRejectedValue(Object.assign(new Error('x'), { statusCode: 404 }));
    render(Page);
    expect(await screen.findByTestId('not-found-state')).toBeTruthy();
  });
});
