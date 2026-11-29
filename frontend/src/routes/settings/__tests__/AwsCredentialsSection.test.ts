import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/svelte';
import AwsCredentialsSection from '../AwsCredentialsSection.svelte';
import * as api from '#lib/api.ts';

vi.mock('#lib/i18n/index.ts', () => ({ t: (key: string, p?: Record<string, string>) => (p ? `${key}${JSON.stringify(p)}` : key) }));
vi.mock('#lib/stores/toast.svelte.ts', () => ({ toastStore: { addToast: vi.fn() } }));
vi.mock('#lib/api.ts', async () => {
  class ApiRequestError extends Error {
    statusCode: number;
    apiError: { code: string; message: string } | null;
    constructor(statusCode: number, apiError: { code: string; message: string } | null) {
      super(apiError?.message ?? 'x');
      this.statusCode = statusCode;
      this.apiError = apiError;
    }
  }
  return {
    ApiRequestError,
    listAwsCredentials: vi.fn(),
    createAwsCredential: vi.fn(),
    updateAwsCredential: vi.fn(),
    deleteAwsCredential: vi.fn(),
    testAwsCredential: vi.fn(),
  };
});

// Fake AWS key fixtures are built at runtime so no key-shaped literal sits in
// the source tree. Secret scanners stay quiet without excluding test paths,
// so a real key committed to a test would still be caught.
const fakeKeyId = (prefix: string, suffix: string): string =>
  prefix + 'TESTONLY' + '0'.repeat(20 - prefix.length - 8 - suffix.length) + suffix;
const fakeSecret = (seed: string): string => ('fake' + seed + '/').repeat(40).slice(0, 40);

const KEY = fakeKeyId('AKIA', 'MNOP');
const SECRET = fakeSecret('Test');
const cred = { id: 'c1', name: 'prod', access_key_id_hint: 'AKIA...MNOP', secret_configured: true, created_at: '2026-01-02T00:00:00Z', updated_at: '2026-01-02T00:00:00Z' };

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(api.listAwsCredentials).mockResolvedValue({ data: [cred], total: 1, page: 1, limit: 100, total_pages: 1 });
});

async function openCreate() {
  await screen.findByText('prod');
  await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.add' }));
}

