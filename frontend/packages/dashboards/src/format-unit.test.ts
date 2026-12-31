// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';
import { formatUnit } from './format-unit';

it('formats whole codes and preserves other text exactly', () => {
  expect(formatUnit('Cel')).toBe('°C');
  expect(formatUnit('[degF]')).toBe('°F');
  for (const s of ['cel', 'CEL', ' Cel ', 'Cel/min', '°C', 'C', 'kW', 'toString', '__proto__', '']) {
    expect(formatUnit(s)).toBe(s);
  }
  expect(formatUnit(null)).toBe('');
  expect(formatUnit(undefined)).toBe('');
});
