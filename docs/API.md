# API Usage

Pulse exposes a REST API under `/api/v1`. All endpoints return JSON with the error envelope `{ "error": { "code": "...", "message": "..." } }` on failure.

## Login

```bash
curl -X POST http://localhost:8080/api/v1/auth/login \
  -H "Content-Type: application/json" \
  -d '{"email": "admin@example.com", "password": "your-password"}'
```

Response:

```json
{
  "token": "eyJhbGciOi...",
  "expires_at": "2026-10-18T12:00:00Z",
  "user": {
    "id": "uuid",
    "email": "admin@example.com",
    "role": "admin",
    "enabled": true,
    "must_change_password": false,
    "created_at": "2026-10-17T12:00:00Z"
  }
}
```

## Users and roles

Pulse has no public registration. First-run setup creates an admin; existing
accounts remain admins after upgrading. Administrators manage users in Settings
or through these endpoints:

| Endpoint | Purpose |
| --- | --- |
| `GET /auth/me` | Current user, wrapped in `{ "user": ... }`; JWT required |
| `PUT /auth/password` | Change own password; JWT required |
| `GET /users?page=1&limit=20` | Paginated users; admin only |
| `POST /users` | Create user with `email`, `password`, `role`; admin only |
| `PATCH /users/{id}` | Update `role` and/or `enabled`; admin only |
| `POST /users/{id}/reset-password` | Assign temporary `password`; admin only |

Paths in this table are relative to `/api/v1`. Roles are `admin`, `read_write`, and `read_only`.

| Action | `read_only` | `read_write` | `admin` |
| --- | --- | --- | --- |
| View monitors, heartbeats, tags, incidents | yes | yes | yes |
| Create, edit, delete monitors, heartbeats, tags | no | yes | yes |
| Users, notification channels, SMTP, credentials | no | no | yes |
| Manage own API tokens | yes | yes | yes |

Monitor settings are redacted to `{}` for read-only users only.

A monitor that holds stored credentials can only be repointed by an admin:
`PUT /monitors/{id}` from another role that changes `type` or `target` returns
`403 CREDENTIALS_LOCKED`. Credentials are sent to the monitor's current target,
so this stops a `read_write` user from redirecting a secret to their own server.

Every role manages its own API tokens (`GET`, `POST`, `DELETE /tokens`). Creating
a token requires a JWT session: a request authenticated by an API token gets
`403 FORBIDDEN`. A token has no scopes of its own and uses its owner's current
role on every request.

Creation and administrative password resets set `must_change_password: true`.
That user must call `PUT /auth/password` with `current_password` and a different
`new_password` (8–72 bytes) before using monitoring APIs or WebSockets. Restricted
JWT requests return `403 PASSWORD_CHANGE_REQUIRED`. Password changes return the
same session envelope as login; replace the old JWT with the returned token.
The profile endpoint remains available during this restricted state.

Disabling, role changes, password changes, and password resets invalidate existing
JWT sessions. API tokens use the owner's current role and cannot access the API
while the account is disabled or awaiting a password change. Existing WebSocket
connections revalidate credentials every 54 seconds. Admins cannot disable or
demote themselves or remove the last active admin.

See [multiuser design and operational details](MULTIUSER.md). The full request,
response, and error contract is in `backend/api/openapi.yaml`.

## Create a Monitor

```bash
curl -X POST http://localhost:8080/api/v1/monitors \
  -H "Authorization: Bearer <token>" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "My API",
    "type": "http",
    "target": "https://api.example.com/health",
    "interval_seconds": 60
  }'
```

## Create a gRPC Monitor

```bash
curl -X POST http://localhost:8080/api/v1/monitors \
  -H "Authorization: Bearer <token>" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "gRPC Health Check",
    "type": "grpc",
    "target": "grpc.example.com:443",
    "interval_seconds": 30,
    "timeout_seconds": 10,
    "settings": {
      "service_method": "grpc.health.v1.Health/Check",
      "tls_mode": "tls",
      "ssl_expiry_threshold": 30
    }
  }'
```

## List Monitors

```bash
curl http://localhost:8080/api/v1/monitors?page=1&limit=20 \
  -H "Authorization: Bearer <token>"
```

## WebSocket (Real-time Updates)

