// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { countActiveFilters } from './list-filter-count';

describe('countActiveFilters', () => {
  it('ignores empty, whitespace, unavailable and default criteria', () => {
    expect(countActiveFilters([])).toBe(0);
    expect(countActiveFilters(['', '  ', null, undefined, false])).toBe(0);
  });

  it('counts each active criterion once, including string values like zero and false', () => {
    expect(countActiveFilters(['type-a', '', '0', false, 'false', true])).toBe(4);
  });
});
