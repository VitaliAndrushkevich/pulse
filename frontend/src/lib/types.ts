// Core TypeScript types — matches backend OpenAPI contract

export type MonitorType = 'http' | 'http3' | 'tcp' | 'udp' | 'websocket' | 'grpc' | 'dns' | 'icmp' | 'smtp' | 'quic';

/** TLS connection mode for gRPC monitors */
export type TlsMode = 'plaintext' | 'tls' | 'tls_skip_verify';

/** gRPC monitor settings — matches backend OpenAPI contract */
export interface GrpcSettings {
  service_method: string;
  tls_mode: TlsMode;
  ssl_expiry_threshold?: number;
  metadata?: Record<string, string>;
  expected_statuses: number[];
  request_payload?: string;
  payload_format?: 'raw' | 'json' | 'proto_json';
}

/** DNS record types supported by the DNS checker */
export type DnsRecordType = 'A' | 'AAAA' | 'CNAME' | 'MX' | 'TXT' | 'SRV' | 'SOA' | 'PTR' | 'NS';

/** DNS monitor settings — matches backend OpenAPI contract */
export interface DnsSettings {
  record_type: DnsRecordType;
  expected_value?: string;
  dns_server?: string;
}

/** ICMP monitor settings — matches backend OpenAPI contract */
export interface IcmpSettings {
  packet_count?: number;
  loss_threshold_percent?: number;
  use_ipv6?: boolean;
}

/** SMTP monitor settings — matches backend OpenAPI contract */
export interface SmtpSettings {
  port?: number;
  starttls?: boolean;
  implicit_tls?: boolean;
  ehlo_domain?: string;
  skip_tls_verify?: boolean;
  ssl_expiry_threshold?: number;
}

/** Tag — key-value pair associated with a monitor */
export interface Tag {
  key: string;
  value: string;
}

/** Monitor — matches OpenAPI Monitor schema */
export interface Monitor {
  id: string;
  name: string;
  type: MonitorType;
  target: string;
  interval_seconds: number;
  timeout_seconds: number;
  status: 'active' | 'paused';
  state: 'up' | 'down' | 'unknown';
  last_checked_at: string | null;
  next_check_at: string | null;
  settings: Record<string, unknown>;
  tags: Tag[];
  history_retention_days: number;
  created_at: string;
  updated_at: string;
}

/** Filter state for monitor listing */
export interface MonitorFilters {
  types: MonitorType[];
  tags: Tag[];
  page: number;
  limit: number;
}

/** Per-phase check timings in integer ms; keys omitted when not applicable. */
export interface CheckTimings {
  dns_ms?: number;
  connect_ms?: number;
  tls_ms?: number;
  ttfb_ms?: number;
  transfer_ms?: number;
}

/** History point — from GET /monitors/{id}/history */
export interface HistoryPoint {
  state: 'up' | 'down';
  latency_ms: number | null;
  status_code: number | null;
  error: string | null;
  ssl_days_remaining: number | null;
  checked_at: string;
  timings?: CheckTimings;
}

/** Incident — from GET /monitors/{id}/incidents */
export interface Incident {
  id: string;
  monitor_id: string;
  started_at: string;
  resolved_at: string | null;
  cause: string | null;
  created_at: string;
}

/** Secret — metadata only, no value */
export interface Secret {
  id: string;
  name: string;
  created_at: string;
  updated_at: string;
}

/** Paginated API response envelope */
export interface PaginatedList<T> {
  data: T[];
  total: number;
  page: number;
  limit: number;
  total_pages: number;
}

/** WebSocket message envelope */
export interface WsEnvelope<T = unknown> {
  type: string;
  payload: T;
}

/** Patch payload from WebSocket monitor_status messages */
export interface MonitorPatch {
  monitor_id: string;
  state: 'up' | 'down' | 'unknown';
  latency_ms: number;
  status_code?: number;
  ssl_days_remaining?: number;
  error?: string;
  checked_at: string;
  timestamp: string;
  timings?: CheckTimings;
}

/** Payload from WebSocket monitor_tags_changed messages */
export interface MonitorTagsChangedPayload {
  monitor_id: string;
  tags: Tag[];
  timestamp: string;
}

