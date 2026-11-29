import type { User } from '#lib/types.ts';

/**
 * AuthStore — JWT session management using Svelte 5 runes.
 *
 * Singleton module-level store that reads/writes JWT from localStorage.
 * Handles SSR gracefully by checking for window/localStorage availability.
 *
 * This file uses .svelte.ts extension to enable Svelte 5 rune transforms
 * at module level ($state, $derived).
 *
 * Requirements: 6.1, 6.2, 6.5, 6.7, 6.9
 */

const STORAGE_KEY = 'pulse_jwt';

function readTokenFromStorage(): string | null {
  if (typeof window === 'undefined') return null;
  try {
    return localStorage.getItem(STORAGE_KEY);
  } catch {
    // localStorage may be unavailable (e.g. private browsing in some browsers)
    return null;
  }
}

function writeTokenToStorage(token: string): void {
  if (typeof window === 'undefined') return;
  try {
    localStorage.setItem(STORAGE_KEY, token);
  } catch {
    // Silently fail — storage quota or access issue
  }
}

function removeTokenFromStorage(): void {
  if (typeof window === 'undefined') return;
  try {
    localStorage.removeItem(STORAGE_KEY);
  } catch {
    // Silently fail
  }
}

// --- Reactive state (Svelte 5 runes) ---

let user = $state<User | null>(null);

let token = $state<string | null>(readTokenFromStorage());
const authenticated = $derived(token !== null);

/**
 * Whether the user has an active session (JWT is present).
 * Exported as a getter function per Svelte 5 module rules
 * (cannot export $derived directly).
 */
export function isAuthenticated(): boolean {
  return authenticated;
}

/**
 * Return the current JWT token value.
 * Used by API client for Bearer header and WS client for query param.
 */
export function getToken(): string | null {
  return token;
}

/**
 * Store a new JWT token in state and localStorage.
 * Called after successful login.
 */
export function setToken(newToken: string): void {
  user = null;
  token = newToken;
  writeTokenToStorage(newToken);
}

/**
 * Clear the JWT from state and localStorage.
 * Called on logout or when a 401 is received.
 */
export function clearToken(): void {
  token = null;
  user = null;
  removeTokenFromStorage();
}

/** The server remains the authority for role and password-change restrictions. */
export function getUser(): User | null { return user; }
export function setUser(value: User): void { user = value; }
export function isAdmin(): boolean { return user?.enabled === true && user.role === 'admin' && !user.must_change_password; }
/** Administrators and read_write users may edit monitors and heartbeats. */
export function canWrite(): boolean {
  return user?.enabled === true && !user.must_change_password && (user.role === 'admin' || user.role === 'read_write');
}
export function mustChangePassword(): boolean { return user?.must_change_password === true; }
export function setSession(session: { token: string; user: User }): void {
  setToken(session.token);
  setUser(session.user);
}
export function requirePasswordChange(): void {
  if (user) user = { ...user, must_change_password: true };
}
