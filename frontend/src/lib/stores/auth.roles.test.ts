import { afterEach, describe, expect, it } from 'vitest';
import { canWrite, clearToken, isAdmin, setUser } from './auth.svelte.ts';
import type { User, UserRole } from '../types.ts';

function user(role: UserRole, patch: Partial<User> = {}): User {
  return { id: 'u', email: 'u@example.com', role, enabled: true, must_change_password: false, created_at: '', ...patch };
}

describe('role helpers', () => {
  afterEach(() => clearToken());

  it('admin can write and administer', () => {
    setUser(user('admin'));
    expect(canWrite()).toBe(true);
    expect(isAdmin()).toBe(true);
  });
  it('read_write can write but not administer', () => {
    setUser(user('read_write'));
    expect(canWrite()).toBe(true);
    expect(isAdmin()).toBe(false);
  });
  it('read_only can neither write nor administer', () => {
    setUser(user('read_only'));
    expect(canWrite()).toBe(false);
    expect(isAdmin()).toBe(false);
  });
  it('disabled users and pending password changes lose write access', () => {
    setUser(user('read_write', { enabled: false }));
    expect(canWrite()).toBe(false);
    setUser(user('read_write', { must_change_password: true }));
    expect(canWrite()).toBe(false);
  });
  it('no session means no access', () => {
    expect(canWrite()).toBe(false);
  });
});
