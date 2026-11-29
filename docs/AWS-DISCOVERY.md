# ALB/NLB auto-discovery

Pulse can scan AWS Application and Network Load Balancer listeners and create
**ordinary monitors** for them. A *discovery source* is configuration, not a
monitor. Monitors it creates behave like any other monitor (same scheduler,
tags, metrics, notifications and WebSocket updates) and **keep working if the
source is deleted**: only the link is removed.

All discovery endpoints (`/api/v1/discovery-sources`) require an administrator
browser session. API tokens and non-admin roles get `403`. See
[API.md](API.md) and `backend/api/openapi.yaml` for the contract, and
[AWS-IAM.md](AWS-IAM.md) for the IAM setup.

## Concepts

| Term | Meaning |
|------|---------|
| Source | Which AWS credential (and optional role), regions, load balancer types, schemes, tag filters, scan interval and monitor template to use. |
| Resource | One load balancer **listener** found by a scan, with a state. |
| Mode | `auto` creates monitors for new listeners (up to `max_monitors`). `manual` only lists them; you import the ones you want. |

Resource states: `new` (found, no monitor), `monitored` (a monitor exists),
`ignored` (you or a rule decided not to monitor it), `vanished` (not seen in a
successful scan of its region).

## Credentials

Discovery always uses a key stored under **AWS credentials**; it never uses the
ambient credential chain, even when `PULSE_AWS_ALLOW_AMBIENT_CREDENTIALS=true`.

