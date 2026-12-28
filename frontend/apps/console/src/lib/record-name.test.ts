// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import '@/i18n/config';
import { quotedRecord, recordLabel, recordName } from './record-name';

describe('what a record is called', () => {
  it('uses the name, and the ID for a record without one', () => {
    expect(recordName({ token: 'pump-4', name: ' Pump 4 ' })).toBe('Pump 4');
    expect(recordName({ token: 'pump-4', name: '  ' })).toBe('pump-4');
    expect(recordName({ token: 'pump-4', name: null })).toBe('pump-4');
  });

  it('adds the ID where telling two records apart matters', () => {
    expect(recordLabel({ token: 'pump-4', name: 'Pump 4' })).toBe('Pump 4 (pump-4)');
    expect(recordLabel({ token: 'pump-4' })).toBe('pump-4');
  });

  it('quotes the name alone in a question', () => {
    expect(quotedRecord({ token: 'pump-4', name: 'Pump 4' })).toBe('“Pump 4” (pump-4)');
    expect(quotedRecord({ token: 'pump-4' })).toBe('“pump-4”');
  });
});
