// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';
import { cronOf, DEFAULT_SCHEDULE, scheduleOf, weekdayName } from './schedule';

it.each([
  ['0 7 * * *', { repeat: 'daily', time: '07:00' }],
  ['30 18 * * 1,3', { repeat: 'weekly', time: '18:30', weekdays: [1, 3] }],
  ['5 6 31 * *', { repeat: 'monthly', time: '06:05', dayOfMonth: 31 }],
])('shows %s and saves it back unchanged', (cron, shown) => {
  expect(scheduleOf(cron)).toMatchObject(shown);
  expect(cronOf(scheduleOf(cron))).toBe(cron);
});

it('reads a range of weekdays, and 7 as Sunday', () => {
  expect(scheduleOf('0 7 * * 1-5')).toMatchObject({ repeat: 'weekly', weekdays: [1, 2, 3, 4, 5] });
  expect(scheduleOf('0 7 * * 5-7')).toMatchObject({ repeat: 'weekly', weekdays: [0, 5, 6] });
});

it.each([
  '0 7 1 * 1', '0 7 * 1 *', '0 7 1-7 * *', '0 7 * * */2', '0 7 * * 5-1', '0 24 * * *', '60 7 * * *', '0 7 32 * *',
  '0 7 * * 8', '0 7 * * 1-', '0 7 * *', 'nonsense',
])('keeps %s as it is', (cron) => {
  expect(scheduleOf(cron).repeat).toBe('custom');
  expect(cronOf(scheduleOf(cron))).toBe(cron);
});

it('has no expression while something is missing', () => {
  expect(cronOf({ ...DEFAULT_SCHEDULE, time: '' })).toBeNull();
  expect(cronOf({ ...DEFAULT_SCHEDULE, weekdays: [] })).toBeNull();
  expect(cronOf({ ...DEFAULT_SCHEDULE, repeat: 'custom', cron: ' ' })).toBeNull();
});

it('names the weekdays', () => {
  expect([0, 1, 6].map((day) => weekdayName(day, 'en'))).toEqual(['Sunday', 'Monday', 'Saturday']);
  expect(weekdayName(1, 'es')).toBe('lunes');
});