/** Uptime stats for a time window */
export interface UptimeWindowStats {
  total_checks: number;
  up_checks: number;
  uptime_percent: number;
  avg_latency_ms: number;
}

/** SSL certificate information */
export interface SSLInfo {
  days_remaining: number;
  expires_at: string;
}

/** Last error information */
export interface LastErrorInfo {
  error: string;
  checked_at: string;
}

/** Monitor statistics — from GET /monitors/{id}/stats */
export interface MonitorStats {
  monitor_id: string;
  uptime_24h: UptimeWindowStats;
  uptime_30d: UptimeWindowStats;
  ssl?: SSLInfo;
  last_error?: LastErrorInfo;
  timings_p95?: CheckTimings;
}

// ─── Heartbeat Types ────────────────────────────────────────────────────────

/** Observed heartbeat state (derived from pings + evaluator + paused mapping) */
export type HeartbeatState = 'up' | 'down' | 'paused' | 'new';

/** Heartbeat — matches OpenAPI Heartbeat schema (GET/LIST — never carries a raw token) */
export interface Heartbeat {
  id: string;
  name: string;
  expected_interval_seconds: number;
  grace_seconds: number;
  status: 'active' | 'paused';
  state: HeartbeatState;
  last_success_at: string | null;
  next_expected_deadline: string | null;
  tags: Tag[];
  token_prefix: string;
  token_created_at: string;
  history_retention_days: number;
  created_at: string;
  updated_at: string;
}

/** Heartbeat timeline event kind — matches heartbeat_events.event_type */
export type HeartbeatEventType = 'success' | 'fail' | 'missed';

/** A single discrete heartbeat episode — from GET /heartbeats/{id}/history */
export interface HeartbeatEvent {
  event_type: HeartbeatEventType;
  previous_state?: 'up' | 'down' | 'paused' | 'new';
  occurred_at: string; // RFC3339
}

/** Summary block of GET /heartbeats/{id}/history */
export interface HeartbeatHistorySummary {
  uptime_percent: number | null;
  missed_count: number;
  fail_count: number;
  success_count: number;
  total_events: number;
}

/** Response of GET /heartbeats/{id}/history */
export interface HeartbeatHistoryResponse {
  heartbeat_id: string;
  from: string;
  to: string;
  truncated: boolean;
  summary: HeartbeatHistorySummary;
  events: HeartbeatEvent[];
}

/**
 * HeartbeatStatusPayload — patch payload from WebSocket heartbeat_status messages.
 *
 * The field set differs from MonitorPatch: heartbeats have no probe check time, so
 * there is no checked_at/latency_ms. Only state and the two timestamps are merged.
 */
export interface HeartbeatStatusPayload {
  heartbeat_id: string;
  state: HeartbeatState;
  last_success_at?: string | null;
  next_expected_deadline?: string | null;
  timestamp: string;
}

// ─── Dashboard Summary Types ────────────────────────────────────────────────

/** Dashboard summary response from GET /api/v1/dashboard/summary */
export type FleetPeriod = '1h' | '24h' | '7d' | '30d';

export interface DashboardSummary {
  incidents?: PeriodIncident[];
  incident_count?: number;
  period_from?: string;
  period_to?: string;
  partial_data?: boolean;
  widget_errors?: Partial<Record<WidgetId, string>>;
  health_score: HealthScoreData;
  status_distribution: StatusDistribution;
  active_incidents: ActiveIncident[];
  top_latency_monitors: TopLatencyMonitor[];
  ssl_expiry: SSLExpiryEntry[];
  ssl_checked_monitor_count?: number;
  heatmap: HeatmapHour[];
  recent_events: RecentEvent[];
  generated_at: string;
}

export interface HealthScoreData {
  period?: FleetPeriod;
  sampled_monitor_count?: number;
  uptime_percent: number;
  active_monitor_count: number;
  partial_data: boolean;
}

export interface StatusDistribution {
  up: number;
  down: number;
  unknown: number;
  total: number;
}

