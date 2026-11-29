import { beforeEach, describe, expect, it, vi } from 'vitest';
import { discoveryStore } from './discovery.svelte.ts';
import * as api from '#lib/api.ts';

vi.mock('#lib/api.ts', () => ({
  listDiscoverySources: vi.fn(),
  deleteDiscoverySource: vi.fn(),
  scanDiscoverySource: vi.fn(),
}));

const src = (id: string) => ({ id, name: id });

beforeEach(() => {
  vi.clearAllMocks();
  discoveryStore.clear();
});

describe('discoveryStore', () => {
  it('loads a page of sources with pagination totals', async () => {
    vi.mocked(api.listDiscoverySources).mockResolvedValue({ data: [src('a')], total: 41, page: 2, limit: 20, total_pages: 3 } as never);
    await discoveryStore.fetchSources(2);
    expect(api.listDiscoverySources).toHaveBeenCalledWith(2, 20);
    expect(discoveryStore.sources).toHaveLength(1);
    expect(discoveryStore.total).toBe(41);
    expect(discoveryStore.totalPages).toBe(3);
    expect(discoveryStore.error).toBe(false);
    expect(discoveryStore.loading).toBe(false);
  });

  it('flags load errors', async () => {
    vi.mocked(api.listDiscoverySources).mockRejectedValue(new Error('x'));
    await discoveryStore.fetchSources();
    expect(discoveryStore.error).toBe(true);
    expect(discoveryStore.loading).toBe(false);
  });

  it('removes a source locally after delete', async () => {
    vi.mocked(api.listDiscoverySources).mockResolvedValue({ data: [src('a'), src('b')], total: 2, page: 1, limit: 20, total_pages: 1 } as never);
    await discoveryStore.fetchSources();
    await discoveryStore.remove('a');
    expect(api.deleteDiscoverySource).toHaveBeenCalledWith('a');
    expect(discoveryStore.sources.map((s) => s.id)).toEqual(['b']);
  });

  it('triggers a scan', async () => {
    vi.mocked(api.scanDiscoverySource).mockResolvedValue({ status: 'started' });
    await expect(discoveryStore.scan('a')).resolves.toEqual({ status: 'started' });
    expect(api.scanDiscoverySource).toHaveBeenCalledWith('a');
  });
});
