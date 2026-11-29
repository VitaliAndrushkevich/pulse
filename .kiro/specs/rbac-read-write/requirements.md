# Requirements Document

## Introduction

Pulse already supports multiple users with roles `admin` and `read_only` (migrations 018/019, `UserHandler`, `UsersSection.svelte`). This feature adds a third role, `read_write`, and lets every user manage their own API tokens. Existing behavior of `admin` and `read_only` is preserved.

## Glossary

- **Role**: one of `read_only`, `read_write`, `admin`, stored in `users.role`.
- **Authorization_Middleware**: the role check in `backend/internal/api/router.go`.
- **Monitor_Resources**: monitors, heartbeats, tags, and monitor notification bindings.
- **Admin_Resources**: `/api/v1/users`, `/api/v1/notifications/*` (channels, SMTP settings), and monitor credentials.
- **Own_Tokens**: API tokens whose `user_id` equals the caller's user id.

## Requirements

### Requirement 1: read_write role

**User Story:** As an administrator, I want a role that edits monitors without admin power, so that I can delegate daily work safely.

#### Acceptance Criteria

1. THE users table SHALL accept the role value `read_write` (migration 023); existing rows SHALL keep their role.
2. WHEN an admin creates or updates a user with role `read_write`, THE UserHandler SHALL accept it; any other unknown role SHALL still return a validation error.
3. WHEN a `read_write` user sends a read request (GET/HEAD) to Monitor_Resources, THE API SHALL return the same data as for `admin`, except secrets (unchanged rules).
4. WHEN a `read_write` user sends POST/PUT/PATCH/DELETE to Monitor_Resources, THE Authorization_Middleware SHALL allow it.
5. WHEN a `read_write` user sends any request to Admin_Resources (except GET of non-secret data already allowed to read_only), THE Authorization_Middleware SHALL return 403 `FORBIDDEN`.
6. THE `monitor settings` field SHALL be hidden (`{}`) for `read_only` only; `read_write` SHALL see settings (needed for editing).

### Requirement 2: read_only and admin unchanged

#### Acceptance Criteria

1. WHEN a `read_only` user sends a write request, THE API SHALL return 403 `FORBIDDEN`.
2. THE `admin` role SHALL keep access to all endpoints.
3. A disabled user, or a user with a stale `session_version`, SHALL still be rejected as today.
4. WHEN `must_change_password` is true, all roles SHALL get `PASSWORD_CHANGE_REQUIRED` except account routes, as today.

### Requirement 3: Own API tokens for every role

#### Acceptance Criteria

1. WHEN any enabled user calls `GET/POST/DELETE /api/v1/tokens` with a JWT session, THE API SHALL allow it, scoped to Own_Tokens only.
2. WHEN a request authenticated by an API token calls `POST /api/v1/tokens`, THE API SHALL return 403 (tokens cannot mint tokens).
3. THE effective role of an API token SHALL equal its owner's current role on every request; no separate token scopes or service accounts.
4. WHEN a user is disabled or deleted, THEIR tokens SHALL stop working immediately.
5. A user SHALL NOT list or delete tokens of other users.

### Requirement 4: UI

#### Acceptance Criteria

1. THE users form SHALL offer the three roles with localized labels.
2. WHEN the role is `read_only`, THE UI SHALL hide create/edit/delete controls for Monitor_Resources. Notification bindings, delivery logs and the credentials form stay administrator-only in the UI, because choosing a channel needs `/notifications/channels` (Admin_Resources).
3. WHEN the role is not `admin`, THE UI SHALL hide Admin_Resources sections (users, channels, SMTP) and show the tokens section.
4. ALL new strings SHALL use `t()` with keys in every locale file; `pnpm validate-locales` SHALL pass.

### Requirement 5: Contract and compatibility

#### Acceptance Criteria

1. `backend/api/openapi.yaml` SHALL list the `read_write` role and the changed `/tokens` access in the same commit.
2. THE MCP server SHALL need no change (no consumed endpoint changes shape); this SHALL be confirmed in review.
3. `GET /auth/me` SHALL return the role so the UI can gate controls.
