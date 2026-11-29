import { beforeEach, describe, expect, it, vi } from 'vitest';
import { awsCredentialStore } from './awsCredentials.svelte.ts';
import * as api from '#lib/api.ts';

vi.mock('#lib/api.ts', () => ({
  listAwsCredentials: vi.fn(),
  createAwsCredential: vi.fn(),
  updateAwsCredential: vi.fn(),
  deleteAwsCredential: vi.fn(),
  testAwsCredential: vi.fn(),
}));

const cred = (id: string, name = id) => ({
  id, name, access_key_id_hint: 'AKIA...WXYZ', secret_configured: true, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
});

beforeEach(() => {
  vi.clearAllMocks();
  awsCredentialStore.clear();
});

describe('awsCredentialStore', () => {
  it('loads credentials', async () => {
    vi.mocked(api.listAwsCredentials).mockResolvedValue({ data: [cred('a')], total: 1, page: 1, limit: 100, total_pages: 1 });
    await awsCredentialStore.fetchCredentials();
    expect(awsCredentialStore.credentials).toHaveLength(1);
    expect(awsCredentialStore.error).toBe(false);
  });

  it('flags a load error', async () => {
    vi.mocked(api.listAwsCredentials).mockRejectedValue(new Error('x'));
    await awsCredentialStore.fetchCredentials();
    expect(awsCredentialStore.error).toBe(true);
  });

  it('updates in place and removes locally', async () => {
    vi.mocked(api.listAwsCredentials).mockResolvedValue({ data: [cred('a'), cred('b')], total: 2, page: 1, limit: 100, total_pages: 1 });
    await awsCredentialStore.fetchCredentials();
    vi.mocked(api.updateAwsCredential).mockResolvedValue(cred('a', 'renamed'));
    await awsCredentialStore.update('a', { name: 'renamed' });
    expect(awsCredentialStore.credentials[0].name).toBe('renamed');
    await awsCredentialStore.remove('b');
    expect(awsCredentialStore.credentials.map((c) => c.id)).toEqual(['a']);
  });

  it('keeps the credential when delete fails', async () => {
    vi.mocked(api.listAwsCredentials).mockResolvedValue({ data: [cred('a')], total: 1, page: 1, limit: 100, total_pages: 1 });
    await awsCredentialStore.fetchCredentials();
    vi.mocked(api.deleteAwsCredential).mockRejectedValue(new Error('409'));
    await expect(awsCredentialStore.remove('a')).rejects.toThrow();
    expect(awsCredentialStore.credentials).toHaveLength(1);
  });
});
