import { describe, expect, it } from 'vitest';
import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';

const root = join(import.meta.dirname, '../..');
const locales = readdirSync(join(root, 'locales')).filter((f) => f.endsWith('.json'));

function flatten(obj: Record<string, unknown>, prefix = ''): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(obj)) {
    const key = prefix ? `${prefix}.${k}` : k;
    if (v && typeof v === 'object') Object.assign(out, flatten(v as Record<string, unknown>, key));
    else out[key] = String(v);
  }
  return out;
}

const load = (code: string) => flatten(JSON.parse(readFileSync(join(root, 'locales', code), 'utf-8')));
const en = load('en.json');
const discoveryKeys = Object.keys(en).filter((k) => k.startsWith('discovery.') || k === 'nav.discovery');

const sources = [
  'components/DiscoverySourceForm.svelte', 'components/DiscoveryResourcesTable.svelte',
  'components/DiscoveryTagFilterEditor.svelte', 'routes/discovery/+page.svelte',
  'routes/discovery/[id]/+page.svelte', 'routes/discovery/[id]/edit/+page.svelte',
  'routes/discovery/create/+page.svelte', 'lib/discovery.ts', 'routes/+layout.svelte',
];

describe('discovery i18n', () => {
  it('defines every static discovery key used in source in en.json', () => {
    for (const file of sources) {
      const text = readFileSync(join(root, file), 'utf-8');
      for (const m of text.matchAll(/['"`](nav\.discovery|discovery\.[A-Za-z][\w.-]*[A-Za-z])['"`]/g)) {
        expect(en[m[1]], `${file}: ${m[1]}`).toBeDefined();
      }
    }
  });

  it('has a translation for every key in all 13 locales', () => {
    expect(locales).toHaveLength(13);
    for (const code of locales) {
      const dict = load(code);
      for (const key of discoveryKeys) expect(dict[key], `${code}: ${key}`).toBeTruthy();
    }
  });

  it('actually translates the discovery strings (not an English copy)', () => {
    // Terms that legitimately stay identical (OK, ALB/NLB product names).
    const untranslatedOk = new Set(['discovery.scanStatus.ok', 'discovery.lbType.application', 'discovery.lbType.network']);
    for (const code of locales.filter((c) => c !== 'en.json')) {
      const dict = load(code);
      const copied = discoveryKeys.filter((k) => dict[k] === en[k] && !untranslatedOk.has(k));
      expect(copied.length, `${code} copies: ${copied.join(', ')}`).toBeLessThan(8);
    }
  });

  it('keeps AWS terms untranslated and placeholders intact', () => {
    for (const code of locales) {
      const dict = load(code);
      expect(dict['discovery.lbType.application']).toContain('ALB');
      expect(dict['discovery.lbType.network']).toContain('NLB');
      expect(dict['discovery.form.skipTlsWarning']).toContain('TLS');
      expect(dict['discovery.form.roleArn']).toContain('ARN');
      expect(dict['discovery.testOk']).toContain('{account}');
    }
  });
});
