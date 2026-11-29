/**
 * Pure helpers for AWS discovery forms. Mirrors the server-side validation so
 * users get feedback early; the API remains the authority.
 */

import type { DiscoveryTagFilter } from '#lib/types.ts';

export const MAX_REGIONS = 20;
export const MAX_TAG_FILTERS = 10;
export const MAX_TAG_VALUES = 20;
export const MIN_SCAN_INTERVAL = 900;
export const MAX_SCAN_INTERVAL = 86400;
export const MAX_MONITORS_LIMIT = 1000;

/** Common regions offered as suggestions; any well-formed region is accepted. */
export const COMMON_REGIONS = [
  'us-east-1', 'us-east-2', 'us-west-1', 'us-west-2', 'ca-central-1', 'eu-west-1', 'eu-west-2', 'eu-west-3',
  'eu-central-1', 'eu-north-1', 'eu-south-1', 'ap-south-1', 'ap-northeast-1', 'ap-northeast-2', 'ap-southeast-1',
  'ap-southeast-2', 'sa-east-1', 'me-south-1', 'af-south-1',
] as const;

const REGION_RE = /^[a-z]{2}(-[a-z]+)+-\d$/;
const ROLE_ARN_RE = /^arn:aws(-cn|-us-gov)?:iam::\d{12}:role\/[\w+=,.@/-]{1,512}$/;
const EXTERNAL_ID_RE = /^[\w+=,.@:/-]{2,1224}$/;

export function isValidRegion(value: string): boolean {
  return REGION_RE.test(value);
}

export function isValidRoleArn(value: string): boolean {
  return ROLE_ARN_RE.test(value);
}

export function isValidExternalId(value: string): boolean {
  return EXTERNAL_ID_RE.test(value);
}

/** Splits "a, b,, c" into trimmed, non-empty values. */
export function parseTagValues(raw: string): string[] {
  return raw.split(',').map((v) => v.trim()).filter((v) => v.length > 0);
}

/** Returns the first failing aspect ('count' | 'key' | 'values') or null. */
export function validateTagFilters(filters: DiscoveryTagFilter[]): 'count' | 'key' | 'values' | null {
  if (filters.length > MAX_TAG_FILTERS) return 'count';
  for (const f of filters) {
    if (f.key.length < 1 || f.key.length > 128) return 'key';
    if (f.values.length > MAX_TAG_VALUES || f.values.some((v) => v.length > 256)) return 'values';
  }
  return null;
}

/** Parses "200, 301" into HTTP status codes, or null when any entry is invalid. */
export function parseStatusCodes(raw: string): number[] | null {
  const parts = parseTagValues(raw);
  const codes: number[] = [];
  for (const p of parts) {
    if (!/^\d{3}$/.test(p)) return null;
    const n = Number(p);
    if (n < 100 || n > 599) return null;
    codes.push(n);
  }
  return codes;
}

interface ErrorLike {
  statusCode?: number;
  apiError?: { code?: string } | null;
}

/**
 * Maps an API error to a localized message key. Server text is never shown:
 * only the validated error code decides the message.
 */
export function discoveryErrorKey(err: unknown): string {
  const e = (err ?? {}) as ErrorLike;
  switch (e.apiError?.code) {
    case 'NAME_CONFLICT': return 'discovery.errors.nameConflict';
    case 'SCAN_IN_PROGRESS': return 'discovery.errors.scanInProgress';
    case 'SCAN_BUSY': return 'discovery.errors.scanBusy';
    case 'SERVICE_UNAVAILABLE': return 'discovery.errors.serviceUnavailable';
    case 'TEST_BUSY': return 'discovery.errors.busy';
    case 'AWS_AUTH_FAILED': return 'discovery.errors.authFailed';
    case 'AWS_UNREACHABLE': return 'discovery.errors.unreachable';
    case 'VALIDATION_ERROR':
    case 'INVALID_ID': return 'discovery.errors.validation';
    case 'PAYLOAD_TOO_LARGE': return 'discovery.errors.payloadTooLarge';
  }
  if (e.statusCode === 413) return 'discovery.errors.payloadTooLarge';
  if (e.statusCode === 403) return 'discovery.errors.forbidden';
  if (e.statusCode === 503) return 'discovery.errors.serviceUnavailable';
  if (e.statusCode === 409) return 'discovery.errors.scanInProgress';
  return 'discovery.errors.generic';
}

/** Editable representation of a tag filter: values are one comma separated string. */
export interface TagRow {
  key: string;
  raw: string;
}

export function rowsToFilters(rows: TagRow[]): DiscoveryTagFilter[] {
  return rows.map((r) => ({ key: r.key.trim(), values: parseTagValues(r.raw) }));
}

export function filtersToRows(filters: DiscoveryTagFilter[]): TagRow[] {
  return filters.map((f) => ({ key: f.key, raw: f.values.join(', ') }));
}
