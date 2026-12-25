// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it, vi } from 'vitest';
import { planEventSearch, type EventHistoryFilters } from '@/lib/eventHistory';
import { isoTime, localTime } from '@/routes/alarm-maintenance/rules';
import { fromLocalInput, toLocalInput } from '@/routes/provisioning/profileForm';
import { formatDateTime, inDateTimeRange, parseDateTime } from './date-time-value';

describe('date and time field values', () => {
  it.each(['en', 'es', 'de', 'zh-CN'])('round trips the displayed spelling in %s', locale => {
    for (const [kind, value] of [
      ['date', '2028-02-29'], ['time', '00:05'], ['time', '12:05'],
      ['datetime', '2028-02-29T21:05'], ['datetime', '2028-02-29T21:05:12'],
    ] as const) {
      expect(parseDateTime(formatDateTime(value, kind, locale), kind, locale)).toBe(value);
    }
  });

  it('rejects overflow and time-zone offsets while accepting explicit clear', () => {
    expect(parseDateTime('2027-02-29', 'date', 'en')).toBeNull();
    expect(parseDateTime('2028-02-31T01:30', 'datetime', 'en')).toBeNull();
    expect(parseDateTime('2028-02-29T01:30Z', 'datetime', 'en')).toBeNull();
    expect(parseDateTime('13:01 PM', 'time', 'en')).toBeNull();
    expect(parseDateTime('12:60', 'time', 'en')).toBeNull();
    expect(parseDateTime('', 'date', 'en')).toBe('');
    expect(inDateTimeRange('01:02:00', '01:02', '04:10')).toBe(true);
    expect(inDateTimeRange('01:01:59', '01:02', '04:10')).toBe(false);
    expect(inDateTimeRange('01:00', '23:00', '03:00')).toBe(true);
    expect(inDateTimeRange('12:00', '23:00', '03:00')).toBe(false);
  });
});

describe('date-time fields at the New York DST transitions', () => {
  it.each([
    // The missing spring hour uses the existing Date conversion and advances
    // by the gap. The repeated fall hour retains the earlier offset.
    ['2026-03-08T01:59', '2026-03-08T06:59:00.000Z', '2026-03-08T06:59:59.999Z'],
    ['2026-03-08T02:30', '2026-03-08T07:30:00.000Z', '2026-03-08T07:30:59.999Z'],
    ['2026-03-08T03:31', '2026-03-08T07:31:00.000Z', '2026-03-08T07:31:59.999Z'],
    ['2026-11-01T01:30', '2026-11-01T05:30:00.000Z', '2026-11-01T05:30:59.999Z'],
    ['2026-11-01T02:01', '2026-11-01T07:01:00.000Z', '2026-11-01T07:01:59.999Z'],
  ])('preserves %s through localized input and the existing request conversions', (wall, instant, inclusiveEnd) => {
    vi.stubEnv('TZ', 'America/New_York');
    try {
      const value = parseDateTime(formatDateTime(wall, 'datetime', 'es'), 'datetime', 'es')!;
      expect(value).toBe(wall);
      expect(isoTime(value)).toBe(instant);
      expect(fromLocalInput(value)).toBe(instant);
      const filters: EventHistoryFilters = {
        range: 'custom', now: new Date(), from: value, to: value,
        eventTypes: [], anchorType: '', anchorToken: '',
      };
      expect(planEventSearch(filters).search).toMatchObject({ startTime: instant, endTime: inclusiveEnd });
      const normalized = wall === '2026-03-08T02:30' ? '2026-03-08T03:30' : wall;
      expect(localTime(instant)).toBe(normalized);
      expect(toLocalInput(instant)).toBe(normalized);
    } finally {
      vi.unstubAllEnvs();
    }
  });
});
