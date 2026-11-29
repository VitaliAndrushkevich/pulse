import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';
import Page from '../+page.svelte';
import * as api from '#lib/api.ts';
import { discoveryStore } from '#lib/stores/discovery.svelte.ts';

vi.mock('#lib/i18n/index.ts', () => ({ t: (key: string, p?: Record<string, string | number>) => (p ? `${key}${JSON.stringify(p)}` : key) }));
vi.mock('#lib/api.ts', () => ({ listDiscoverySources: vi.fn(), deleteDiscoverySource: vi.fn(), scanDiscoverySource: vi.fn() }));

const src = (id: string, name: string) => ({
  id, name, enabled: true, mode: 'auto', regions: ['us-east-1'], last_scan_at: null, last_scan_status: 'ok', resource_counts: { monitored: 3, new: 1 },
});

beforeEach(() => { vi.clearAllMocks(); discoveryStore.clear(); });
afterEach(cleanup);

describe('discovery list page', () => {
  it('lists sources with links, mode, status and counts', async () => {
    vi.mocked(api.listDiscoverySources).mockResolvedValue({ data: [src('s1', 'prod')], total: 1, page: 1, limit: 20, total_pages: 1 } as never);
    render(Page);
    const link = await screen.findByRole('link', { name: 'prod' });
    expect(link.getAttribute('href')).toBe('/discovery/s1');
    expect(screen.getByText('discovery.mode.auto')).toBeTruthy();
    expect(screen.getByText('discovery.scanStatus.ok')).toBeTruthy();
  });

  it('shows the empty state with a create link', async () => {
    vi.mocked(api.listDiscoverySources).mockResolvedValue({ data: [], total: 0, page: 1, limit: 20, total_pages: 1 } as never);
    render(Page);
    expect(await screen.findByTestId('empty-state')).toBeTruthy();
    expect(screen.getAllByRole('link', { name: 'discovery.create' }).length).toBeGreaterThan(0);
  });

  it('shows a retryable error', async () => {
    vi.mocked(api.listDiscoverySources).mockRejectedValue(new Error('x'));
    render(Page);
    expect(await screen.findByTestId('error-state')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'common.retry' })).toBeTruthy();
  });
});