export interface ActiveIncident {
  monitor_id: string;
  monitor_name: string;
  started_at: string;
  cause: string | null;
  state: 'down';
}

/** Actual incident boundaries for outages overlapping the selected period. */
export interface PeriodIncident {
  id: string;
  monitor_id: string;
  monitor_name: string;
  started_at: string;
  resolved_at: string | null;
  cause: string | null;
}

export interface TopLatencyMonitor {
  monitor_id: string;
  monitor_name: string;
  avg_latency_ms: number;
}

export interface SSLExpiryEntry {
  monitor_id: string;
  monitor_name: string;
  days_remaining: number;
  expires_at: string;
}

export interface HeatmapHour {
  hour_start: string;
  up_count: number;
  down_count: number;
  unknown_count: number;
}

export interface RecentEvent {
  monitor_id: string;
  monitor_name: string;
  from_state: 'up' | 'down' | 'unknown';
  to_state: 'up' | 'down' | 'unknown';
  occurred_at: string;
}

export type WidgetId =
  | 'health-score'
  | 'status-ring'
  | 'incidents'
  | 'sparklines'
  | 'ssl-expiry'
  | 'heatmap'
  | 'events-feed';

// ─── Notification Channel Types ─────────────────────────────────────────────

/** Notification channel type */
export type NotificationChannelType = 'email' | 'webhook' | 'slack' | 'matrix' | 'telegram' | 'sns';

/** HTTP methods allowed for webhook channels */
export type WebhookMethod = 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';

/** Custom header for webhook channels */
export interface WebhookHeader {
  name: string;
  value?: string;
  value_configured?: boolean;
}

/** Email channel configuration */
export interface EmailChannelConfig {
  recipients: string[];
}

/** Webhook channel configuration */
export interface WebhookChannelConfig {
  url: string;
  method: WebhookMethod;
  body_template: string;
  headers?: WebhookHeader[];
}

export interface SlackChannelConfig {
  webhook_url?: string;
  webhook_url_configured?: boolean;
}

export interface TelegramChannelConfig {
  bot_token?: string;
  bot_token_configured?: boolean;
  chat_id: string;
  message_thread_id?: number;
}

export interface MatrixChannelConfig {
  homeserver_url: string;
  room_id: string;
  access_token?: string;
  access_token_configured?: boolean;
}

/** SNS channel config. Write: topic_arn + aws_credential_id (+ message_group_id for FIFO). Read adds region and aws_credential_name. */
export interface SnsChannelConfig {
  topic_arn: string;
  aws_credential_id: string;
  message_group_id?: string;
  region?: string;
  aws_credential_name?: string;
}

export type NotificationChannelConfig = EmailChannelConfig | WebhookChannelConfig | SlackChannelConfig | TelegramChannelConfig | MatrixChannelConfig | SnsChannelConfig;

/** Notification channel — from channel CRUD API */
export interface NotificationChannel {
  id: string;
  name: string;
  type: NotificationChannelType;
  config: NotificationChannelConfig;
  created_at: string;
  updated_at: string;
}

/** Trigger condition types */
export type TriggerType = 'monitor_down' | 'monitor_up' | 'degraded' | 'ssl_expiring' | 'n_failures_in_row';

/** A single trigger condition in a binding */
export interface TriggerCondition {
  type: TriggerType;
  threshold_ms?: number;
  days_before?: number;
  count?: number;
}

/** Channel binding — links a channel to a monitor with triggers */
export interface ChannelBinding {
  id: string;
  channel_id: string;
  monitor_id: string;
  triggers: TriggerCondition[];
  reminder_interval_minutes: number | null;
  created_at: string;
  updated_at: string;
}

/** Heartbeat trigger types — the allowed set for heartbeat bindings */
export type HeartbeatTriggerType = 'heartbeat_missed' | 'heartbeat_recovered';

/** A single trigger condition in a heartbeat binding */
export interface HeartbeatTriggerCondition {
  type: HeartbeatTriggerType;
}

/** Heartbeat binding — links a channel to a heartbeat with triggers */
export interface HeartbeatBinding {
  id: string;
  channel_id: string;
  heartbeat_id: string;
  triggers: HeartbeatTriggerCondition[];
  reminder_interval_minutes: number | null;
  created_at: string;
  updated_at: string;
}

