// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it, vi } from 'vitest';

import i18n, { CATALOG_LOADERS, DEFAULT_LOCALE, SUPPORTED_LOCALES, resolveLocale, setReplayLocale } from './config';
import { LIVE_PATTERNS, liveMatches } from '../testing/live-scan';

// The catalogs as they sit on disk (what a translator edits), not the registry in config.ts:
// a catalog that exists and was never registered is invisible to a test of the registry.
const files = import.meta.glob('./locales/*/*.json', { eager: true }) as Record<
  string,
  { default: Record<string, string> }
>;

const placeholders = (s: string) => [...s.matchAll(/\{\{\s*(\w+)\s*\}\}/g)].map((m) => m[1]).sort();

describe('chrome catalogs', () => {
  it('has exactly one catalog file per supported locale', () => {
    // refusal.json is the separately-loaded refusal message (see ../refusal.ts): one per locale too.
    const chrome = Object.keys(files).filter((f) => f.endsWith('/chrome.json'));
    expect(chrome.sort()).toEqual(SUPPORTED_LOCALES.map((l) => `./locales/${l}/chrome.json`).sort());
    const refusal = Object.keys(files).filter((f) => f.endsWith('/refusal.json'));
    expect(refusal.sort()).toEqual(SUPPORTED_LOCALES.map((l) => `./locales/${l}/refusal.json`).sort());
    // embed.json is the embed's own words, in the embed's chunk (see ../EmbedLabel.tsx).
    const embed = Object.keys(files).filter((f) => f.endsWith('/embed.json'));
    expect(embed.sort()).toEqual(SUPPORTED_LOCALES.map((l) => `./locales/${l}/embed.json`).sort());
  });

  it.each(SUPPORTED_LOCALES)('%s carries exactly the separately loaded words English does', (locale) => {
    for (const name of ['refusal', 'embed']) {
      const en = files[`./locales/en/${name}.json`].default;
      const other = files[`./locales/${locale}/${name}.json`].default;
      expect(Object.keys(other).sort(), `${locale}/${name}`).toEqual(Object.keys(en).sort());
      for (const [key, value] of Object.entries(other)) expect(value.trim(), `${locale}/${name}:${key} is empty`).not.toBe('');
    }
  });

  // Plural forms differ by language (Chinese has only "other"), so keys are compared by
  // their base name, and every plural key must at least carry its "other" form.
  const base = (k: string) => k.replace(/_(zero|one|two|few|many|other)$/, '');
  const baseKeys = (c: Record<string, string>) => [...new Set(Object.keys(c).map(base))].sort();

  it.each(SUPPORTED_LOCALES)('%s carries exactly the keys English does, with the same placeholders', (locale) => {
    const en = files['./locales/en/chrome.json'].default;
    const other = files[`./locales/${locale}/chrome.json`].default;
    expect(baseKeys(other)).toEqual(baseKeys(en));
    for (const [key, value] of Object.entries(other)) {
      const reference = en[key] ?? en[`${base(key)}_other`];
      expect(placeholders(value), `${locale}:${key}`).toEqual(placeholders(reference));
      expect(value.trim(), `${locale}:${key} is empty`).not.toBe('');
    }
    for (const key of baseKeys(other).filter((k) => Object.keys(other).includes(`${k}_other`) || Object.keys(en).includes(`${k}_other`))) {
      expect(other[`${key}_other`], `${locale}:${key}_other`).toBeTruthy();
    }
  });

  it('loads the same bundles that are on disk, and registers each one a page asks for', async () => {
    for (const locale of SUPPORTED_LOCALES) {
      expect(await CATALOG_LOADERS[locale]()).toEqual(files[`./locales/${locale}/chrome.json`].default);
      await setReplayLocale(locale);
      expect(i18n.getResourceBundle(locale, 'chrome')).toEqual(files[`./locales/${locale}/chrome.json`].default);
    }
    await setReplayLocale(DEFAULT_LOCALE);
  });

  it('never uses the word "live", in any locale or catalog', () => {
    expect(Object.keys(files).length).toBe(SUPPORTED_LOCALES.length * 3);
    for (const [file, { default: catalog }] of Object.entries(files)) {
      for (const [key, value] of Object.entries(catalog)) {
        expect(liveMatches(value), `${file}:${key} = ${value}`).toEqual([]);
      }
    }
  });

  it('puts the fixed phrase first in the label, with the date and the run after it', () => {
    expect(files['./locales/en/chrome.json'].default.replayLabel).toBe(
      'Replay of a simulated run recorded on DeviceChain · {{date}} · {{runId}}',
    );
  });
});

describe('the "live" scanner', () => {
  // Negative control: a scanner that matches nothing would make the test above vacuous.
  it('sees the word in English, in Spanish and in Chinese', () => {
    expect(liveMatches('Selection is available on the live dashboard.')).not.toEqual([]);
    expect(liveMatches('Datos en vivo')).not.toEqual([]);
    expect(liveMatches('实时数据')).not.toEqual([]);
    expect(liveMatches('Datos en directo')).not.toEqual([]);
    expect(liveMatches('Datos en tiempo real')).not.toEqual([]);
    expect(LIVE_PATTERNS.length).toBeGreaterThan(2);
  });

  it('does not flag words that merely contain it', () => {
    expect(liveMatches('delivered, olives, Olivera')).toEqual([]);
  });
});

describe('plural forms', () => {
  it('count the machines in the singular where the language has one', async () => {
    await setReplayLocale('en');
    expect(i18n.t('provenanceMachines', { count: 1 })).toBe('1 simulated machine, reporting as its own device.');
    expect(i18n.t('provenanceMachines', { count: 19 })).toBe('19 simulated machines, each reporting as its own device.');
    await setReplayLocale('es');
    expect(i18n.t('provenanceMachines', { count: 1 })).toContain('1 máquina simulada');
    await setReplayLocale('zh-CN');
    expect(i18n.t('provenanceMachines', { count: 1 })).toContain('1 台模拟机器');
    await setReplayLocale('en');
  });
});

describe('resolveLocale', () => {
  it.each([
    ['es', 'es'],
    ['es-MX', 'es'],
    ['zh', 'zh-CN'],
    ['zh-CN', 'zh-CN'],
    ['zh-Hans-CN', 'zh-CN'],
    ['fr', 'en'],
    ['', DEFAULT_LOCALE],
    [null, DEFAULT_LOCALE],
  ])('%s -> %s', (tag, want) => {
    expect(resolveLocale(tag)).toBe(want);
  });
});

// A catalog that cannot be fetched (a broken deploy, a chunk the CDN lost) leaves the replay in
// English, and SAYS so: a Spanish page quietly showing English would read as working.
describe('a catalog that fails to load', () => {
  it('falls back to English and reports the failure on the console', async () => {
    const saved = CATALOG_LOADERS.es;
    i18n.removeResourceBundle('es', 'chrome');
    CATALOG_LOADERS.es = () => Promise.reject(new Error('chunk lost'));
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      expect(await setReplayLocale('es')).toBe(DEFAULT_LOCALE);
      expect(i18n.language).toBe(DEFAULT_LOCALE);
      expect(warn).toHaveBeenCalledTimes(1);
      expect(String(warn.mock.calls[0][0])).toContain('es catalog could not be loaded');
      // The control: the same call with the loader intact switches language and stays quiet.
      CATALOG_LOADERS.es = saved;
      expect(await setReplayLocale('es')).toBe('es');
      expect(warn).toHaveBeenCalledTimes(1);
    } finally {
      CATALOG_LOADERS.es = saved;
      warn.mockRestore();
      await setReplayLocale('en');
    }
  });
});