```bash
# Connect with wscat or any WebSocket client
wscat -c "ws://localhost:8080/ws?token=<jwt_token>"
```

Messages follow the envelope format:

```json
{ "type": "monitor_status", "payload": { "id": "uuid", "status": "up", "latency_ms": 42 } }
```

## Heartbeats (push monitoring)

Heartbeat monitors are the inverse of active checks: instead of Pulse probing a target,
an external job (cron, backup script, scheduled task) pings Pulse on every successful run.
If a ping does not arrive within `expected_interval_seconds + grace_seconds`, the heartbeat
transitions to `down`.

Create a heartbeat and capture the ping URL (the raw ping token is returned **only once**,
on create and on rotate-token):

```bash
curl -X POST http://localhost:8080/api/v1/heartbeats \
  -H "Authorization: Bearer <token>" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "Nightly Backup",
    "expected_interval_seconds": 86400,
    "grace_seconds": 3600
  }'
```

Response (`201`) includes `ping_token`, `ping_url`, and `ping_fail_url`. `ping_url` /
`ping_fail_url` are omitted when `PULSE_BASE_URL` is not set — construct them manually as
`<base>/ping/<ping_token>` and `<base>/ping/<ping_token>/fail`.

Create and `PUT` accept an optional `history_retention_days` (integer `1`–`365`, default `30`);
out-of-range values return `400 INVALID_RETENTION_PERIOD`. It mirrors the per-monitor retention
setting and controls how long heartbeat events (one per ping success, explicit fail, and
missed-run transition) are kept before the retention service prunes them. The retained events are
exposed through `GET /api/v1/heartbeats/{id}/history` (see below).

The history endpoint returns the discrete event timeline plus a summary and mirrors monitor
history for parameter handling:

```bash
curl -H "Authorization: Bearer <token>" \
  "http://localhost:8080/api/v1/heartbeats/<id>/history?from=2026-10-16T00:00:00Z&to=2026-10-17T00:00:00Z"
```

- `from`/`to` are RFC 3339 timestamps; the range defaults to the last 24 hours when omitted and
  is clamped to the heartbeat's `history_retention_days` (`truncated: true` when clamping occurs).
- `step` (seconds, `60`–`86400`) is accepted and validated for symmetry with monitor history but
  is inert in v1 — there is no server-side bucketing, so it is ignored.
- The response contains `events` (each with `event_type` of `success`/`fail`/`missed`, optional
  `previous_state`, and `occurred_at`) and a `summary` (`uptime_percent` — null when there are no
  events — plus `success_count`, `fail_count`, `missed_count`, `total_events`).
- Available only when the TimescaleDB history store is configured; otherwise the route is not
  registered.

Report a successful run from your job (no auth — possession of the token in the URL is the
authorization; GET and POST both work, request bodies are ignored):

```bash
curl http://localhost:8080/ping/<ping_token>
```

Report an explicit failure (transitions the heartbeat to `down` without advancing the last
success time):

```bash
curl http://localhost:8080/ping/<ping_token>/fail
```

An unknown, malformed, or rotated token returns a minimal `404`.

For AWS Lambda, EventBridge Scheduler and EventBridge API destinations, see
[AWS-HEARTBEATS.md](AWS-HEARTBEATS.md).

