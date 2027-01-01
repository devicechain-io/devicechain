// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The German locale ships EVERY console namespace (no `namespaces` list: a locale without one is
// held to NAMESPACES by parity.test.ts). This file pins what parity cannot see: the one-module
// index the loader imports, placeholder and markup fidelity, the formal register, the terms that
// were once mixed, and the loader / fallback / persistence / <html lang> behaviour of the locale.

import { afterEach, describe, expect, it } from 'vitest';

import i18n, { i18nReady, LOCALE_STORAGE_KEY, NAMESPACES, setUserLocale, SUPPORTED_LOCALES } from './config';
import { DEFERRED } from './catalogLoaders';
import deCatalogs from './locales/de';

const files = import.meta.glob('./locales/*/*.json', { eager: true }) as Record<
  string,
  { default: Record<string, string> }
>;
const bundle = (locale: string, ns: string) => files[`./locales/${locale}/${ns}.json`]?.default;

afterEach(async () => {
  localStorage.clear();
  await i18n.changeLanguage('en');
});

describe('the de catalogs', () => {
  it('is registered once, with a switcher label and badge', () => {
    const de = SUPPORTED_LOCALES.filter((l) => l.code === 'de');
    expect(de).toEqual([{ code: 'de', label: 'Deutsch', badge: 'DE' }]);
  });

  it('the index ships exactly NAMESPACES, each wired to its own file', () => {
    const startup = NAMESPACES.filter((ns) => !(ns in DEFERRED));
    expect(Object.keys(deCatalogs).sort()).toEqual([...startup].sort());
    for (const ns of startup) {
      expect((deCatalogs as Record<string, unknown>)[ns], `de/${ns} is wired to another file`).toEqual(
        bundle('de', ns),
      );
    }
  });

  it.each(NAMESPACES)('%s keeps every placeholder and markup tag, and is translated', (ns) => {
    const tokens = (s: string) => s.match(/{{[^}]+}}|<\/?\w+\/?>/g)?.sort() ?? [];
    const en = bundle('en', ns)!;
    const de = bundle('de', ns)!;
    let same = 0;
    for (const [key, value] of Object.entries(en)) {
      expect(tokens(de[key]), `${ns}:${key}`).toEqual(tokens(value));
      expect(de[key], `${ns}:${key}`).not.toMatch(/ADR-\d+/);
      expect(de[key].trim(), `${ns}:${key} is empty`).not.toBe('');
      if (de[key] === value) same++;
    }
    // Not a copy of English: a few literals (units, tokens, Name, Status) are the same word.
    if (Object.keys(en).length >= 10) expect(same / Object.keys(en).length).toBeLessThan(0.25);
  });

  // The formal register ("Sie") and one German term per concept: forms and variants a translator
  // might drift to, mapped to the term that won.
  it('addresses the operator formally and says Mandant, never tenant', () => {
    const informal = /\b(du|dein|deine|deinen|deinem|deiner|dich|dir|Du|Dein|Deine)\b/u;
    const anglicism = /\bTenants?\b/u;
    const offenders: string[] = [];
    for (const ns of NAMESPACES) {
      for (const [key, value] of Object.entries(bundle('de', ns) ?? {})) {
        const text = value.replace(/{{[^}]*}}/g, '');
        if (informal.test(text) || anglicism.test(text)) offenders.push(`${ns}:${key}`);
      }
    }
    expect(offenders).toEqual([]);
  });

  it('renders German through the real loader, with interpolation and plurals', async () => {
    await i18nReady;
    await i18n.changeLanguage('de');
    expect(i18n.resolvedLanguage).toBe('de');
    expect(i18n.t('common:back')).toBe(bundle('de', 'common')!.back);
    expect(i18n.t('common:back')).not.toBe('Back');
    expect(i18n.t('common:homeWelcome', { name: 'Anna' })).toBe('Willkommen, Anna');
    expect(i18n.t('common:exportDone', { count: 1 })).toBe('1 Zeile exportiert.');
    expect(i18n.t('common:exportDone', { count: 7 })).toBe('7 Zeilen exportiert.');
    expect(i18n.t('devices:title')).not.toBe(bundle('en', 'devices')!.title);
  });

  it('a regional tag resolves to German; an unshipped language falls back to English', async () => {
    await i18nReady;
    await i18n.changeLanguage('de-AT');
    expect(i18n.t('common:save')).toBe('Speichern');
    await i18n.changeLanguage('fr');
    expect(i18n.t('common:save')).toBe('Save');
  });

  it('the choice persists under the shared key and moves the document language', async () => {
    await i18nReady;
    setUserLocale('de');
    expect(localStorage.getItem(LOCALE_STORAGE_KEY)).toBe('de');
    await i18n.changeLanguage('de');
    expect(document.documentElement.lang).toBe('de');
  });
});