/** Template variable reference — returned by template-variables endpoint */
export interface TemplateVariable {
  name: string;
  type: string;
  description: string;
  example: string;
}

/** Template variable group */
export interface TemplateVariableGroup {
  name: string;
  variables: TemplateVariable[];
}

/** SMTP settings — returned by GET /notifications/smtp-settings */
export interface SMTPSettings {
  host: string;
  port: number;
  username: string;
  from_address: string;
  tls_enabled: boolean;
  password_set: boolean;
}

/** SMTP settings update request */
export interface SMTPSettingsRequest {
  host: string;
  port: number;
  username?: string;
  password?: string;
  from_address: string;
  tls_enabled: boolean;
}

/** Test channel result */
export interface TestChannelResult {
  success: boolean;
  channel_type: NotificationChannelType;
  channel_id?: string;
  error?: string;
}

/** Test SMTP result */
export interface TestSMTPResult {
  success: boolean;
  error?: string;
}

// ─── Proto Source Types ─────────────────────────────────────────────────────

/** Proto source metadata returned by the proto-source API */
export interface ProtoSourceMeta {
  source_type: 'upload' | 'reflection';
  filenames: string[];
  services: ProtoService[];
  created_at: string;
  size_bytes: number;
}

/** A gRPC service discovered from a proto source */
export interface ProtoService {
  full_name: string;
  methods: ProtoMethod[];
}

/** A single RPC method within a proto service */
export interface ProtoMethod {
  name: string;
  full_name: string;
  input_type: string;
  output_type: string;
}

/** Selection result from the service/method selector */
export interface ServiceMethodSelection {
  service_name: string;   // e.g., "mypackage.MyService"
  method_name: string;    // e.g., "GetItem"
  full_method: string;    // e.g., "mypackage.MyService/GetItem"
  input_type: string;     // e.g., "mypackage.GetItemRequest"
  output_type: string;    // e.g., "mypackage.GetItemResponse"
}

/** Schema for a protobuf message type */
export interface ProtoMessageSchema {
  full_name: string;
  fields: ProtoField[];
}

/** A single field in a protobuf message definition */
export interface ProtoField {
  name: string;
  json_name: string;
  type: string;
  repeated: boolean;
  map_key_type?: string;
  map_value_type?: string;
  enum_values?: string[];
  message_fields?: ProtoField[];
  comment?: string;
}

export type UserRole = 'admin' | 'read_write' | 'read_only';
export interface User {
  id: string;
  email: string;
  role: UserRole;
  enabled: boolean;
  must_change_password: boolean;
  created_at: string;
}

// --- AWS credentials (admin only) ---

/** AWS credential as returned by the API. The key id and secret are never returned in full. */
export interface AwsCredential {
  id: string;
  name: string;
  access_key_id_hint: string;
  secret_configured: boolean;
  created_at: string;
  updated_at: string;
}

export interface CreateAwsCredentialRequest {
  name: string;
  access_key_id: string;
  secret_access_key: string;
}

/** access_key_id and secret_access_key must be sent together or not at all. */
export interface UpdateAwsCredentialRequest {
  name: string;
  access_key_id?: string;
  secret_access_key?: string;
}

export interface AwsCredentialTestResult {
  account_id: string;
  arn: string;
}

// --- AWS ALB/NLB discovery (admin only) ---

export type DiscoveryMode = 'auto' | 'manual';
export type DiscoveryLbType = 'application' | 'network';
export type DiscoveryScheme = 'internet-facing' | 'internal';
export type DiscoveryScanStatus = 'ok' | 'partial' | 'error';
export type DiscoveryResourceState = 'new' | 'ignored' | 'monitored' | 'vanished';

/** Include: AND across items, OR within values (empty values = key exists). */
export interface DiscoveryTagFilter {
  key: string;
  values: string[];
}