> **Note:** Heartbeat notification bindings (`heartbeat_missed`, `heartbeat_recovered`
> triggers) are delivered through the regular notification dispatcher: the missed-run
> sweep and ping/fail ingestion both hand state changes to it. State changes are also
> persisted, broadcast over WebSocket, and reflected in Prometheus metrics.

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/api/v1/heartbeats` | List heartbeats (paginated; no raw token) |
| `POST` | `/api/v1/heartbeats` | Create heartbeat (returns ping token once) |
| `GET` | `/api/v1/heartbeats/{id}` | Get heartbeat details (no raw token) |
| `PUT` | `/api/v1/heartbeats/{id}` | Create or update heartbeat (idempotent; never rotates token) |
| `DELETE` | `/api/v1/heartbeats/{id}` | Delete heartbeat (cascades tags and bindings) |
| `POST` | `/api/v1/heartbeats/{id}/rotate-token` | Issue a new ping token (invalidates old URLs) |
| `GET` | `/api/v1/heartbeats/{id}/history` | Event timeline + summary (TimescaleDB; only when configured) |
| `GET` | `/api/v1/heartbeats/{id}/notification-bindings` | List bindings for heartbeat |
| `POST` | `/api/v1/heartbeats/{id}/notification-bindings` | Create binding (`heartbeat_missed`/`heartbeat_recovered`) |
| `PUT` | `/api/v1/heartbeats/{id}/notification-bindings/{bindingId}` | Update binding |
| `DELETE` | `/api/v1/heartbeats/{id}/notification-bindings/{bindingId}` | Delete binding |
| `GET`/`POST` | `/ping/{token}` | Report a successful run (root-level, no auth) |
| `GET`/`POST` | `/ping/{token}/fail` | Report an explicit failure (root-level, no auth) |

## Endpoints

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/api/v1/monitors` | List monitors (paginated) |
| `POST` | `/api/v1/monitors` | Create monitor |
| `GET` | `/api/v1/monitors/{id}` | Get monitor details |
| `PUT` | `/api/v1/monitors/{id}` | Create or update monitor (idempotent) |
| `DELETE` | `/api/v1/monitors/{id}` | Delete monitor |
| `GET` | `/api/v1/monitors/{id}/history` | Check history (TimescaleDB, 7-day window) |
| `POST` | `/api/v1/monitors/{id}/credentials` | Create monitor credential |
| `GET` | `/api/v1/monitors/{id}/credentials` | List monitor credentials (values redacted) |
| `PUT` | `/api/v1/monitors/{id}/credentials/{credentialId}` | Update credential |
| `DELETE` | `/api/v1/monitors/{id}/credentials/{credentialId}` | Delete credential |
| `GET` | `/api/v1/aws-credentials` | List AWS credentials (admin session only, masked) |
| `POST` | `/api/v1/aws-credentials` | Store AWS IAM user access key |
| `GET` | `/api/v1/aws-credentials/{id}` | Get AWS credential (masked) |
| `PUT` | `/api/v1/aws-credentials/{id}` | Rename / replace key pair |
| `DELETE` | `/api/v1/aws-credentials/{id}` | Delete (409 `CREDENTIAL_IN_USE` if referenced) |
| `POST` | `/api/v1/aws-credentials/{id}/test` | Verify via `sts:GetCallerIdentity` |
| `GET` | `/api/v1/discovery-sources` | List ALB/NLB discovery sources (admin session only) |
| `POST` | `/api/v1/discovery-sources` | Create a discovery source |
| `POST` | `/api/v1/discovery-sources/preview` | Dry-run a draft configuration (nothing stored) |
| `GET` | `/api/v1/discovery-sources/{id}` | Get a source with resource counts |
| `PUT` | `/api/v1/discovery-sources/{id}` | Replace a source (idempotent) |
| `DELETE` | `/api/v1/discovery-sources/{id}` | Delete; created monitors are kept |
| `POST` | `/api/v1/discovery-sources/{id}/scan` | Start a scan now (`202`, `409 SCAN_IN_PROGRESS`, or `429 SCAN_BUSY`) |
| `POST` | `/api/v1/discovery-sources/{id}/test` | Verify credential/role via `sts:GetCallerIdentity` |
| `GET` | `/api/v1/discovery-sources/{id}/resources` | Discovered listeners (`state`, `page`, `limit`) |
| `POST` | `/api/v1/discovery-sources/{id}/resources/import` | Create monitors for resources (max 100) |
| `POST` | `/api/v1/discovery-sources/{id}/resources/ignore` | Ignore resources (`new` to `ignored`) |
| `POST` | `/api/v1/discovery-sources/{id}/resources/unignore` | Stop ignoring (`ignored` to `new`) |
| `GET` | `/api/v1/incidents` | List incidents (paginated) |
| `GET` | `/api/v1/monitors/{id}/incidents` | Per-monitor incidents |
| `POST` | `/api/v1/secrets` | Create a secret |
| `GET` | `/api/v1/secrets` | List secrets (values redacted) |
| `POST` | `/api/v1/tokens` | Create own API token (JWT session required, any role) |
| `POST` | `/api/v1/monitors/{id}/proto-source` | Upload proto files for gRPC monitor |
| `POST` | `/api/v1/monitors/{id}/proto-source/reflect` | Trigger Server Reflection for gRPC monitor |
| `GET` | `/api/v1/monitors/{id}/proto-source` | Get proto source metadata |
| `DELETE` | `/api/v1/monitors/{id}/proto-source` | Delete proto source |
| `POST` | `/api/v1/grpc/reflect` | Ad-hoc Server Reflection (no monitor required) |
| `POST` | `/api/v1/grpc/parse-proto` | Ad-hoc proto file parsing (no monitor required) |
| `POST` | `/api/v1/notifications/channels` | Create notification channel |
| `GET` | `/api/v1/notifications/channels` | List notification channels |
| `GET` | `/api/v1/notifications/channels/{id}` | Get channel details |
| `PUT` | `/api/v1/notifications/channels/{id}` | Update channel |
| `DELETE` | `/api/v1/notifications/channels/{id}` | Delete channel |
| `POST` | `/api/v1/notifications/channels/{id}/test` | Send test notification |
| `POST` | `/api/v1/notifications/channels/test` | Test unsaved channel configuration without persistence |
| `GET` | `/api/v1/notifications/channels/{id}/delivery-logs` | Delivery log for channel |
| `GET` | `/api/v1/notifications/template-variables` | Available template variables |
| `GET` | `/api/v1/notifications/smtp-settings` | Get SMTP config |
| `PUT` | `/api/v1/notifications/smtp-settings` | Create/update SMTP settings |
| `DELETE` | `/api/v1/notifications/smtp-settings` | Remove SMTP settings |
| `POST` | `/api/v1/notifications/smtp-settings/test` | Test SMTP connection |
| `POST` | `/api/v1/monitors/{id}/notification-bindings` | Create notification binding |
| `GET` | `/api/v1/monitors/{id}/notification-bindings` | List bindings for monitor |
| `PUT` | `/api/v1/monitors/{id}/notification-bindings/{bindingId}` | Update binding |
| `DELETE` | `/api/v1/monitors/{id}/notification-bindings/{bindingId}` | Delete binding |
| `GET` | `/healthz` | Health check |
| `GET` | `/metrics` | Prometheus metrics (optional Basic Auth) |

