// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';
import adminNav from './locales/en/adminNav.json';
import entities from './locales/en/entities.json';
import nav from './locales/en/nav.json';

const NAMES = /\b(Console|DeviceChain|Admin|Ctrl)\b/g;
const titleCase = (text: string) => /\s[A-Z][a-z]/.test(text.replace(NAMES, ''));

it('writes sidebar entries and page titles in sentence case', () => {
  expect(titleCase('Device Types')).toBe(true);
  expect(titleCase('API explorer')).toBe(false);
  const titles = Object.entries(entities).filter(([key]) => /Title(Plural)?$|Tab$/.test(key)).map(([, text]) => text);
  expect(titles.length).toBeGreaterThan(30);
  expect([...Object.values(nav), ...Object.values(adminNav), ...titles].filter(titleCase)).toEqual([]);
});