export interface DiscoveryMonitorTemplate {
  interval_seconds: number;
  timeout_seconds: number;
  http_path: string;
  use_target_group_health_path: boolean;
  expected_statuses?: number[];
  /** Opt-in. Weakens TLS verification for the created HTTPS monitors. */
  skip_tls_verify: boolean;
  follow_redirects: boolean;
}

/** Discovery source as returned by the API. The external id is never returned. */
export interface DiscoverySource {
  id: string;
  name: string;
  enabled: boolean;
  mode: DiscoveryMode;
  aws_credential_id: string;
  role_arn: string | null;
  external_id_configured: boolean;
  regions: string[];
  lb_types: DiscoveryLbType[];
  schemes: DiscoveryScheme[];
  include_tags: DiscoveryTagFilter[];
  exclude_tags: DiscoveryTagFilter[];
  scan_interval_seconds: number;
  max_monitors: number;
  /** When true, the LB tag `pulse:host` is used as the monitor hostname. */
  allow_host_tag: boolean;
  monitor_template: DiscoveryMonitorTemplate;
  last_scan_at: string | null;
  last_scan_status: DiscoveryScanStatus | null;
  last_scan_error: string | null;
  resource_counts: Partial<Record<DiscoveryResourceState, number>>;
  /** True while a scan of this source holds the scan lease. */
  scanning: boolean;
  created_at: string;
  updated_at: string;
}

/**
 * Create/update body. `external_id` is write-only: omit on update to keep the
 * stored value, send "" to clear it.
 */
export interface DiscoverySourceInput {
  name: string;
  enabled: boolean;
  mode: DiscoveryMode;
  aws_credential_id: string;
  role_arn: string | null;
  external_id?: string;
  regions: string[];
  lb_types: DiscoveryLbType[];
  schemes: DiscoveryScheme[];
  include_tags: DiscoveryTagFilter[];
  exclude_tags: DiscoveryTagFilter[];
  scan_interval_seconds: number;
  max_monitors: number;
  allow_host_tag: boolean;
  monitor_template: DiscoveryMonitorTemplate;
}

/** Body of POST /discovery-sources/preview. `source_id` reuses the stored external id. */
export interface DiscoveryPreviewInput extends DiscoverySourceInput {
  source_id?: string;
}

export interface DiscoveryMonitorPreview {
  name: string;
  type: string;
  target: string;
  interval_seconds: number;
  timeout_seconds: number;
}

export interface DiscoveredResource {
  id: string;
  source_id: string;
  account_id: string;
  region: string;
  lb_arn: string;
  lb_name: string;
  lb_type: DiscoveryLbType;
  scheme: DiscoveryScheme;
  dns_name: string;
  listener_arn: string;
  protocol: string;
  port: number;
  host: string | null;
  health_path: string | null;
  tags: Record<string, string>;
  state: DiscoveryResourceState;
  monitor_id: string | null;
  paused_by_discovery: boolean;
  first_seen_at: string;
  last_seen_at: string;
}

/** One scanned listener of a preview (nothing is stored, so no id/state). */
export interface PreviewResource {
  account_id: string;
  region: string;
  lb_arn: string;
  lb_name: string;
  lb_type: DiscoveryLbType;
  scheme: DiscoveryScheme;
  dns_name: string;
  listener_arn: string;
  protocol: string;
  port: number;
  host: string | null;
  health_path: string | null;
  tags: Record<string, string>;
  /** The monitor this listener would create; null when it cannot be mapped. */
  monitor: DiscoveryMonitorPreview | null;
}

export interface DiscoveryRegionError {
  region: string;
  error: string;
}

export interface DiscoveryPreviewResult {
  resources: PreviewResource[];
  region_errors: DiscoveryRegionError[];
  /** True when the 1000-listener cap cut the result. */
  truncated: boolean;
}

export interface DiscoveryTestResult {
  account_id: string;
  arn: string;
}

export interface DiscoveryScanStarted {
  status: 'started';
}

export interface DiscoveryImportResult {
  created: { resource_id: string; monitor_id: string }[];
  skipped: { resource_id: string; reason: string }[];
}

/** Result of ignore/unignore: how many rows actually changed state. */
export interface DiscoveryStateChangeResult {
  updated: number;
}