Full API reference: [`backend/api/openapi.yaml`](../backend/api/openapi.yaml)

### Native notification configuration and secret updates

Channel types are `email`, `webhook`, `slack`, `telegram`, `matrix`, and `sns`.
Create with `POST /api/v1/notifications/channels` and update with
`PUT /api/v1/notifications/channels/{id}`. Example request bodies (dummy secrets):

```json
{"name":"Operations Slack","type":"slack","config":{"webhook_url":"https://hooks.slack.com/services/T000/B000/EXAMPLE"}}
```

```json
{"name":"Operations Telegram","type":"telegram","config":{"bot_token":"123456:EXAMPLE","chat_id":"-100123456789","message_thread_id":7}}
```

```json
{"name":"Operations Matrix","type":"matrix","config":{"homeserver_url":"https://matrix.example.org","room_id":"!operations:example.org","access_token":"EXAMPLE"}}
```

```json
{"name":"Operations SNS","type":"sns","config":{"topic_arn":"arn:aws:sns:eu-west-1:111122223333:pulse-alerts","aws_credential_id":"11111111-1111-4111-8111-111111111111"}}
```

`sns` stores no secret: `aws_credential_id` must reference an existing AWS
credential (`/api/v1/aws-credentials`), otherwise the request fails with 400
`VALIDATION_ERROR` ("aws_credential_id not found"). `topic_arn` must be a valid SNS
topic ARN; its region is parsed from it. `message_group_id` (1-128 printable
ASCII characters, default `pulse`) is accepted only for FIFO topics (ARN ending
in `.fifo`). Unknown fields are ignored and never stored. Read responses return
`topic_arn`, `region`, `aws_credential_id`, `aws_credential_name` and, for FIFO
topics, `message_group_id`; there is no `*_configured` flag. Deleting an AWS
credential that an SNS channel uses returns 409 `CREDENTIAL_IN_USE`.

