/**
 * DiscoveryStore — admin-only list of AWS discovery sources.
 * Holds source metadata only; secrets never pass through here.
 */

import type { DiscoverySource, DiscoveryScanStarted } from '#lib/types.ts';
import { listDiscoverySources, deleteDiscoverySource, scanDiscoverySource } from '#lib/api.ts';

const PAGE_SIZE = 20;

let sources = $state<DiscoverySource[]>([]);
let total = $state(0);
let totalPages = $state(1);
let loading = $state(false);
let error = $state(false);

async function fetchSources(page: number = 1): Promise<void> {
	loading = true;
	error = false;
	try {
		const result = await listDiscoverySources(page, PAGE_SIZE);
		sources = result.data;
		total = result.total;
		totalPages = result.total_pages;
	} catch {
		error = true;
	} finally {
		loading = false;
	}
}

async function remove(id: string): Promise<void> {
	await deleteDiscoverySource(id);
	sources = sources.filter((s) => s.id !== id);
	total = Math.max(0, total - 1);
}

async function scan(id: string): Promise<DiscoveryScanStarted> {
	return scanDiscoverySource(id);
}

function clear(): void {
	sources = [];
	total = 0;
	totalPages = 1;
	loading = false;
	error = false;
}

export const discoveryStore = {
	get sources(): DiscoverySource[] {
		return sources;
	},
	get total(): number {
		return total;
	},
	get totalPages(): number {
		return totalPages;
	},
	get loading(): boolean {
		return loading;
	},
	get error(): boolean {
		return error;
	},
	fetchSources,
	remove,
	scan,
	clear,
};
