// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';

import { correlationDeviceLimit, pairBuckets, pairLatest, valueAxis } from './correlation-chart-model';

const bucket = (name: string, minute: number, avg: number | null) => ({
  name, bucketStart: new Date(minute * 60_000).toISOString(), avg, min: avg, max: avg, sum: avg, count: avg === null ? 0 : 1,
});
const sample = (name: string, at: number, value: number | null) => ({
  id: `${name}${at}`, deviceToken: 'd', eventType: 2, occurredTime: new Date(at).toISOString(), name, value, classifier: null,
});

it('pairs the two averages of one bucket and counts a bucket that has only one', () => {
  const { points, unpaired } = pairBuckets(
    [bucket('x', 0, 1), bucket('y', 0, 10), bucket('x', 1, 2), bucket('y', 2, 30), bucket('x', 3, 0), bucket('y', 3, 0), bucket('x', 4, null), bucket('y', 4, 5)], 'x', 'y');
  expect(points.map(({ x, y, xAt, yAt }) => [x, y, xAt, yAt])).toEqual([[1, 10, 0, 0], [0, 0, 180_000, 180_000]]);
  expect(unpaired).toBe(3);
  expect(() => pairBuckets([bucket('z', 0, 1)], 'x', 'y')).toThrow('Invalid measurement bucket');
});

it('plots one measurement against itself when both axes name it', () => {
  expect(pairBuckets([bucket('x', 0, 7)], 'x', 'x').points).toMatchObject([{ x: 7, y: 7 }]);
});

it('takes the newest reading of each, and none older than the range', () => {
  const read = [sample('x', 9000, 2), sample('x', 5000, 1), sample('y', 7000, 3), sample('x', 9500, null), sample('x', 7000, 4)];
  expect(pairLatest(read, 'x', 'y', 6000)).toEqual({ x: 2, y: 3, xAt: 9000, yAt: 7000 });
  expect(pairLatest(read, 'x', 'y', 8000)).toBeUndefined();
});

it('draws an axis on round numbers that holds every value, without forcing zero onto it', () => {
  expect(valueAxis([20.4, 21.7], 4)).toEqual({ min: 20, max: 22, ticks: [20, 20.5, 21, 21.5, 22] });
  expect(valueAxis([-3, 8], 3)).toEqual({ min: -5, max: 10, ticks: [-5, 0, 5, 10] });
  const flat = valueAxis([0, 0], 4);
  expect(flat.min).toBeLessThan(0);
  expect(flat.max).toBeGreaterThan(0);
  const wide = valueAxis([-Number.MAX_VALUE / 2, Number.MAX_VALUE / 2], 4);
  expect(wide.ticks.every(Number.isFinite)).toBe(true);
});

it('bounds the devices whatever is authored', () => {
  expect([undefined, 0, 2.5, 8, 5000].map(correlationDeviceLimit)).toEqual([50, 50, 50, 8, 100]);
});
