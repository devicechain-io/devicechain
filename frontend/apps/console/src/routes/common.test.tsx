// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { afterEach, expect, it } from 'vitest';
import i18n, { SUPPORTED_LOCALES } from '@/i18n/config';
import { dimensionLabel, dimensionUnit } from './common';

afterEach(async () => { await i18n.changeLanguage('en'); });

it.each(SUPPORTED_LOCALES.map((l) => l.code))('names every governance dimension and its unit in %s', async (code) => {
  await i18n.changeLanguage(code);
  for (const name of ['ingest', 'outbound', 'ai-inference', 'provisioning']) {
    expect(dimensionLabel(i18n.t, name, 'server text')).not.toBe('server text');
    expect(dimensionUnit(i18n.t, name, 'server text')).not.toBe('server text');
  }
  expect(dimensionLabel(i18n.t, 'added-later', 'server text')).toBe('server text');
});