Native read responses for the other types omit secret fields and include `webhook_url_configured`,
`bot_token_configured`, or `access_token_configured`. On updates, omit a secret
to preserve it; send a new nonempty string to replace it. Creation or changing
channel type requires the new type's secret. Public config fields are replaced.

Webhook read responses return header `name` and `value_configured`, omitting
`value`. In an update, a header with omitted `value` preserves the existing
case-insensitive name's secret; a string replaces it (including `""`); an absent
row removes the header. Duplicate names are rejected. A renamed/new header
requires a value. `[REDACTED]` is reserved for compatibility: it preserves an
existing matching value and is rejected for a new header.

For a draft test, POST the same body to `/api/v1/notifications/channels/test`.
Include `existing_channel_id` when resolving retained secrets during editing:

```json
{"name":"Operations Telegram","type":"telegram","existing_channel_id":"11111111-1111-4111-8111-111111111111","config":{"chat_id":"-100987654321"}}
```

Tests return `{"success":true,"channel_type":"telegram"}` or a result with
`success:false` and a sanitized `error`. Saved-channel tests also include
`channel_id`; draft tests omit it. Validation/authentication errors use the API
error envelope. Four concurrent test slots are available; a busy server returns
HTTP 429 with code `TEST_BUSY`. Tests send real messages, have a 10-second deadline,
and do not persist configuration, create delivery logs, or schedule retries.

See [provider setup, limitations, and recovery](NOTIFICATIONS.md).

## Metrics Authentication

The `/metrics` endpoint can be protected with HTTP Basic Auth by setting `PULSE_METRICS_USER` and `PULSE_METRICS_PASSWORD`. When both variables are set, Prometheus must include credentials in its scrape config:

```yaml
scrape_configs:
  - job_name: pulse
    basic_auth:
      username: prometheus
      password: your-secret
    static_configs:
      - targets: ['localhost:8080']
```

When either variable is empty, `/metrics` is served without authentication.

## AWS Credentials

Stored IAM user access keys for AWS integrations. All routes require an administrator **session** (JWT), **including `GET`**; requests authenticated with an API token are rejected with `403 FORBIDDEN`. Keys are encrypted at rest (AES-256-GCM, `PULSE_SECRET_KEY`); the access key id and secret are never returned or logged. Request bodies are limited to 4 KiB.

Create (`POST /api/v1/aws-credentials`):

```json
{ "name": "prod-readonly", "access_key_id": "AKIA<16 chars>", "secret_access_key": "<40 chars>" }
```

Response `201` (same shape for `GET`, `PUT`; `GET` list wraps it in `{data,total,page,limit,total_pages}`):

```json
{
  "id": "0b0f5c1e-6a58-4b0e-9d58-5b8f2c4f8a11",
  "name": "prod-readonly",
  "access_key_id_hint": "AKIA...XXXX",
  "secret_configured": true,
  "created_at": "2026-01-01T00:00:00Z",
  "updated_at": "2026-01-01T00:00:00Z"
}
```

Rules: `access_key_id` must match `^AKIA[A-Z0-9]{16}$` (temporary `ASIA...` keys are rejected) and `secret_access_key` `^[A-Za-z0-9/+=]{40}$`. `name` is 1-100 characters after trimming and unique case-insensitively (`409 NAME_CONFLICT`). `PUT` requires `name`; `access_key_id` and `secret_access_key` are optional but must be sent together, otherwise `400 VALIDATION_ERROR`. When omitted the stored key is kept.

`DELETE` returns `204`, or `409 CREDENTIAL_IN_USE` while a resource references it.

`POST /api/v1/aws-credentials/{id}/test` calls `sts:GetCallerIdentity` (10 s deadline, max 4 concurrent, else `429 TEST_BUSY`):

```json
{ "account_id": "123456789012", "arn": "arn:aws:iam::123456789012:user/pulse" }
```

Failures use fixed codes only: `422 AWS_AUTH_FAILED`, `502 AWS_UNREACHABLE`. AWS error text is never returned.

## ALB/NLB Discovery Sources

