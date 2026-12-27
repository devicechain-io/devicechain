// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { isForbiddenError } from '@devicechain/client';
import type { DatasourceSelector, MeasurementSample, WidgetDataSource } from '@devicechain/dashboards';
import { useEffect, useRef, useState } from 'react';

import { useBoardRead, useReadingRefresh, type ReadingLoad } from './reading-feeds';
import { bucketValue, type BucketStat } from './reading-options';

const UNAVAILABLE: ReadingLoad = { status: 'unavailable' };

export interface ChartPeriod {
  from: number;
  to: number;
  shift: number;
  read: ReadingLoad;
}

type DeviceSelector = Extract<DatasourceSelector, { kind: 'device' }>;
const MINUTE_MS = 60_000;
// A read that has not answered by now becomes a visible failure instead of stalling the chart.
export const PERIOD_DEADLINE_MS = 30_000;
// Mutable only so a test can hold a read open past a refresh tick.
export const deadline = { ms: PERIOD_DEADLINE_MS };
export const PERIOD_TIMEOUT = 'PERIOD_TIMEOUT';

export function withDeadline(read: Promise<ChartPeriod>, period: Omit<ChartPeriod, 'read'>): Promise<ChartPeriod> {
  let timer: ReturnType<typeof setTimeout>;
  const late = new Promise<ChartPeriod>((resolve) => {
    timer = setTimeout(() => resolve({ ...period, read: { status: 'failed', error: new Error(PERIOD_TIMEOUT) } }), deadline.ms);
  });
  return Promise.race([read, late]).finally(() => clearTimeout(timer));
}

function period(span: number, end: number, shift: number): Omit<ChartPeriod, 'read'> {
  // Either pod version can expand a partial minute to the entire rollup bucket.
  // Floor both edges so adjacent windows agree on where that minute belongs.
  return {
    from: Math.floor((end - span * 1000) / MINUTE_MS) * MINUTE_MS,
    to: Math.floor(end / MINUTE_MS) * MINUTE_MS,
    shift,
  };
}

export async function readPeriod(
  hub: WidgetDataSource, ds: DeviceSelector, period: Omit<ChartPeriod, 'read'>, interval: number, stat: BucketStat,
): Promise<ChartPeriod> {
  const { from, to } = period;
  const window = {
    startTime: new Date(from).toISOString(),
    // The query's end is inclusive. PostgreSQL stores timestamps to the microsecond.
    endTime: new Date(to - 1).toISOString().replace(/Z$/, '999Z'),
    intervalSeconds: interval,
  };
  let read: ReadingLoad = UNAVAILABLE;
  try {
    if (hub.bucketMeasurements) {
      const rows = await hub.bucketMeasurements(ds, window);
      const seen = new Set<string>();
      const samples = rows.map((row): MeasurementSample => {
        const start = Date.parse(row.bucketStart);
        const id = JSON.stringify([row.name, start]);
        if (!Number.isFinite(start) || start >= to || start + interval * 1000 <= from || seen.has(id)) {
          throw new Error('Invalid measurement bucket');
        }
        seen.add(id);
        return {
          id, deviceToken: ds.deviceToken, eventType: 0, name: row.name,
          occurredTime: row.bucketStart, value: bucketValue(row, stat), classifier: null, bucketSeconds: interval,
          ...(row.displayName ? { displayName: row.displayName } : {}),
        };
      });
      read = { status: 'ready', samples };
    }
  } catch (error) {
    read = { status: 'failed', error };
  }
  return { ...period, read };
}

// The display names of the device's metrics. The chart never waits for them: it draws keys until
// they arrive, and keeps the keys if they do not.
export function useMetricNames(hub: WidgetDataSource, deviceToken: string): ReadonlyMap<string, string> | undefined {
  const [got, setGot] = useState<{ hub: WidgetDataSource; deviceToken: string; names: ReadonlyMap<string, string> }>();
  useEffect(() => {
    let live = true;
    void hub.metricNamesForDevice?.(deviceToken).then((names) => live && setGot({ hub, deviceToken, names }), () => undefined);
    return () => { live = false; };
  }, [hub, deviceToken]);
  return got?.hub === hub && got.deviceToken === deviceToken ? got.names : undefined;
}

// Read both windows from the same clock snapshot, and publish the pair together. An old
// selector, span or pause must never supply a baseline for the newly selected window.
export function useChartPeriods(
  hub: WidgetDataSource, ds: DeviceSelector, span: number, pausedAt: number | undefined,
  interval: number, stat: BucketStat, shift: number | undefined,
): readonly ChartPeriod[] | undefined {
  const key = JSON.stringify([ds, span, pausedAt, interval, stat, shift]);
  const tick = useReadingRefresh(pausedAt === undefined && Boolean(hub.bucketMeasurements), Math.min(interval, 300) * 1000);
  const { refresh, watch } = useBoardRead(hub, key, Boolean(hub.bucketMeasurements));
  const [answer, setAnswer] = useState<{ hub: WidgetDataSource; key: string; periods: ChartPeriod[] }>();
  // One pair of reads in flight per chart. A tick or an input change that arrives meanwhile is
  // merged into a single follow-up read, so a slow baseline cannot pile requests up.
  const gate = useRef<{ running: boolean; again: boolean; run?: () => void }>({ running: false, again: false });
  useEffect(() => {
    let cancelled = false;
    const state = gate.current;
    const start = () => {
      state.running = true;
      state.again = false;
      const now = hub.now?.() ?? Date.now();
      const end = pausedAt ?? Math.floor(now / MINUTE_MS) * MINUTE_MS;
      const windows = [period(span, end, 0)];
      if (shift !== undefined) windows.push(period(span, end - shift, shift));
      const reads = windows.map((window) => withDeadline(readPeriod(hub, ds, window, interval, stat), window));
      void Promise.all(reads).then((periods) => {
        state.running = false;
        if (!cancelled) {
          const failure = periods.find(({ read }) => read.status === 'failed')?.read;
          watch.current?.settle(failure?.status === 'failed' ? (isForbiddenError(failure.error) ? 'unavailable' : 'failed') : 'ready');
          setAnswer({ hub, key, periods });
        }
        if (state.again) state.run?.();
      });
    };
    state.run = start;
    if (state.running) state.again = true;
    else start();
    return () => {
      cancelled = true;
      if (state.run === start) state.run = undefined;
    };
    // The key compares all request inputs by value.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hub, key, tick, refresh, watch]);
  return answer?.hub === hub && answer.key === key ? answer.periods : undefined;
}
