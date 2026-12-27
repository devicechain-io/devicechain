// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { MeasurementBucket, MemberRef } from '@devicechain/dashboards';

import { bucketValue, type BucketStat } from '../reading-options';
import { DEFAULT_HEATMAP_ROWS, MAX_HEATMAP_ROWS } from './fleet-heatmap-limits';

export const MAX_HEATMAP_COLUMNS = 36;
// Every width divides a day, so a column starts where the store's own bucket does (UTC).
const WIDTHS = [60, 120, 300, 600, 900, 1800, 3600, 7200, 10_800, 21_600, 43_200, 86_400];

export interface HeatmapColumns {
  first: number;
  count: number;
  width: number;
}

/** The narrowest columns that cover the window without exceeding MAX_HEATMAP_COLUMNS. */
export function heatmapColumns(from: number, to: number): HeatmapColumns {
  for (const seconds of WIDTHS) {
    const width = seconds * 1000;
    const first = Math.floor(from / width) * width;
    const count = Math.floor(to / width) - first / width + 1;
    if (count <= MAX_HEATMAP_COLUMNS) return { first, count, width };
  }
  throw new RangeError('The heat map window is too long');
}

export function heatmapRowLimit(authored: number | undefined): number {
  if (authored === undefined || !Number.isInteger(authored) || authored < 1) return DEFAULT_HEATMAP_ROWS;
  return Math.min(authored, MAX_HEATMAP_ROWS);
}

/** One device's values, a slot per column; null where the device has no reading. */
export function heatmapCells(columns: HeatmapColumns, name: string, stat: BucketStat, buckets: readonly MeasurementBucket[]) {
  const cells = Array<number | null>(columns.count).fill(null);
  for (const bucket of buckets) {
    const column = (Date.parse(bucket.bucketStart) - columns.first) / columns.width;
    if (bucket.name !== name || !Number.isInteger(column) || column < 0 || column >= columns.count) {
      throw new Error('Invalid measurement bucket');
    }
    if (bucket.count !== 0) cells[column] = bucketValue(bucket, stat);
  }
  return cells;
}

export interface HeatmapRow {
  token: string;
  label: string;
}

/** The rows drawn: by name, so a device keeps its place between refreshes. */
export function heatmapRows(members: readonly MemberRef[], limit: number, locale?: string): HeatmapRow[] {
  const named = members.map(({ token, name }) => ({ token, label: name?.trim() || token }));
  const times = new Map<string, number>();
  for (const { label } of named) times.set(label, (times.get(label) ?? 0) + 1);
  const order = new Intl.Collator(locale, { numeric: true });
  return named
    .map((row) => (times.get(row.label)! > 1 && row.label !== row.token ? { ...row, label: `${row.label} (${row.token})` } : row))
    .sort((a, b) => order.compare(a.label, b.label) || (a.token < b.token ? -1 : 1))
    .slice(0, limit);
}

/** Where a value sits between the ends of the scale, 0 to 1. One value alone sits in the middle. */
export function heatmapShade(value: number, min: number, max: number): number {
  if (!(max > min)) return 0.5;
  // Halved first, so ends of opposite sign near the largest number do not overflow.
  return Math.min(1, Math.max(0, (value / 2 - min / 2) / (max / 2 - min / 2)));
}