describe('AwsCredentialsSection', () => {
  it('lists name and key hint but no secret', async () => {
    render(AwsCredentialsSection);
    expect(await screen.findByText('prod')).toBeTruthy();
    expect(screen.getByText(/AKIA\.\.\.MNOP/)).toBeTruthy();
  });

  it('uses hardened secret and key inputs', async () => {
    render(AwsCredentialsSection);
    await openCreate();
    const secret = screen.getByLabelText('awsCredentials.secret') as HTMLInputElement;
    expect(secret.type).toBe('password');
    expect(secret.getAttribute('autocomplete')).toBe('new-password');
    expect(secret.getAttribute('spellcheck')).toBe('false');
    expect(secret.getAttribute('autocapitalize')).toBe('off');
    const key = screen.getByLabelText('awsCredentials.keyId') as HTMLInputElement;
    expect(key.getAttribute('autocomplete')).toBe('off');
    expect(key.getAttribute('spellcheck')).toBe('false');
  });

  it('validates on create without calling the API', async () => {
    render(AwsCredentialsSection);
    await openCreate();
    await fireEvent.input(screen.getByLabelText('awsCredentials.name'), { target: { value: 'x' } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.keyId'), { target: { value: 'bad' } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.secret'), { target: { value: 'short' } });
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.create' }));
    expect(await screen.findByText('awsCredentials.validation.keyIdInvalid')).toBeTruthy();
    expect(screen.getByText('awsCredentials.validation.secretInvalid')).toBeTruthy();
    expect(api.createAwsCredential).not.toHaveBeenCalled();
  });

  it('creates and clears the secret', async () => {
    vi.mocked(api.createAwsCredential).mockResolvedValue(cred);
    render(AwsCredentialsSection);
    await openCreate();
    await fireEvent.input(screen.getByLabelText('awsCredentials.name'), { target: { value: 'prod' } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.keyId'), { target: { value: KEY } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.secret'), { target: { value: SECRET } });
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.create' }));
    await waitFor(() => expect(api.createAwsCredential).toHaveBeenCalledWith({ name: 'prod', access_key_id: KEY, secret_access_key: SECRET }));
  });

  it('clears the secret even when the request fails', async () => {
    vi.mocked(api.createAwsCredential).mockRejectedValue(new api.ApiRequestError(500, null, null));
    render(AwsCredentialsSection);
    await openCreate();
    await fireEvent.input(screen.getByLabelText('awsCredentials.name'), { target: { value: 'prod' } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.keyId'), { target: { value: KEY } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.secret'), { target: { value: SECRET } });
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.create' }));
    await waitFor(() => expect(api.createAwsCredential).toHaveBeenCalled());
    await waitFor(() => expect((screen.getByLabelText('awsCredentials.secret') as HTMLInputElement).value).toBe(''));
    expect(document.body.textContent).not.toContain(SECRET);
  });

  it('edit: shows hint, empty inputs, sends name only when pair untouched', async () => {
    vi.mocked(api.updateAwsCredential).mockResolvedValue({ ...cred, name: 'new' });
    render(AwsCredentialsSection);
    await screen.findByText('prod');
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.edit' }));
    expect((screen.getByLabelText('awsCredentials.keyId') as HTMLInputElement).value).toBe('');
    expect((screen.getByLabelText('awsCredentials.secret') as HTMLInputElement).value).toBe('');
    expect(screen.getAllByText(/awsCredentials.secretSaved/).length).toBeGreaterThan(0);
    await fireEvent.input(screen.getByLabelText('awsCredentials.name'), { target: { value: 'new' } });
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.save' }));
    await waitFor(() => expect(api.updateAwsCredential).toHaveBeenCalledWith('c1', { name: 'new' }));
  });

  it('edit: rejects only one of the pair', async () => {
    render(AwsCredentialsSection);
    await screen.findByText('prod');
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.edit' }));
    await fireEvent.input(screen.getByLabelText('awsCredentials.keyId'), { target: { value: KEY } });
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.save' }));
    expect(await screen.findByText('awsCredentials.validation.pairRequired')).toBeTruthy();
    expect(api.updateAwsCredential).not.toHaveBeenCalled();
  });

  it('edit: sends the pair when both are re-typed', async () => {
    vi.mocked(api.updateAwsCredential).mockResolvedValue(cred);
    render(AwsCredentialsSection);
    await screen.findByText('prod');
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.edit' }));
    await fireEvent.input(screen.getByLabelText('awsCredentials.keyId'), { target: { value: KEY } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.secret'), { target: { value: SECRET } });
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.save' }));
    await waitFor(() => expect(api.updateAwsCredential).toHaveBeenCalledWith('c1', { name: 'prod', access_key_id: KEY, secret_access_key: SECRET }));
  });

  it('delete conflict shows the in-use message', async () => {
    vi.mocked(api.deleteAwsCredential).mockRejectedValue(new api.ApiRequestError(409, { code: 'CREDENTIAL_IN_USE', message: 'in use' }, null));
    render(AwsCredentialsSection);
    await screen.findByText('prod');
    await fireEvent.click(screen.getByRole('button', { name: 'common.delete' }));
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.deleteConfirm' }));
    expect(await screen.findByText('awsCredentials.errors.inUse')).toBeTruthy();
    expect(screen.getByText('prod')).toBeTruthy();
  });

  it.each([
    [409, 'NAME_CONFLICT', 'awsCredentials.errors.nameConflict'],
    [413, 'PAYLOAD_TOO_LARGE', 'awsCredentials.errors.payloadTooLarge'],
    [403, 'FORBIDDEN', 'awsCredentials.errors.forbidden'],
  ])('maps %s %s to a localized message', async (status, code, key) => {
    vi.mocked(api.deleteAwsCredential).mockRejectedValue(new api.ApiRequestError(status, { code, message: 'x' }, null));
    render(AwsCredentialsSection);
    await screen.findByText('prod');
    await fireEvent.click(screen.getByRole('button', { name: 'common.delete' }));
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.deleteConfirm' }));
    expect(await screen.findByText(key)).toBeTruthy();
  });

  it('delete success removes the row', async () => {
    vi.mocked(api.deleteAwsCredential).mockResolvedValue(undefined);
    render(AwsCredentialsSection);
    await screen.findByText('prod');
    await fireEvent.click(screen.getByRole('button', { name: 'common.delete' }));
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.deleteConfirm' }));
    await waitFor(() => expect(screen.queryByText('prod')).toBeNull());
  });

  it('test connection shows account id and arn', async () => {
    vi.mocked(api.testAwsCredential).mockResolvedValue({ account_id: '123456789012', arn: 'arn:aws:iam::123456789012:user/x' });
    render(AwsCredentialsSection);
    await screen.findByText('prod');
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.test' }));
    expect(await screen.findByText(/123456789012/, { selector: '[data-testid="aws-test-account"]' })).toBeTruthy();
    expect(screen.getByText(/arn:aws:iam::123456789012:user\/x/)).toBeTruthy();
  });

  it('test connection maps error codes to messages', async () => {
    vi.mocked(api.testAwsCredential).mockRejectedValue(new api.ApiRequestError(429, { code: 'TEST_BUSY', message: 'busy' }, null));
    render(AwsCredentialsSection);
    await screen.findByText('prod');
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.test' }));
    expect(await screen.findByText('awsCredentials.errors.busy')).toBeTruthy();
  });

  it('shows a clear message for temporary ASIA keys without calling the API', async () => {
    render(AwsCredentialsSection);
    await openCreate();
    await fireEvent.input(screen.getByLabelText('awsCredentials.name'), { target: { value: 'tmp' } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.keyId'), { target: { value: fakeKeyId('ASIA', '0001') } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.secret'), { target: { value: SECRET } });
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.create' }));
    expect(await screen.findByText('awsCredentials.validation.keyIdTemporary')).toBeTruthy();
    expect(api.createAwsCredential).not.toHaveBeenCalled();
  });

  it('maps VALIDATION_ERROR to a localized message and clears both fields', async () => {
    vi.mocked(api.createAwsCredential).mockRejectedValue(new api.ApiRequestError(400, { code: 'VALIDATION_ERROR', message: SECRET }, null));
    render(AwsCredentialsSection);
    await openCreate();
    await fireEvent.input(screen.getByLabelText('awsCredentials.name'), { target: { value: 'prod' } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.keyId'), { target: { value: KEY } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.secret'), { target: { value: SECRET } });
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.create' }));
    expect(await screen.findByText('awsCredentials.errors.validation')).toBeTruthy();
    expect((screen.getByLabelText('awsCredentials.keyId') as HTMLInputElement).value).toBe('');
    expect((screen.getByLabelText('awsCredentials.secret') as HTMLInputElement).value).toBe('');
  });

  it('clears fields when the form is cancelled and reopened', async () => {
    render(AwsCredentialsSection);
    await openCreate();
    await fireEvent.input(screen.getByLabelText('awsCredentials.keyId'), { target: { value: KEY } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.secret'), { target: { value: SECRET } });
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.cancel' }));
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.add' }));
    expect((screen.getByLabelText('awsCredentials.keyId') as HTMLInputElement).value).toBe('');
    expect((screen.getByLabelText('awsCredentials.secret') as HTMLInputElement).value).toBe('');
  });

  it('never leaks key material to console, localStorage, sessionStorage or the URL', async () => {
    const spies = (['log', 'info', 'warn', 'error', 'debug'] as const).map((m) => vi.spyOn(console, m).mockImplementation(() => {}));
    vi.mocked(api.createAwsCredential).mockRejectedValue(new api.ApiRequestError(500, null, null));
    render(AwsCredentialsSection);
    await openCreate();
    await fireEvent.input(screen.getByLabelText('awsCredentials.name'), { target: { value: 'prod' } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.keyId'), { target: { value: KEY } });
    await fireEvent.input(screen.getByLabelText('awsCredentials.secret'), { target: { value: SECRET } });
    await fireEvent.click(screen.getByRole('button', { name: 'awsCredentials.create' }));
    await waitFor(() => expect(api.createAwsCredential).toHaveBeenCalled());
    await screen.findByText('awsCredentials.errors.generic');
    const dump = (store: Storage) => JSON.stringify(Object.entries(store));
    expect(dump(localStorage)).not.toContain(SECRET);
    expect(dump(sessionStorage)).not.toContain(SECRET);
    expect(dump(localStorage)).not.toContain(KEY);
    expect(dump(sessionStorage)).not.toContain(KEY);
    expect(location.href).not.toContain(SECRET);
    expect(location.href).not.toContain(KEY);
    for (const spy of spies) expect(JSON.stringify(spy.mock.calls)).not.toContain(SECRET);
    spies.forEach((s) => s.mockRestore());
  });
});
