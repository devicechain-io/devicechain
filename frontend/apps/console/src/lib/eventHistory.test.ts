// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { narrowsBeyondTime, planEventSearch, type EventHistoryFilters } from './eventHistory';

const NOW = new Date('2026-12-01T12:00:00.000Z');
const base: EventHistoryFilters = {
  range: 'all',
  now: NOW,
  from: '',
  to: '',
  eventTypes: [],
  anchorType: '',
  anchorToken: '',
};

describe('planEventSearch', () => {
  it.each([
    ['1h', '2026-12-01T11:00:00.000Z'],
    ['24h', '2026-11-30T12:00:00.000Z'],
    ['7d', '2026-11-24T12:00:00.000Z'],
    ['30d', '2026-11-01T12:00:00.000Z'],
  ] as const)('reads a %s preset back from the frozen moment, up to that moment', (range, start) => {
    expect(planEventSearch({ ...base, range }).search).toEqual({
      startTime: start,
      endTime: NOW.toISOString(),
    });
  });

  it('bounds an all-time search at the frozen moment only, so later arrivals do not shift pages', () => {
    expect(planEventSearch(base).search).toEqual({ endTime: NOW.toISOString() });
  });

  // A datetime-local value names a minute: the start is its first instant, the end its last.
  it('includes the whole minute a custom range ends on', () => {
    const plan = planEventSearch({ ...base, range: 'custom', from: '2026-11-30T09:15', to: '2026-11-30T10:30' });
    expect(plan.search?.startTime).toBe(new Date('2026-11-30T09:15').toISOString());
    expect(new Date(plan.search!.endTime!).getTime()).toBe(new Date('2026-11-30T10:30').getTime() + 59_999);
  });

  it('honours a custom value given to the second', () => {
    const plan = planEventSearch({ ...base, range: 'custom', from: '2026-11-30T09:15:05', to: '2026-11-30T10:30:07' });
    expect(new Date(plan.search!.endTime!).getTime()).toBe(new Date('2026-11-30T10:30:07').getTime() + 999);
  });

  it('accepts a one-sided custom range and leaves the other side open', () => {
    expect(planEventSearch({ ...base, range: 'custom', from: '2026-11-30T09:15' }).search).toEqual({
      startTime: new Date('2026-11-30T09:15').toISOString(),
    });
    expect(planEventSearch({ ...base, range: 'custom' }).search).toEqual({});
  });

  it('accepts a range of a single minute and refuses an inverted one', () => {
    expect(planEventSearch({ ...base, range: 'custom', from: '2026-11-30T10:30', to: '2026-11-30T10:30' }).problem).toBeUndefined();
    expect(planEventSearch({ ...base, range: 'custom', from: '2026-11-30T10:31', to: '2026-11-30T10:30' }).problem).toBe('inverted');
  });

  it('refuses a value that is not a date', () => {
    expect(planEventSearch({ ...base, range: 'custom', from: 'soon' }).problem).toBe('invalid');
  });

  it('passes the device, types (ordered) and a complete anchor', () => {
    expect(
      planEventSearch({ ...base, deviceToken: 'dev-1', eventTypes: [3, 1], anchorType: 'customer', anchorToken: ' acme ' }).search,
    ).toEqual({
      deviceToken: 'dev-1',
      eventTypes: [1, 3],
      endTime: NOW.toISOString(),
      anchor: { type: 'customer', token: 'acme' },
    });
  });

  it('treats half an anchor as no anchor filter', () => {
    expect(planEventSearch({ ...base, anchorType: 'area', anchorToken: '  ' }).search?.anchor).toBeUndefined();
    expect(planEventSearch({ ...base, anchorType: '', anchorToken: 'acme' }).search?.anchor).toBeUndefined();
  });
});

describe('narrowsBeyondTime', () => {
  it('is true only for a type or a complete anchor filter', () => {
    expect(narrowsBeyondTime(base)).toBe(false);
    expect(narrowsBeyondTime({ ...base, eventTypes: [2] })).toBe(true);
    expect(narrowsBeyondTime({ ...base, anchorType: 'group', anchorToken: 'g1' })).toBe(true);
    expect(narrowsBeyondTime({ ...base, anchorType: 'group' })).toBe(false);
  });
});
