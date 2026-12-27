// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The same hours on earlier days, for the band behind a time-series chart. It says where the values were,
// and nothing about where they should be.

import { isForbiddenError } from '@devicechain/client';
import type { WidgetDataSource } from '@devicechain/dashboards';
import { useEffect, useState } from 'react';

import { readPeriod, withDeadline, type ChartPeriod, type useChartPeriods } from './chart-period-feed';
import { useBoardRead } from './reading-feeds';
import type { BucketStat } from './reading-options';

const HOUR_MS = 3_600_000;
export const DAY_MS = 86_400_000;

/** Reads each of the last `days` days once per hour of the board's window. Undefined while they load. */
export function usePastDays(
  hub: WidgetDataSource, ds: Parameters<typeof useChartPeriods>[1],
  current: Pick<ChartPeriod, 'from' | 'to'> | undefined, interval: number, stat: BucketStat, days: number | undefined,
): readonly ChartPeriod[] | undefined {
  // Whole hours, so a live board does not read closed days again every minute, and whole buckets.
  const step = Math.max(HOUR_MS, interval * 1000);
  const from = current && Math.floor(current.from / step) * step;
  const to = current && Math.ceil(current.to / step) * step;
  const active = days !== undefined && from !== undefined && to !== undefined && Boolean(hub.bucketMeasurements);
  const key = JSON.stringify([ds, interval, stat, days]);
  const { refresh, watch } = useBoardRead(hub, key, active);
  const [answer, setAnswer] = useState<{ hub: WidgetDataSource; key: string; past: ChartPeriod[] }>();
  useEffect(() => {
    if (!active) return;
    let cancelled = false;
    void Promise.all(Array.from({ length: days }, (_, i) => {
      const shift = (i + 1) * DAY_MS;
      const window = { from: from - shift, to: to - shift, shift };
      return withDeadline(readPeriod(hub, ds, window, interval, stat), window);
    })).then((past) => {
      if (cancelled) return;
      const failure = past.find(({ read }) => read.status === 'failed')?.read;
      watch.current?.settle(failure?.status === 'failed' ? (isForbiddenError(failure.error) ? 'unavailable' : 'failed') : 'ready');
      setAnswer({ hub, key, past });
    });
    return () => { cancelled = true; };
    // The key compares the request's inputs by value.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hub, key, active, from, to, refresh, watch]);
  return active && answer?.hub === hub && answer.key === key ? answer.past : undefined;
}

export interface PastBucket {
  /** The start of the current bucket this one is compared with. */
  start: number;
  low: number;
  high: number;
}

export interface PastBand {
  buckets: ReadonlyMap<number, PastBucket>;
  /** Days with at least one reading in the band. */
  used: number;
  failed: number;
}

/** The lowest and highest value at the same time of day. One day alone is not a range, so it has none. */
export function pastDaysBand(
  { first, count, width, metric }: { first: number; count: number; width: number; metric: string }, past: readonly ChartPeriod[],
): PastBand {
  const at = new Map<number, Array<{ value: number; shift: number }>>();
  for (const { shift, read } of past) {
    if (read.status !== 'ready') continue;
    for (const { name, value, occurredTime } of read.samples) {
      const start = Date.parse(occurredTime!) + shift;
      if (name !== metric || value === null || start < first || start >= first + count * width) continue;
      at.set(start, [...(at.get(start) ?? []), { value, shift }]);
    }
  }
  const buckets = new Map<number, PastBucket>();
  const used = new Set<number>();
  for (const [start, found] of at) {
    if (found.length < 2) continue;
    const values = found.map(({ value }) => value);
    buckets.set(start, { start, low: Math.min(...values), high: Math.max(...values) });
    for (const { shift } of found) used.add(shift);
  }
  return { buckets, used: used.size, failed: past.filter(({ read }) => read.status === 'failed').length };
}