A discovery source scans AWS load balancer listeners and creates **ordinary monitors**; see [AWS-DISCOVERY.md](AWS-DISCOVERY.md) for the concept. All `/api/v1/discovery-sources` routes require an administrator **session** (JWT), including `GET`; API tokens and non-admin roles get `403 FORBIDDEN`. Request bodies are limited to 16 KiB (`413 PAYLOAD_TOO_LARGE`) and unknown fields are rejected. The full schema is in `backend/api/openapi.yaml`.

Create (`POST /api/v1/discovery-sources`):

```json
{
  "name": "prod-eu",
  "mode": "auto",
  "aws_credential_id": "0b0f5c1e-6a58-4b0e-9d58-5b8f2c4f8a11",
  "role_arn": "arn:aws:iam::444455556666:role/PulseDiscovery",
  "external_id": "<write-only>",
  "regions": ["eu-west-1", "eu-central-1"],
  "lb_types": ["application", "network"],
  "schemes": ["internet-facing"],
  "include_tags": [{ "key": "env", "values": ["prod"] }],
  "exclude_tags": [{ "key": "team", "values": ["sandbox"] }],
  "scan_interval_seconds": 3600,
  "max_monitors": 100,
  "allow_host_tag": false,
  "monitor_template": {
    "interval_seconds": 60,
    "timeout_seconds": 10,
    "http_path": "/",
    "use_target_group_health_path": true,
    "skip_tls_verify": false,
    "follow_redirects": false
  }
}
```

Rules: `mode` is `auto` or `manual`; `regions` has 1-20 entries matching `^[a-z]{2}(-[a-z]+)+-\d$`; `role_arn` must be an IAM role ARN; `external_id` (2-1224 characters from `[A-Za-z0-9_+=,.@:/-]`) needs `role_arn` and is **write-only**: responses only carry `external_id_configured`. On `PUT`, omitting `external_id` keeps the stored value only while `role_arn` is unchanged (changing or removing the role clears it, so an external id is never sent to another role) and `""` clears it. `allow_host_tag` (boolean, default `false`, omitted on `PUT` means `false`) makes Pulse honour the `pulse:host` load balancer tag; it is off by default because anyone who can tag a load balancer could otherwise point Pulse at a hostname of their choosing, and even when on single-label names, `localhost`, IP literals and the suffixes `.local`, `.localhost`, `.internal`, `.svc`, `.cluster.local`, `.lan`, `.home.arpa`, `.corp` are rejected (see [AWS-DISCOVERY.md](AWS-DISCOVERY.md)). `scan_interval_seconds` is 900-86400 (default 3600), `max_monitors` 1-1000 (default 100). Tag filters: at most 10 per list, key 1-128 characters, up to 20 values of up to 256 characters; include items are ANDed, values within an item ORed, no values means "key exists". Load balancers tagged `pulse:ignore=true` are always excluded. `skip_tls_verify` defaults to `false`; enabling it weakens security. Errors: `400 VALIDATION_ERROR`, `INVALID_ID`, `404 NOT_FOUND`, `409 NAME_CONFLICT`, `409 SCAN_IN_PROGRESS` (also for `resources/import` while a scan or import holds the source lease), `413`, `422 AWS_AUTH_FAILED`, `429 TEST_BUSY`, `429 SCAN_BUSY`, `502 AWS_UNREACHABLE`, `503 SERVICE_UNAVAILABLE`.

Response (`201`, `200`; the list wraps it in `{data,total,page,limit,total_pages}`) adds `id`, `external_id_configured`, `resource_counts` (`new`, `ignored`, `monitored`, `vanished`), `scanning`, `last_scan_at`, `last_scan_status` (`ok`, `partial`, `error`), `last_scan_error` and timestamps.

`POST .../test` returns `{ "account_id": "...", "arn": "..." }` (10 s, max 4 concurrent). `POST .../preview` takes the same body as create (`name` optional; `source_id` reuses the stored external id when `role_arn` matches the stored one) and returns `{ "resources": [...], "region_errors": [...], "truncated": false }` with the monitor each listener would become (30 s, max 2 concurrent, else `429 TEST_BUSY`).

`POST .../resources/import`, `ignore` and `unignore` take `{ "resource_ids": ["<uuid>", ...] }` (1-100). Import returns `{ "created": [{ "resource_id", "monitor_id" }], "skipped": [{ "resource_id", "reason" }] }`; ignore/unignore return `{ "updated": <n> }`.
