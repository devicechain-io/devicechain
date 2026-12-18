// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { historyWindowFor, type MeasurementSample, type WidgetDataSource, type WidgetInstance } from '@devicechain/dashboards';
import { useEffect, useState } from 'react';

import { seedWindow } from './seed-window';
import { bucketValue, chartInterval, type BucketStat } from './reading-options';

export type ReadingLoad = { status: 'loading' | 'unavailable' } | { status: 'failed'; error: unknown } | { status: 'ready'; samples: MeasurementSample[] };
const LOADING: ReadingLoad = { status: 'loading' };
const UNAVAILABLE: ReadingLoad = { status: 'unavailable' };

export function useReadingRefresh(active: boolean, every: number): number {
  const [tick, setTick] = useState(0);
  useEffect(() => {
    if (!active) return;
    const refresh = () => {
      if (!document.hidden) setTick((n) => n + 1);
    };
    const timer = setInterval(refresh, every);
    document.addEventListener('visibilitychange', refresh);
    return () => {
      clearInterval(timer);
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [active, every]);
  return tick;
}

export function useExactSeed(
  hub: WidgetDataSource,
  token: string | undefined,
  names: readonly string[],
  span: number,
  pausedAt: number | undefined,
  reconnects: number,
): ReadingLoad | undefined {
  const key = JSON.stringify([token, names, pausedAt, pausedAt === undefined ? null : span]);
  const revision = pausedAt === undefined ? reconnects : 0;
  const [answer, setAnswer] = useState<{ hub: WidgetDataSource; key: string; read: ReadingLoad }>();
  useEffect(() => {
    if (!token || !hub.latestMeasurements) return;
    let cancelled = false;
    const bounds = pausedAt === undefined ? undefined : historyWindowFor(span, pausedAt);
    void hub.latestMeasurements(token, names, bounds && { startTime: bounds.startTime, endTime: bounds.endTime }).then(
      (samples) => { if (!cancelled) setAnswer({ hub, key, read: { status: 'ready', samples } }); },
      (error: unknown) => { if (!cancelled) setAnswer({ hub, key, read: { status: 'failed', error } }); },
    );
    return () => { cancelled = true; };
    // The key compares the names and the effective historical window by value.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hub, key, revision]);
  if (!token) return undefined;
  if (!hub.latestMeasurements) return UNAVAILABLE;
  return answer?.hub === hub && answer.key === key ? answer.read : LOADING;
}

export function useChartBuckets(
  hub: WidgetDataSource,
  ds: WidgetInstance['datasource'],
  span: number,
  pausedAt: number | undefined,
  spec: { selected: boolean; stat: BucketStat; interval?: number },
  reconnects: number,
): ReadingLoad | undefined {
  const interval = chartInterval(span, spec.interval);
  const tick = useReadingRefresh(spec.selected && pausedAt === undefined, Math.min(interval, 300) * 1000);
  const revision = pausedAt === undefined ? reconnects : 0;
  const key = JSON.stringify([ds, span, pausedAt, spec.stat, interval, spec.selected]);
  const [answer, setAnswer] = useState<{ hub: WidgetDataSource; key: string; read: ReadingLoad }>();
  useEffect(() => {
    if (!spec.selected || !hub.bucketMeasurements || ds?.kind !== 'device') return;
    let cancelled = false;
    const window = seedWindow(span, pausedAt ?? hub.now?.() ?? Date.now());
    window.intervalSeconds = interval;
    void hub.bucketMeasurements(ds, window).then((buckets) =>
      buckets.map((b): MeasurementSample => ({
        id: `${ds.deviceToken}-${b.name}-${b.bucketStart}`,
        deviceToken: ds.deviceToken,
        eventType: 0,
        occurredTime: b.bucketStart < window.startTime ? window.startTime : b.bucketStart,
        name: b.name,
        value: bucketValue(b, spec.stat),
        classifier: null,
        bucketSeconds: interval,
      })),
    ).then(
      (samples) => { if (!cancelled) setAnswer({ hub, key, read: { status: 'ready', samples } }); },
      (error: unknown) => { if (!cancelled) setAnswer({ hub, key, read: { status: 'failed', error } }); },
    );
    return () => { cancelled = true; };
    // The key compares the selector and chart options by value.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hub, key, tick, revision]);
  if (!spec.selected || ds?.kind !== 'device') return undefined;
  if (!hub.bucketMeasurements) return UNAVAILABLE;
  return answer?.hub === hub && answer.key === key ? answer.read : LOADING;
}

// The stream normally lets the live tail take precedence over a synthetic seed. For exact
// readings use measurement time so a late delivery cannot supersede a newer projection.
export function newestActual(
  until: number | undefined,
  ...sources: ReadonlyArray<ReadonlyArray<MeasurementSample>>
): Record<string, MeasurementSample> {
  const latest = new Map<string, MeasurementSample>();
  for (const samples of sources) {
    for (const sample of samples) {
      const at = Date.parse(sample.occurredTime ?? '');
      if (sample.bucketSeconds !== undefined || !Number.isFinite(at) || (until !== undefined && at > until)) continue;
      const previous = latest.get(sample.name);
      if (!previous || at >= Date.parse(previous.occurredTime!)) latest.set(sample.name, sample);
    }
  }
  return Object.fromEntries(latest);
}
