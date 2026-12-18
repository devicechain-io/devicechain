// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { isForbiddenError } from '@devicechain/client';
import { historyWindowFor, type DatasourceSelector, type MeasurementSample, type WidgetDataSource } from '@devicechain/dashboards';
import { useEffect, useState } from 'react';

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

async function readPeriod(
  hub: WidgetDataSource, ds: DeviceSelector, span: number, end: number, shift: number, interval: number, stat: BucketStat,
): Promise<ChartPeriod> {
  const window = historyWindowFor(span, end);
  const from = Date.parse(window.startTime);
  // The query's end is inclusive. Keep the two adjacent periods disjoint.
  window.endTime = new Date(end - 1).toISOString().replace(/Z$/, '999999Z');
  window.intervalSeconds = interval;
  let read: ReadingLoad = UNAVAILABLE;
  try {
    if (hub.bucketMeasurements) {
      const rows = await hub.bucketMeasurements(ds, window);
      const seen = new Set<string>();
      const samples = rows.map((row): MeasurementSample => {
        const start = Date.parse(row.bucketStart);
        const id = JSON.stringify([row.name, start]);
        if (!Number.isFinite(start) || start >= end || start + interval * 1000 <= from || seen.has(id)) {
          throw new Error('Invalid measurement bucket');
        }
        seen.add(id);
        return {
          id, deviceToken: ds.deviceToken, eventType: 0, name: row.name,
          occurredTime: row.bucketStart, value: bucketValue(row, stat), classifier: null, bucketSeconds: interval,
        };
      });
      read = { status: 'ready', samples };
    }
  } catch (error) {
    read = { status: 'failed', error };
  }
  return { from, to: end, shift, read };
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
  useEffect(() => {
    let cancelled = false;
    const now = hub.now?.() ?? Date.now();
    const end = pausedAt ?? Math.floor(now / MINUTE_MS) * MINUTE_MS;
    const reads = [readPeriod(hub, ds, span, end, 0, interval, stat)];
    if (shift !== undefined) reads.push(readPeriod(hub, ds, span, end - shift, shift, interval, stat));
    void Promise.all(reads).then((periods) => {
      if (cancelled) return;
      const failure = periods.find(({ read }) => read.status === 'failed')?.read;
      watch.current?.settle(failure?.status === 'failed' ? (isForbiddenError(failure.error) ? 'unavailable' : 'failed') : 'ready');
      setAnswer({ hub, key, periods });
    });
    return () => { cancelled = true; };
    // The key compares all request inputs by value.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hub, key, tick, refresh, watch]);
  return answer?.hub === hub && answer.key === key ? answer.periods : undefined;
}
