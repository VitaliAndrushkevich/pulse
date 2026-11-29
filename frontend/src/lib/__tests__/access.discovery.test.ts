import { describe, expect, it } from 'vitest';
import { canAccessRoute } from '../access';
import type { User } from '../types';

const base: User = { id: 'u', email: 'u@example.com', role: 'admin', enabled: true, must_change_password: false, created_at: '' };

describe('discovery route permissions', () => {
  const paths = ['/discovery', '/discovery/create', '/discovery/abc', '/discovery/abc/edit'];
  it('allows admins', () => {
    for (const p of paths) expect(canAccessRoute(base, p), p).toBe(true);
  });
  it('denies read_write and read_only users', () => {
    for (const role of ['read_write', 'read_only'] as const) {
      for (const p of paths) expect(canAccessRoute({ ...base, role }, p), `${role} ${p}`).toBe(false);
    }
  });
});
