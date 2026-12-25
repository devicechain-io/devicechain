// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { MeasurementBucket, RangeWindow } from '@devicechain/dashboards';

const HISTOGRAM_BINS = 10;
export const DAY_SECONDS = 86_400;
const DAY_MS = DAY_SECONDS * 1000;

export function histogramBins(values: readonly number[]) {
  if (values.length === 0) return [];
  const min = Math.min(...values);
  const max = Math.max(...values);
  if (min === max) return [{ from: min, to: max, count: values.length }];

  // Interpolate without subtracting opposite extremes. Deduplicate edges when the
  // observed range is only a few representable floating-point values wide.
  const edges = [min];
  for (let i = 1; i < HISTOGRAM_BINS; i++) {
    const t = i / HISTOGRAM_BINS;
    const edge = min <= 0 && max >= 0 ? min * (1 - t) + max * t : min + (max - min) * t;
    if (edge > edges[edges.length - 1] && edge < max) edges.push(edge);
  }
  const bins = edges.map((from, i) => ({ from, to: edges[i + 1] ?? max, count: 0 }));
  for (const value of values) {
    // Half-open bins, except the last one includes the observed maximum.
    const i = bins.findIndex((bin) => value < bin.to);
    bins[i === -1 ? bins.length - 1 : i].count++;
  }
  return bins;
}

function utcDay(ms: number) {
  return Math.floor(ms / DAY_MS) * DAY_MS;
}

export function calendarDays(bounds: RangeWindow, measurement: string, buckets: readonly MeasurementBucket[]) {
  const first = utcDay(Date.parse(bounds.startTime));
  const last = utcDay(Date.parse(bounds.endTime));
  const values = new Map<number, number | null>();
  for (const bucket of buckets) {
    const at = Date.parse(bucket.bucketStart);
    if (bucket.name !== measurement || !(at >= first && at <= last) || at !== utcDay(at) || values.has(at)) {
      throw new Error('Invalid daily measurement bucket');
    }
    const value = bucket.count === 0 ? null : bucket.avg;
    if (value === null ? (bucket.count ?? 0) > 0 : !Number.isFinite(value)) {
      throw new Error('Invalid daily measurement average');
    }
    values.set(at, value);
  }
  return Array.from({ length: (last - first) / DAY_MS + 1 }, (_, index) => {
    const at = first + index * DAY_MS;
    return { at, value: values.get(at) ?? null };
  });
}
