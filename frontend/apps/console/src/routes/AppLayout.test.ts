// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The top-bar title is the `nav` text of the first path segment. A route whose segment names no
// text shows an empty title, so every sidebar route is checked, against the sidebar's own label.

import { describe, expect, it } from 'vitest';
import de from '@/i18n/locales/de/nav.json';
import en from '@/i18n/locales/en/nav.json';
import es from '@/i18n/locales/es/nav.json';
import zh from '@/i18n/locales/zh-CN/nav.json';
import { sectionKey } from '@/routes/AppLayout';
import { navLeaves } from '@/routes/AppSidebar';
import { REGISTRY_RESOURCES } from '@/routes/resources';

const leaves = navLeaves();
const seg0 = (href: string) => href.split('/').filter(Boolean)[0] ?? '';

describe('sectionKey', () => {
  it('names a text in every language for every sidebar route and registry resource', () => {
    for (const href of ['/automation-reviews', ...leaves.map((l) => l.href), ...REGISTRY_RESOURCES.map((r) => r.basePath)]) {
      for (const nav of [en, es, de, zh]) expect(nav, href).toHaveProperty([sectionKey(seg0(href))]);
    }
  });

  it('titles single-page routes with the same label key the sidebar uses', () => {
    for (const l of leaves) {
      if (l.href.split('/').filter(Boolean).length === 1) expect(sectionKey(seg0(l.href)), l.href).toBe(l.labelKey);
    }
  });
});
