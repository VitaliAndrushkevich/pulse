import type { User } from './types';

/** Shared UI policy. API middleware independently enforces every permission. */

/** Pages only administrators may open (notification channels, AWS discovery). */
export function isAdminRoute(path: string): boolean {
  return ['/notifications', '/discovery'].some((root) => path === root || path.startsWith(root + '/'));
}

/** Pages that edit monitors or heartbeats: administrators and read_write users. */
export function isWriteRoute(path: string): boolean {
  return /^\/(monitors|heartbeats)\/(create|[^/]+\/edit)\/?$/.test(path);
}

export function canAccessRoute(user: User | null, path: string): boolean {
  if (!user || !user.enabled) return false;
  if (user.must_change_password) return path === '/change-password';
  if (user.role === 'admin') return true;
  if (isAdminRoute(path)) return false;
  if (isWriteRoute(path)) return user.role === 'read_write';
  return true;
}
