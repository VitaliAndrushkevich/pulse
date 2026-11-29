import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import DiscoveryResourcesTable from './DiscoveryResourcesTable.svelte';
import type { DiscoveredResource } from '#lib/types.ts';

vi.mock('#lib/i18n/index.ts', () => ({ t: (key: string, p?: Record<string, string>) => (p ? `${key}${JSON.stringify(p)}` : key) }));

const res = (id: string, state: DiscoveredResource['state'], extra: Partial<DiscoveredResource> = {}): DiscoveredResource => ({
  id, source_id: 's1', account_id: '123456789012', region: 'us-east-1', lb_arn: 'arn:x', lb_name: `lb-${id}`, lb_type: 'application',
  scheme: 'internet-facing', dns_name: 'x.elb.amazonaws.com', listener_arn: 'arn:l', protocol: 'HTTPS', port: 443, host: null,
  health_path: null, tags: {}, state, monitor_id: null, paused_by_discovery: false, first_seen_at: '2026-01-01T00:00:00Z', last_seen_at: '2026-01-02T00:00:00Z', ...extra,
});

afterEach(cleanup);

describe('DiscoveryResourcesTable', () => {
  it('renders rows and links monitored resources to their monitor', () => {
    render(DiscoveryResourcesTable, { resources: [res('a', 'new'), res('b', 'monitored', { monitor_id: 'm-9' })], selected: [], onToggle: vi.fn(), onToggleAll: vi.fn() });
    expect(screen.getByText('lb-a')).toBeTruthy();
    const link = screen.getByRole('link', { name: 'discovery.resources.openMonitor' });
    expect(link.getAttribute('href')).toBe('/monitors/m-9');
  });

  it('only offers a checkbox for actionable states', () => {
    render(DiscoveryResourcesTable, { resources: [res('a', 'new'), res('b', 'ignored'), res('c', 'monitored', { monitor_id: 'm' }), res('d', 'vanished')], selected: [], onToggle: vi.fn(), onToggleAll: vi.fn() });
    expect(screen.queryByLabelText('discovery.resources.select{"name":"lb-a"}')).toBeTruthy();
    expect(screen.queryByLabelText('discovery.resources.select{"name":"lb-b"}')).toBeTruthy();
    expect(screen.queryByLabelText('discovery.resources.select{"name":"lb-c"}')).toBeNull();
    expect(screen.queryByLabelText('discovery.resources.select{"name":"lb-d"}')).toBeNull();
  });

  it('reports row toggles and select-all', async () => {
    const onToggle = vi.fn();
    const onToggleAll = vi.fn();
    render(DiscoveryResourcesTable, { resources: [res('a', 'new')], selected: [], onToggle, onToggleAll });
    await fireEvent.click(screen.getByLabelText('discovery.resources.select{"name":"lb-a"}'));
    expect(onToggle).toHaveBeenCalledWith('a');
    await fireEvent.click(screen.getByLabelText('discovery.resources.selectAll'));
    expect(onToggleAll).toHaveBeenCalled();
  });

  it('reflects selection', () => {
    render(DiscoveryResourcesTable, { resources: [res('a', 'new')], selected: ['a'], onToggle: vi.fn(), onToggleAll: vi.fn() });
    expect((screen.getByLabelText('discovery.resources.select{"name":"lb-a"}') as HTMLInputElement).checked).toBe(true);
  });

  it('shows the mapped monitor preview when provided', () => {
    const { id: _id, state: _state, source_id: _s, monitor_id: _m, first_seen_at: _f, last_seen_at: _l, ...preview } = res('a', 'new');
    render(DiscoveryResourcesTable, { resources: [{ ...preview, paused_by_discovery: undefined, monitor: { name: 'n', type: 'http', target: 'https://t/', interval_seconds: 60, timeout_seconds: 10 } } as never], selected: [], onToggle: vi.fn(), onToggleAll: vi.fn(), selectable: false });
    expect(screen.getByText('https://t/')).toBeTruthy();
    expect(screen.queryByLabelText('discovery.resources.selectAll')).toBeNull();
  });
});
