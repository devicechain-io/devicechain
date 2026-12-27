// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { MeasurementBucket, MeasurementSample } from '@devicechain/dashboards';

import { DEFAULT_CORRELATION_DEVICES, MAX_CORRELATION_DEVICES } from './correlation-chart-limits';

export interface CorrelationPoint {
  key: string;
  /** The device, when the chart compares devices. */
  label?: string;
  x: number;
  y: number;
  /** When each value was measured: one instant for a bucket's two averages. */
  xAt: number;
  yAt: number;
}

export function correlationDeviceLimit(authored: number | undefined): number {
  if (authored === undefined || !Number.isInteger(authored) || authored < 1) return DEFAULT_CORRELATION_DEVICES;
  return Math.min(authored, MAX_CORRELATION_DEVICES);
}

/** One device over time: the averages of both measurements in the same bucket. A bucket with only one
 *  of the two has no point, and is counted. */
export function pairBuckets(buckets: readonly MeasurementBucket[], xName: string, yName: string) {
  const byStart = new Map<number, { x?: number; y?: number }>();
  for (const { name, bucketStart, avg, count } of buckets) {
    const start = Date.parse(bucketStart);
    if ((name !== xName && name !== yName) || Number.isNaN(start)) throw new Error('Invalid measurement bucket');
    if (avg === null || count === 0) continue;
    const pair = byStart.get(start) ?? {};
    if (name === xName) pair.x = avg;
    if (name === yName) pair.y = avg;
    byStart.set(start, pair);
  }
  const points: CorrelationPoint[] = [];
  let unpaired = 0;
  for (const [start, { x, y }] of byStart) {
    if (x === undefined || y === undefined) unpaired++;
    else points.push({ key: String(start), x, y, xAt: start, yAt: start });
  }
  return { points, unpaired };
}

/** One device among many: the newest reading of each measurement, neither older than `from`. */
export function pairLatest(samples: readonly MeasurementSample[], xName: string, yName: string, from: number) {
  const newest = (name: string) => {
    let found: { value: number; at: number } | undefined;
    for (const sample of samples) {
      const at = Date.parse(sample.occurredTime ?? '');
      if (sample.name === name && sample.value !== null && at >= from && !(found && found.at >= at)) found = { value: sample.value, at };
    }
    return found;
  };
  const x = newest(xName);
  const y = newest(yName);
  return x && y && { x: x.value, y: y.value, xAt: x.at, yAt: y.at };
}

export interface Axis {
  min: number;
  max: number;
  ticks: number[];
}

/** An axis that holds every value, with ends and ticks on round numbers. It need not include zero. */
export function valueAxis(values: readonly number[], intervals: number): Axis {
  let min = Math.min(...values);
  let max = Math.max(...values);
  if (min === max) {
    const pad = Math.abs(min) / 10 || 1;
    min -= pad;
    max += pad;
  }
  const rough = (max / 2 - min / 2) / (Math.max(1, intervals) / 2);
  const power = 10 ** Math.floor(Math.log10(rough));
  const step = [1, 2, 2.5, 5, 10].map((n) => n * power).find((n) => n >= rough * (1 - 1e-9))!;
  const first = Math.floor(min / step + 1e-9);
  const last = Math.ceil(max / step - 1e-9);
  const ticks = Array.from({ length: last - first + 1 }, (_, i) => Number(((first + i) * step).toPrecision(12)));
  return { min: ticks[0]!, max: ticks[ticks.length - 1]!, ticks };
}
