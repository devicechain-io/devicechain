// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { isForbiddenError } from '@devicechain/client';
import { DEFAULT_TIME_RANGE_SECONDS, historyWindowFor, type BoardRefresh, type MeasurementSample, type WidgetDataSource, type WidgetInstance } from '@devicechain/dashboards';
import { viewerLocale } from '@devicechain/widget-sdk';
import { useEffect, useRef, useState } from 'react';

import { seedWindow } from './seed-window';
import { bucketValue, chartInterval, type BucketStat } from './reading-options';

export type ReadingLoad = { status: 'loading' | 'unavailable' } | { status: 'failed'; error: unknown } | { status: 'ready'; samples: MeasurementSample[] };
const LOADING: ReadingLoad = { status: 'loading' };
const UNAVAILABLE: ReadingLoad = { status: 'unavailable' };

const READING_STRINGS = {
  en: { unsupported: 'This data source cannot provide exact readings', partial: 'Partial data: the latest reading search reached its page limit', rollups: 'This data source cannot provide comparison history' },
  es: { unsupported: 'Esta fuente de datos no puede proporcionar lecturas exactas', partial: 'Datos parciales: la búsqueda de la última lectura alcanzó su límite de páginas', rollups: 'Esta fuente de datos no puede proporcionar historial para la comparación' },
  zh: { unsupported: '此数据源无法提供精确读数', partial: '数据不完整：最新读数搜索已达到页数上限', rollups: '此数据源无法提供用于比较的历史数据' },
  de: { unsupported: 'Diese Datenquelle kann keine exakten Messwerte liefern', partial: 'Unvollständige Daten: Die Suche nach dem neuesten Messwert hat das Seitenlimit erreicht', rollups: 'Diese Datenquelle kann keinen Messverlauf für den Vergleich liefern' },
};

export function readingStrings() {
  const language = viewerLocale()?.toLowerCase().split('-')[0];
  return language === 'es' || language === 'zh' || language === 'de' ? READING_STRINGS[language] : READING_STRINGS.en;
}

export function useBoardRead(hub: Pick<WidgetDataSource, 'boardRefresh'>, key: string, active: boolean) {
  const [refresh, setRefresh] = useState(0);
  const watch = useRef<ReturnType<BoardRefresh['watch']> | undefined>(undefined);
  useEffect(() => {
    if (!active) return;
    const feed = hub.boardRefresh?.watch(() => setRefresh((n) => n + 1));
    watch.current = feed;
    return () => {
      watch.current = undefined;
      feed?.dispose();
    };
  }, [hub, key, active]);
  return { refresh, watch };
}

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
  const { refresh, watch } = useBoardRead(hub, key, Boolean(token && hub.latestMeasurements));
  const [answer, setAnswer] = useState<{ hub: WidgetDataSource; key: string; read: ReadingLoad }>();
  useEffect(() => {
    if (!token || !hub.latestMeasurements) return;
    let cancelled = false;
    const bounds = pausedAt === undefined ? undefined : historyWindowFor(span, pausedAt);
    void hub.latestMeasurements(token, names, bounds && { startTime: bounds.startTime, endTime: bounds.endTime }).then(
      (samples) => {
        if (cancelled) return;
        watch.current?.settle('ready');
        setAnswer({ hub, key, read: { status: 'ready', samples } });
      },
      (error: unknown) => {
        if (cancelled) return;
        watch.current?.settle(isForbiddenError(error) ? 'unavailable' : 'failed');
        setAnswer({ hub, key, read: { status: 'failed', error } });
      },
    );
    return () => { cancelled = true; };
    // The key compares the names and the effective historical window by value.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hub, key, revision, refresh, watch]);
  if (!token) return undefined;
  if (!hub.latestMeasurements) return UNAVAILABLE;
  return answer?.hub === hub && answer.key === key ? answer.read : LOADING;
}

export function useChartBuckets(
  hub: WidgetDataSource,
  ds: WidgetInstance['datasource'],
  span: number,
  pausedAt: number | undefined,
  spec: { selected: boolean; stat: BucketStat; interval?: number; exactWindow?: boolean },
  reconnects: number,
): ReadingLoad | undefined {
  const interval = chartInterval(span, spec.interval);
  const tick = useReadingRefresh(spec.selected && pausedAt === undefined, Math.min(interval, 300) * 1000);
  const revision = pausedAt === undefined ? reconnects : 0;
  const key = JSON.stringify([ds, span, pausedAt, spec.stat, interval, spec.selected, spec.exactWindow]);
  const { refresh, watch } = useBoardRead(hub, key, spec.selected && Boolean(hub.bucketMeasurements) && ds?.kind === 'device');
  const [answer, setAnswer] = useState<{ hub: WidgetDataSource; key: string; read: ReadingLoad }>();
  useEffect(() => {
    if (!spec.selected || !hub.bucketMeasurements || ds?.kind !== 'device') return;
    let cancelled = false;
    const window = spec.exactWindow && pausedAt !== undefined
      ? historyWindowFor(span, pausedAt)
      : seedWindow(span, pausedAt ?? hub.now?.() ?? Date.now());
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
      (samples) => {
        if (cancelled) return;
        watch.current?.settle('ready');
        setAnswer({ hub, key, read: { status: 'ready', samples } });
      },
      (error: unknown) => {
        if (cancelled) return;
        watch.current?.settle(isForbiddenError(error) ? 'unavailable' : 'failed');
        setAnswer({ hub, key, read: { status: 'failed', error } });
      },
    );
    return () => { cancelled = true; };
    // The key compares the selector and chart options by value.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hub, key, tick, revision, refresh, watch]);
  if (!spec.selected || ds?.kind !== 'device') return undefined;
  if (!hub.bucketMeasurements) return UNAVAILABLE;
  return answer?.hub === hub && answer.key === key ? answer.read : LOADING;
}

// A widget that shows the current value starts from the latest STORED reading. The history
// seed is per-bucket averages: good for drawing, not a reading anyone took. A name the read
// cannot answer (a source without it, a refusal, a failure) keeps what the stream has.
// `loading` is while there is no actual reading to show yet, so that no average is shown first.
export function useStoredLatest(
  hub: WidgetDataSource,
  ds: WidgetInstance['datasource'],
  active: boolean,
  pausedAt: number | undefined,
  reconnects: number,
  stream: { latest: Record<string, MeasurementSample>; samples: MeasurementSample[] },
): { latest: Record<string, MeasurementSample>; loading: boolean } {
  const read = useExactSeed(hub, active && hub.latestMeasurements && ds?.kind === 'device' ? ds.deviceToken : undefined,
    ds?.kind === 'device' ? ds.measurements : [], DEFAULT_TIME_RANGE_SECONDS, pausedAt, reconnects);
  if (!read) return { latest: stream.latest, loading: false };
  const actual = newestActual(pausedAt, stream.samples, Object.values(stream.latest), read.status === 'ready' ? read.samples : []);
  return { latest: { ...stream.latest, ...actual }, loading: read.status === 'loading' && Object.keys(actual).length === 0 };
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
