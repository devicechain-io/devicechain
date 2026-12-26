// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';

import { buildTrip, fixAt } from './map-trip-model';

const fix = (minute: number, longitude: number | null, latitude: number | null = 10) => ({
  id: `f${minute}`, deviceToken: 'truck', latitude, longitude, elevation: null, accuracy: null, speed: null, heading: null,
  occurredTime: new Date(minute * 60_000).toISOString(),
});
const trip = (...locations: ReturnType<typeof fix>[]) => buildTrip({ locations, truncated: false });

it('draws one line through the positions, and none across a silence', () => {
  expect(trip(fix(0, 1), fix(1, 2), fix(2, 3), fix(20, 4), fix(21, 5)).lines).toEqual([[[1, 10], [2, 10], [3, 10]], [[4, 10], [5, 10]]]);
});

it('takes a slow device at its own pace', () => {
  expect(trip(fix(0, 1), fix(15, 2), fix(30, 3), fix(60, 4)).lines).toHaveLength(1);
});

it('leaves out a position that cannot be drawn, and a lone one has no line', () => {
  const read = trip(fix(0, null), fix(1, 200), fix(2, 3, 91), fix(3, 7));
  expect(read.fixes.map(({ longitude }) => longitude)).toEqual([7]);
  expect(read.lines).toEqual([]);
});

it('crosses the date line the short way', () => {
  expect(trip(fix(0, 179), fix(1, -179), fix(2, -178)).lines).toEqual([[[179, 10], [181, 10], [182, 10]]]);
});

it('stands on the last position at or before a time, never between two', () => {
  const { fixes } = trip(fix(1, 1), fix(2, 2), fix(3, 3));
  expect([30_000, 60_000, 119_999, 120_000, 999_999].map((at) => fixAt(fixes, at)?.longitude)).toEqual([undefined, 1, 1, 2, 3]);
});
