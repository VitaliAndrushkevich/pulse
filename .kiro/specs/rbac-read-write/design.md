# Design Document

## Overview

Replace the binary "admin vs everyone else" write rule in the auth middleware with a small permission function based on role, method and path. Keep one source of truth for roles on the backend.

## Backend

- `backend/migrations/023_read_write_role.{up,down}.sql`: drop and recreate the `users.role` CHECK as `('admin','read_write','read_only')`. Down: first set `read_write` rows to `read_only`, then restore the old CHECK.
- New helper in `backend/internal/api/middleware/` (or `router.go`): `func allowed(role, method, path, authType string) bool`. Pure function, table-tested.
  - Account routes (`/auth/me`, `/auth/password`): JWT only, any role (unchanged).
  - `/api/v1/tokens*`: any role, own tokens (handler already filters by `user_id`); `POST` requires `auth_type == "jwt"`.
  - Admin_Resources (`/users`, `/notifications`, `/credentials`): `admin` only.
  - GET/HEAD elsewhere: any role.
  - Other writes: `admin` or `read_write`.
- `UserHandler.validRole` accepts the three roles (single `roles` set shared with the middleware).
- `monitorResponseForViewer` is unchanged: only `read_only` hides settings.
- `openapi.yaml`: role enum, `/tokens` description and 403 on token-authenticated POST.

## Frontend

- Auth store exposes `role`; derived `canWrite` (`admin|read_write`) and `isAdmin`.
- Gate buttons/routes in monitors, heartbeats, tags; settings sections gated by `isAdmin`; tokens section always shown.
- Role selector in `UsersSection.svelte` gets the third option. Locale keys added to all 13 files.

## Testing (TDD)

1. Table test for `allowed()` covering role x method x path x authType (red first).
2. Router-level tests with a fake user per role (existing handler test style).
3. Handler tests: create/update user with `read_write`; reject unknown role; token create via token auth returns 403; cross-user token list isolation.
4. Migration test: CHECK accepts `read_write` (DB-gated, run only after `pg_isready`).
5. Frontend (Vitest): gating by role; `pnpm check`, `validate-locales`, `build`.

## Risks

- Migration down loses the `read_write` distinction (documented).
- Path-prefix matching must not let `/monitors/{id}/credentials` slip through: covered by tests.
