// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The top bar takes section and list from the sidebar's own entries. An address with no entry shows
// no path, so every sidebar route and every registry resource is checked.

import { describe, expect, it } from 'vitest';
import de from '@/i18n/locales/de/nav.json';
import en from '@/i18n/locales/en/nav.json';
import es from '@/i18n/locales/es/nav.json';
import zh from '@/i18n/locales/zh-CN/nav.json';
import { placeOf } from '@/routes/AppLayout';
import { navLeaves } from '@/routes/AppSidebar';
import { REGISTRY_RESOURCES } from '@/routes/resources';

describe('placeOf', () => {
  it('finds the list of every sidebar route and registry resource, and names it in every language', () => {
    for (const href of [...navLeaves().map((l) => l.href), ...REGISTRY_RESOURCES.map((r) => r.basePath)]) {
      const place = placeOf(href);
      expect(place, href).toMatchObject({ list: { href }, detail: false });
      for (const nav of [en, es, de, zh]) {
        expect(nav, href).toHaveProperty([place!.list.labelKey]);
        if (place!.section) expect(nav, href).toHaveProperty([place!.section]);
      }
    }
  });

  it('knows a record from its list, also where one address starts like another', () => {
    expect(placeOf('/')).toMatchObject({ section: undefined, detail: false });
    expect(placeOf('/devices/pump-1')).toMatchObject({ section: 'devices', list: { href: '/devices' }, detail: true });
    expect(placeOf('/device-types/pump')).toMatchObject({ list: { href: '/device-types' }, detail: true });
    expect(placeOf('/updates/rollouts/r1')).toMatchObject({ list: { href: '/updates/rollouts' }, detail: true });
    expect(placeOf('/automation-reviews/r1')).toMatchObject({ list: { href: '/device-profiles' }, detail: true });
    expect(placeOf('/nothing-here')).toBeNull();
  });
});