1. **Direct**: the stored key reads the load balancers of the chosen regions.
2. **AssumeRole**: set `role_arn` (and usually `external_id`). Pulse uses the
   stored key to assume the role (session name `pulse-discovery`, 15 minutes,
   cached and renewed) and scans with the temporary credentials. Use this for
   other AWS accounts. Setup is in [AWS-IAM.md](AWS-IAM.md#8-discovery-across-accounts-with-assumerole).

The external id is encrypted at rest, write-only (the API returns only
`external_id_configured`) and never logged. Errors shown in Pulse contain fixed
text and the AWS error code only, never raw AWS messages.

## What is scanned

Per region and load balancer type, Pulse reads load balancers, their tags,
listeners and (optionally) target group health check paths. Listeners whose
default action is a redirect or a fixed response are skipped, as are protocols
Pulse cannot check.

| Listener | Monitor |
|----------|---------|
| ALB `HTTPS` | `http` monitor, `https://{host or DNS name}{path}` |
| ALB `HTTP` | `http` monitor, `http://{host or DNS name}{path}` |
| NLB `TCP`, `TLS` | `tcp` monitor, `{DNS name}:{port}` |
| NLB `UDP`, `TCP_UDP` | `udp` monitor, `{DNS name}:{port}` |

The monitor name is `{load balancer name} {PROTOCOL}:{port}`. The port is added to
an HTTP(S) URL only when it is not the default 80/443.

**Tags on created monitors.** Pulse monitor tag keys cannot contain `:`, so the
AWS namespace is written with an underscore: `aws_account`, `aws_region`,
`aws_lb`, `aws_discovery_source` (the source id) and one `aws_<key>` tag per
usable load balancer tag (lower-cased, invalid characters become `_`; empty,
oversized, control-character and `aws:`/`pulse:` tags are skipped; the usual limit
of 20 tags per monitor applies).

## Tag filters and special tags

- **Include** filters: every item must match (AND). An item matches when the load
  balancer has the key and, if values are listed, one of them (OR). Empty values
  mean "the key exists". No include items means "everything".
- **Exclude** filters: any matching item removes the load balancer.
- `pulse:ignore=true` on a load balancer **always** excludes it, regardless of the
  filters. Adding it later makes its monitors vanish (paused) on the next scan.
- `pulse:host=<hostname>` sets the host used in the HTTP(S) monitor URL instead of
  the load balancer DNS name (useful for host-based routing and certificates). It
  does not apply to network load balancers. **It is ignored unless the source has
  `allow_host_tag` enabled (default off).** The trade-off: the tag is written in
  AWS, so anyone who can tag a load balancer (not only a Pulse admin) could make
  Pulse send checks to a hostname of their choosing, and in `auto` mode the
  monitor's results would reveal whether that host is reachable. Enable it only
  when your AWS tagging permissions are as trusted as Pulse administration. Even
  then Pulse rejects (and falls back to the load balancer DNS name for) names with
  a single label, `localhost`, IP literals, a port, path or userinfo, names over
  253 characters, and the internal suffixes `.local`, `.localhost`, `.internal`,
  `.svc`, `.cluster.local`, `.lan`, `.home.arpa` and `.corp`. This blocks the
  common inward targets but is not a complete SSRF defence: a public-looking name
  can still resolve to a private address.

## Monitor template

`interval_seconds` (default 60), `timeout_seconds` (default 10, not above the
interval), `http_path` (default `/`), `use_target_group_health_path` (default
`true`: use the target group's HTTP(S) health check path when it has one),
`expected_statuses` (optional), `follow_redirects` (default `false`) and
`skip_tls_verify` (default `false`).

> **`skip_tls_verify` weakens security.** With it on, created HTTP monitors accept
> any certificate, so an expired, wrong or intercepted certificate goes unnoticed.
> Leave it off unless the load balancers use private or self-signed certificates.

## Scanning and reconciliation

A background runner checks every minute for enabled sources whose
`scan_interval_seconds` (900-86400, default 3600) has elapsed. Scans run on a
bounded pool (`PULSE_DISCOVERY_WORKERS`, default 4, range 1-32), at most one scan
per source (a lease in the database, safe across restarts), with a 5 minute
timeout per scan. **Scan now** starts a scan immediately (`409 SCAN_IN_PROGRESS`
while one runs, `429 SCAN_BUSY` when every worker is busy). A scan that panics
is recovered, its lease is released and a fixed error is recorded.

Rules applied after each scan:

- **New listener**: in `auto` mode a monitor is created until `max_monitors`
  (monitored resources of the source) is reached. Listeners over the cap stay
  `new` and the scan status becomes `partial`. In `manual` mode listeners stay
  `new`.
- **Seen again**: if the monitor's managed fields (name, type, target, interval,
  timeout, settings) are unchanged since discovery set them, Pulse updates them
  to follow AWS (for example a new health check path). If you edited the monitor,
  **your edits win** and Pulse leaves it alone.
- **Vanished**: a listener not seen in a **successful** scan of its region becomes
  `vanished` and its monitor is **paused** (marked as paused by discovery). A
  failed region scan never marks anything vanished, and neither does a region
  whose listing was cut off (more than 200 pages of load balancers or 20 pages of
  listeners: the region fails with "too many load balancers" / "too many
  listeners"). Resources of a region you removed from the source vanish (monitor
  paused) on the next scan in which every configured region succeeded. Paused
  monitors still count toward `max_monitors`.
- **Returned**: a vanished listener that reappears goes back to `monitored` and
  its monitor is resumed, but only if discovery paused it. A monitor you paused
  yourself stays paused.
- **Pruned**: after a scan in which **every** configured region succeeded, a
  `vanished` row is deleted when it has no monitor, never had one managed by
  discovery, and was last seen more than 30 days ago. Rows that have or had a
  monitor and `ignored` rows are kept (they record your decisions and prevent
  recreation). A failed or partial scan prunes nothing. Monitors are never
  touched. The 30 days is fixed (not configurable).
- **Deleted monitor**: if you delete a discovered monitor, the listener becomes
  `ignored` and is not recreated, also when the listener vanished and returned.
- **No duplicates**: each monitor carries the tags `aws_discovery_source` and
  `aws_discovery_listener` (a short stable hash of the listener ARN). If a scan
  created a monitor but could not store the link, the next scan finds the monitor
  by those tags and relinks it instead of creating another one. Imports hold the
  same per-source lease as scans (`409 SCAN_IN_PROGRESS` while a scan or import is
  running).
- Updates follow AWS only while the monitor is unchanged: the write is conditional
  on the monitor's `updated_at`, so an edit made during a scan is never
  overwritten.
- Monitors are never deleted by discovery.

Scan status: `ok`, `partial` (some region failed, the cap was hit or a monitor
could not be created) or `error` (every region failed), with a short error text
listing regions and AWS error codes.

## Preview, test and import

- **Preview** dry-runs a draft configuration: it lists the listeners found and the
  monitor each would become, and stores nothing.
- **Test connection** checks the credential (and role) with
  `sts:GetCallerIdentity` and shows the account id.
- **Import** creates monitors for chosen resources (up to 100 per call, within
  `max_monitors`). **Ignore / Unignore** move resources between `new` and
  `ignored`.

## Metrics

- `pulse_discovery_scans_total{outcome="ok|partial|error"}`
- `pulse_discovery_resources{state="new|ignored|monitored|vanished"}`
- `pulse_discovery_resources_pruned_total` (stale vanished rows deleted)

## Operations

- Deleting an AWS credential used by a source returns `409 CREDENTIAL_IN_USE`.
- `make rotate-key` re-encrypts stored external ids.
- Deleting a source deletes its resource rows and keeps all monitors.
