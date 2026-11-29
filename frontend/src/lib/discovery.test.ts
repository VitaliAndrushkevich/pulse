import { describe, expect, it } from 'vitest';
import {
  isValidRegion, isValidRoleArn, isValidExternalId, parseTagValues, validateTagFilters, parseStatusCodes, discoveryErrorKey,
} from './discovery.ts';

describe('discovery validation', () => {
  it('accepts well-formed regions only', () => {
    for (const r of ['us-east-1', 'eu-central-1', 'us-gov-west-1', 'ap-southeast-2']) expect(isValidRegion(r), r).toBe(true);
    for (const r of ['', 'US-EAST-1', 'us-east', 'us_east_1', 'us-east-1 ', 'x']) expect(isValidRegion(r), r).toBe(false);
  });

  it('accepts IAM role ARNs in aws, aws-cn and aws-us-gov partitions', () => {
    expect(isValidRoleArn('arn:aws:iam::123456789012:role/pulse-discovery')).toBe(true);
    expect(isValidRoleArn('arn:aws-cn:iam::123456789012:role/path/to/role')).toBe(true);
    expect(isValidRoleArn('arn:aws-us-gov:iam::123456789012:role/r')).toBe(true);
    expect(isValidRoleArn('arn:aws:iam::12345:role/r')).toBe(false);
    expect(isValidRoleArn('arn:aws:iam::123456789012:user/r')).toBe(false);
    expect(isValidRoleArn('arn:aws:s3:::bucket')).toBe(false);
    expect(isValidRoleArn('')).toBe(false);
  });

  it('validates external id characters and length 2-1224', () => {
    expect(isValidExternalId('ab')).toBe(true);
    expect(isValidExternalId('a'.repeat(1224))).toBe(true);
    expect(isValidExternalId('a')).toBe(false);
    expect(isValidExternalId('a'.repeat(1225))).toBe(false);
    expect(isValidExternalId('bad value')).toBe(false);
    expect(isValidExternalId('ok+=,.@:/-_')).toBe(true);
  });

  it('parses comma separated tag values, trimming blanks', () => {
    expect(parseTagValues(' a, b ,,c ')).toEqual(['a', 'b', 'c']);
    expect(parseTagValues('')).toEqual([]);
  });

  it('validates tag filters: max 10 items, key 1-128, up to 20 values of <=256', () => {
    expect(validateTagFilters([{ key: 'env', values: ['prod'] }])).toBeNull();
    expect(validateTagFilters([{ key: 'env', values: [] }])).toBeNull();
    expect(validateTagFilters([{ key: '', values: [] }])).toBe('key');
    expect(validateTagFilters([{ key: 'k'.repeat(129), values: [] }])).toBe('key');
    expect(validateTagFilters([{ key: 'env', values: Array(21).fill('v') }])).toBe('values');
    expect(validateTagFilters([{ key: 'env', values: ['v'.repeat(257)] }])).toBe('values');
    expect(validateTagFilters(Array.from({ length: 11 }, (_, i) => ({ key: `k${i}`, values: [] })))).toBe('count');
  });

  it('parses expected status codes and rejects out-of-range values', () => {
    expect(parseStatusCodes('200, 301')).toEqual([200, 301]);
    expect(parseStatusCodes('')).toEqual([]);
    expect(parseStatusCodes('200,abc')).toBeNull();
    expect(parseStatusCodes('99')).toBeNull();
    expect(parseStatusCodes('600')).toBeNull();
  });
});

describe('discoveryErrorKey', () => {
  const err = (code: string) => Object.assign(new Error('raw server text'), { apiError: { code, message: 'raw' } });
  it('maps API codes to localized keys', () => {
    expect(discoveryErrorKey(err('NAME_CONFLICT'))).toBe('discovery.errors.nameConflict');
    expect(discoveryErrorKey(err('SCAN_IN_PROGRESS'))).toBe('discovery.errors.scanInProgress');
    expect(discoveryErrorKey(err('TEST_BUSY'))).toBe('discovery.errors.busy');
    expect(discoveryErrorKey(err('SCAN_BUSY'))).toBe('discovery.errors.scanBusy');
    expect(discoveryErrorKey(err('AWS_AUTH_FAILED'))).toBe('discovery.errors.authFailed');
    expect(discoveryErrorKey(err('AWS_UNREACHABLE'))).toBe('discovery.errors.unreachable');
    expect(discoveryErrorKey(err('SERVICE_UNAVAILABLE'))).toBe('discovery.errors.serviceUnavailable');
    expect(discoveryErrorKey(err('VALIDATION_ERROR'))).toBe('discovery.errors.validation');
    expect(discoveryErrorKey(err('INVALID_ID'))).toBe('discovery.errors.validation');
    expect(discoveryErrorKey(err('PAYLOAD_TOO_LARGE'))).toBe('discovery.errors.payloadTooLarge');
  });
  it('falls back to a generic key and never echoes server text', () => {
    expect(discoveryErrorKey(err('SOMETHING_ELSE'))).toBe('discovery.errors.generic');
    expect(discoveryErrorKey(new Error('boom'))).toBe('discovery.errors.generic');
    expect(discoveryErrorKey(null)).toBe('discovery.errors.generic');
  });
  it('maps by HTTP status when the envelope is missing', () => {
    expect(discoveryErrorKey(Object.assign(new Error('x'), { statusCode: 413 }))).toBe('discovery.errors.payloadTooLarge');
    expect(discoveryErrorKey(Object.assign(new Error('x'), { statusCode: 403 }))).toBe('discovery.errors.forbidden');
    expect(discoveryErrorKey(Object.assign(new Error('x'), { statusCode: 503 }))).toBe('discovery.errors.serviceUnavailable');
    expect(discoveryErrorKey(Object.assign(new Error('x'), { statusCode: 409 }))).toBe('discovery.errors.scanInProgress');
  });
});
