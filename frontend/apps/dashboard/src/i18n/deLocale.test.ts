// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { afterEach, describe, expect, it } from 'vitest';

import i18n, { NAMESPACES, SUPPORTED_LOCALES } from './config';

const files = import.meta.glob('./locales/*/*.json', { eager: true }) as Record<
  string,
  { default: Record<string, string> }
>;
const read = (lng: string, ns: string): Record<string, string> => files[`./locales/${lng}/${ns}.json`]?.default;
const namespacesOf = (lng: string) =>
  Object.keys(files)
    .filter((f) => f.startsWith(`./locales/${lng}/`))
    .map((f) => f.split('/').pop()!.replace('.json', ''))
    .sort();

afterEach(async () => { await i18n.changeLanguage('en'); });

describe('the German viewer catalogs', () => {
  it('is registered with a switcher label and covers every namespace file the English side has', () => {
    expect(SUPPORTED_LOCALES.find((l) => l.code === 'de')).toEqual({ code: 'de', label: 'Deutsch', badge: 'DE' });
    const onDisk = namespacesOf('en');
    expect([...NAMESPACES].sort()).toEqual(onDisk);
    expect(namespacesOf('de')).toEqual(onDisk);
  });

  it.each(NAMESPACES)('%s has the English keys, keeps every interpolation token and is translated', (ns) => {
    const tokens = (s: string) => s.match(/{{[^}]+}}/g)?.sort() ?? [];
    const en = read('en', ns);
    const de = read('de', ns);
    expect(Object.keys(de)).toEqual(Object.keys(en));
    let same = 0;
    for (const [key, value] of Object.entries(en)) {
      expect(tokens(de[key]), `${ns}:${key}`).toEqual(tokens(value));
      expect(de[key], `${ns}:${key}`).not.toMatch(/ADR-\d+/);
      if (de[key] === value) same++;
    }
    expect(same / Object.keys(en).length).toBeLessThan(0.25);
  });

  it('selects German, interpolates, falls back to English and announces the document language', async () => {
    await i18n.changeLanguage('de');
    expect(i18n.resolvedLanguage).toBe('de');
    expect(document.documentElement.lang).toBe('de');
    expect(i18n.t('view:pausedAt', { time: '14:30' })).toBe('Pausiert um 14:30');
    expect(i18n.t('view:linkMissing', { token: 'pumpe-3', slot: 'geraet' })).toContain('„pumpe-3“');
    expect(i18n.t('view:rotateProgress', { n: 2, total: 5 })).toBe('Board 2 von 5');
    await i18n.changeLanguage('de-AT');
    expect(i18n.t('common:signOut')).toBe('Abmelden');
    await i18n.changeLanguage('fr');
    expect(i18n.t('common:signOut')).toBe('Sign out');
  });
});
