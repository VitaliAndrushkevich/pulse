import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  listDiscoverySources, getDiscoverySource, createDiscoverySource, updateDiscoverySource, deleteDiscoverySource,
  scanDiscoverySource, testDiscoverySource, previewDiscoverySource, listDiscoveryResources,
  importDiscoveryResources, ignoreDiscoveryResources, unignoreDiscoveryResources,
} from './api.ts';

const fetchMock = vi.fn();
beforeEach(() => {
  fetchMock.mockReset();
  fetchMock.mockImplementation(async () => new Response(JSON.stringify({ ok: 1 }), { status: 200, headers: { 'content-type': 'application/json' } }));
  vi.stubGlobal('fetch', fetchMock);
});
afterEach(() => vi.unstubAllGlobals());

function lastCall(): { url: string; method: string; body: unknown } {
  const [url, init] = fetchMock.mock.calls.at(-1)!;
  return { url: String(url), method: init.method, body: init.body ? JSON.parse(init.body) : undefined };
}

describe('discovery api client', () => {
  it('uses the documented routes and verbs', async () => {
    await listDiscoverySources(2, 10);
    expect(lastCall()).toMatchObject({ url: '/api/v1/discovery-sources?page=2&limit=10', method: 'GET' });
    await getDiscoverySource('a/b');
    expect(lastCall().url).toBe('/api/v1/discovery-sources/a%2Fb');
    await createDiscoverySource({ name: 'x' } as never);
    expect(lastCall()).toMatchObject({ url: '/api/v1/discovery-sources', method: 'POST', body: { name: 'x' } });
    await updateDiscoverySource('i1', { name: 'y' } as never);
    expect(lastCall()).toMatchObject({ url: '/api/v1/discovery-sources/i1', method: 'PUT' });
    await scanDiscoverySource('i1');
    expect(lastCall()).toMatchObject({ url: '/api/v1/discovery-sources/i1/scan', method: 'POST' });
    await testDiscoverySource('i1');
    expect(lastCall()).toMatchObject({ url: '/api/v1/discovery-sources/i1/test', method: 'POST' });
    await previewDiscoverySource({ name: 'x' } as never);
    expect(lastCall()).toMatchObject({ url: '/api/v1/discovery-sources/preview', method: 'POST' });
    await listDiscoveryResources('i1', { state: 'new', page: 3, limit: 50 });
    expect(lastCall().url).toBe('/api/v1/discovery-sources/i1/resources?state=new&page=3&limit=50');
    await listDiscoveryResources('i1', { page: 1, limit: 50 });
    expect(lastCall().url).toBe('/api/v1/discovery-sources/i1/resources?page=1&limit=50');
    await importDiscoveryResources('i1', ['r1']);
    expect(lastCall()).toMatchObject({ url: '/api/v1/discovery-sources/i1/resources/import', method: 'POST', body: { resource_ids: ['r1'] } });
    await ignoreDiscoveryResources('i1', ['r1']);
    expect(lastCall()).toMatchObject({ url: '/api/v1/discovery-sources/i1/resources/ignore', body: { resource_ids: ['r1'] } });
    await unignoreDiscoveryResources('i1', ['r1']);
    expect(lastCall().url).toBe('/api/v1/discovery-sources/i1/resources/unignore');
  });

  it('returns the {status:"started"} body of a 202 scan', async () => {
    fetchMock.mockImplementation(async () => new Response(JSON.stringify({ status: 'started' }), { status: 202, headers: { 'content-type': 'application/json' } }));
    await expect(scanDiscoverySource('i1')).resolves.toEqual({ status: 'started' });
  });

  it('sends source_id with a preview and returns resources, region_errors and truncated', async () => {
    const payload = { resources: [], region_errors: [{ region: 'eu-west-1', error: 'x' }], truncated: true };
    fetchMock.mockImplementation(async () => new Response(JSON.stringify(payload), { status: 200, headers: { 'content-type': 'application/json' } }));
    const result = await previewDiscoverySource({ name: 'x', source_id: 's1' } as never);
    expect(lastCall()).toMatchObject({ url: '/api/v1/discovery-sources/preview', method: 'POST', body: { name: 'x', source_id: 's1' } });
    expect(result).toEqual(payload);
  });

  it('returns {updated} from ignore/unignore and created/skipped from import', async () => {
    fetchMock.mockImplementation(async () => new Response(JSON.stringify({ updated: 2 }), { status: 200, headers: { 'content-type': 'application/json' } }));
    await expect(ignoreDiscoveryResources('i1', ['a', 'b'])).resolves.toEqual({ updated: 2 });
    await expect(unignoreDiscoveryResources('i1', ['a', 'b'])).resolves.toEqual({ updated: 2 });
    const imp = { created: [{ resource_id: 'a', monitor_id: 'm' }], skipped: [{ resource_id: 'b', reason: 'x' }] };
    fetchMock.mockImplementation(async () => new Response(JSON.stringify(imp), { status: 200, headers: { 'content-type': 'application/json' } }));
    await expect(importDiscoveryResources('i1', ['a', 'b'])).resolves.toEqual(imp);
  });

  it('deletes with DELETE and tolerates 204', async () => {
    fetchMock.mockImplementation(async () => new Response(null, { status: 204 }));
    await expect(deleteDiscoverySource('i1')).resolves.toBeUndefined();
    expect(lastCall()).toMatchObject({ url: '/api/v1/discovery-sources/i1', method: 'DELETE' });
  });

  it('does not raise a global toast for API errors (callers localize)', async () => {
    fetchMock.mockImplementation(async () => new Response(JSON.stringify({ error: { code: 'AWS_AUTH_FAILED', message: 'raw' } }), { status: 422 }));
    await expect(testDiscoverySource('i1')).rejects.toMatchObject({ statusCode: 422 });
  });
});
