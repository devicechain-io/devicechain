// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';

import { heatmapCells, heatmapColumns, heatmapRowLimit, heatmapRows, heatmapShade, MAX_HEATMAP_COLUMNS } from './fleet-heatmap-model';

const at = (iso: string) => Date.parse(iso);
const HOUR = 3_600_000;

it('takes the narrowest column that covers the window, partial ends included', () => {
  const from = at('2026-10-14T00:30:00Z');
  expect(heatmapColumns(from, from + 24 * HOUR - 1)).toEqual({ first: at('2026-10-14T00:00:00Z'), count: 25, width: HOUR });
  for (const hours of [0.1, 1, 6, 24, 24 * 7, 24 * 31]) {
    const columns = heatmapColumns(from, from + hours * HOUR - 1);
    expect(columns.count).toBeLessThanOrEqual(MAX_HEATMAP_COLUMNS);
    expect(columns.first).toBeLessThanOrEqual(from);
    expect(columns.first + columns.count * columns.width).toBeGreaterThanOrEqual(from + hours * HOUR);
  }
  expect(() => heatmapColumns(from, from + 40 * 24 * HOUR)).toThrow(RangeError);
});

it('puts each bucket in its column and keeps an empty one apart from zero', () => {
  const columns = { first: 0, count: 4, width: HOUR };
  const bucket = (hour: number, avg: number | null) => ({
    name: 'flow', bucketStart: new Date(hour * HOUR).toISOString(), avg, min: avg, max: avg, sum: avg, count: avg === null ? 0 : 1,
  });
  expect(heatmapCells(columns, 'flow', 'avg', [bucket(0, 0), bucket(2, 5), bucket(3, null)])).toEqual([0, null, 5, null]);
  expect(heatmapCells(columns, 'flow', 'count', [bucket(3, null)])).toEqual([null, null, null, null]);
  expect(() => heatmapCells(columns, 'flow', 'avg', [bucket(4, 1)])).toThrow('Invalid measurement bucket');
  expect(() => heatmapCells(columns, 'other', 'avg', [bucket(1, 1)])).toThrow('Invalid measurement bucket');
});

it('orders rows by name, tells two of one name apart, and bounds them', () => {
  const members = [{ token: 'b', name: 'Pump 10' }, { token: 'a', name: 'Pump 2' }, { token: 'd', name: 'Tank' }, { token: 'c', name: 'Tank' }, { token: 'e', name: null }];
  expect(heatmapRows(members, 50, 'en').map(({ label }) => label)).toEqual(['e', 'Pump 2', 'Pump 10', 'Tank (c)', 'Tank (d)']);
  expect(heatmapRows(members, 2, 'en')).toHaveLength(2);
  expect([undefined, 0, 1.5, 7, 500].map(heatmapRowLimit)).toEqual([20, 20, 20, 7, 50]);
});

it('shades between the ends of the scale, never past them', () => {
  expect([0, 5, 10, -5, 20].map((v) => heatmapShade(v, 0, 10))).toEqual([0, 0.5, 1, 0, 1]);
  expect(heatmapShade(3, 3, 3)).toBe(0.5);
  expect(heatmapShade(0, -Number.MAX_VALUE, Number.MAX_VALUE)).toBe(0.5);
});
