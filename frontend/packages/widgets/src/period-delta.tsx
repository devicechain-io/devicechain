// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { AggregateResult, MeasurementAggregate, MeasurementBucket, WidgetDataSource, WidgetInstance } from '@devicechain/dashboards';
import { css, flashTextStyle, fontVar, formatValue, viewerLocale } from '@devicechain/widget-sdk';
import { useEffect, useState } from 'react';

import { useReadingRefresh } from './reading-feeds';
import type { BucketStat } from './reading-options';

const MINUTE_MS = 60_000;
const WORDS = {
  en: { previous: 'vs previous period', loading: 'Loading previous period', missing: 'No comparable data', failed: 'No comparable data · previous period unavailable', zero: 'Percent unavailable · previous value was zero' },
  es: { previous: 'frente al período anterior', loading: 'Cargando el período anterior', missing: 'Sin datos comparables', failed: 'Sin datos comparables · período anterior no disponible', zero: 'Porcentaje no disponible · el valor anterior era cero' },
  zh: { previous: '与上一时段相比', loading: '正在加载上一时段', missing: '没有可比较的数据', failed: '没有可比较的数据 · 上一时段不可用', zero: '百分比不可用 · 上一时段的值为零' },
  de: { previous: 'zur Vorperiode', loading: 'Vorperiode wird geladen', missing: 'Keine vergleichbaren Daten', failed: 'Keine vergleichbaren Daten · Vorperiode nicht verfügbar', zero: 'Prozentangabe fehlt · der vorherige Wert war null' },
};

export type Comparison =
  | { status: 'loading' | 'missing' | 'failed' }
  | { status: 'ready'; change: number; percent: number | undefined };

const MISSING: Comparison = { status: 'missing' };

export function usePeriodDelta(
  hub: WidgetDataSource,
  enabled: boolean,
  ds: WidgetInstance['datasource'],
  span: number,
  pausedAt: number | undefined,
  stat: BucketStat | 'last',
  current: { name?: string; value: number; time?: string | null } | undefined,
  aggregate?: {
    result: AggregateResult;
    fold: (buckets: readonly MeasurementBucket[]) => Record<string, MeasurementAggregate>;
  },
): Comparison | undefined {
  // For a live last-reading comparison the current minute is in progress. Refresh the
  // previous period when the minute changes, preserving its length and adjacent boundary.
  useReadingRefresh(enabled && stat === 'last' && pausedAt === undefined, MINUTE_MS);
  const now = hub.now?.() ?? Date.now();
  const aggregates = aggregate?.result;
  const aggregateStart = aggregates?.status === 'ready' ? Date.parse(aggregates.startTime) : NaN;
  const exactStart = (pausedAt ?? Math.ceil(now / MINUTE_MS) * MINUTE_MS) - span * 1000;
  const start = stat === 'last'
    ? pausedAt === undefined && Number.isFinite(aggregateStart) ? aggregateStart : exactStart
    : aggregateStart;
  const length = stat === 'last' ? span * 1000 : aggregates?.status === 'ready' ? aggregates.spanSeconds * 1000 : 0;
  const name = current?.name;
  const timestamp = Date.parse(current?.time ?? '');
  const comparable = enabled && ds?.kind === 'device' && !!name && !!current && Number.isFinite(current.value)
    && Number.isFinite(start) && length > 0
    && (stat !== 'last' || (timestamp >= start && timestamp <= (pausedAt ?? now)));
  const token = ds?.kind === 'device' ? ds.deviceToken : undefined;
  const key = JSON.stringify([token, name, stat, start, length, comparable]);
  const [answer, setAnswer] = useState<{ hub: WidgetDataSource; key: string; baseline: number | null; failed?: boolean }>();

  useEffect(() => {
    if (!comparable || !token || !name) return;
    let cancelled = false;
    const startTime = new Date(start - length).toISOString();
    // Time filters are inclusive. Use the nanosecond just before the boundary
    // so the periods never overlap, including on the raw path.
    const endTime = new Date(start - 1).toISOString().replace(/Z$/, '999999Z');
    const fold = aggregate?.fold;
    const prior = stat === 'last'
      ? hub.latestMeasurements?.(token, [name], { startTime, endTime }).then((samples) => samples.find((s) => s.name === name)?.value ?? null)
      : fold && hub.bucketMeasurements?.({ kind: 'device', deviceToken: token, measurements: [name] }, {
        startTime, endTime, intervalSeconds: Math.max(60, length / 1000),
      }).then((buckets) => fold(buckets)[name]?.[stat] ?? null);
    void prior?.then(
      (baseline) => { if (!cancelled) setAnswer({ hub, key, baseline }); },
      () => { if (!cancelled) setAnswer({ hub, key, baseline: null, failed: true }); },
    );
    return () => { cancelled = true; };
    // The key identifies the measurement, statistic and previous period by value.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hub, key]);

  if (!enabled) return undefined;
  if (!comparable || !current) return MISSING;
  if (stat === 'last' ? !hub.latestMeasurements : !hub.bucketMeasurements || !aggregate) return { status: 'failed' };
  if (answer?.hub !== hub || answer.key !== key) return { status: 'loading' };
  if (answer.failed) return { status: 'failed' };
  const baseline = answer.baseline;
  if (baseline === null || !Number.isFinite(baseline)) return MISSING;
  const change = current.value - baseline;
  if (!Number.isFinite(change)) return MISSING;
  if (baseline === 0) return { status: 'ready', change, percent: undefined };
  const percent = change / Math.abs(baseline) * 100;
  return Number.isFinite(percent) ? { status: 'ready', change, percent } : MISSING;
}

export function PeriodDelta({ comparison, precision, unit, polarity }: {
  comparison: Comparison;
  precision?: number;
  unit?: string;
  polarity?: string;
}) {
  const language = viewerLocale()?.toLowerCase().split('-')[0];
  const words = language === 'es' || language === 'zh' || language === 'de' ? WORDS[language] : WORDS.en;
  const style = { fontSize: fontVar('xs'), color: css('muted-foreground'), overflowWrap: 'anywhere' } as const;
  if (comparison.status !== 'ready') return <div role="status" style={style}>{words[comparison.status]}</div>;
  const { change, percent } = comparison;
  const direction = change > 0 ? 'up' : change < 0 ? 'down' : 'flat';
  const sign = change > 0 ? '+' : '';
  const color = direction === 'flat' || polarity === 'neutral' ? css('foreground')
    : flashTextStyle(polarity === 'lowerIsBetter' ? (direction === 'up' ? 'down' : 'up') : direction).color;
  return (
    <div data-kpi-delta={direction} style={style}>
      <span style={{ color }}>{direction === 'up' ? '↑ ' : direction === 'down' ? '↓ ' : ''}{sign}{formatValue(change, precision)}{unit ? ` ${unit}` : ''}{percent === undefined ? '' : ` (${sign}${formatValue(percent, 1)}%)`}</span>
      {' '}{words.previous}
      {percent === undefined && <div>{words.zero}</div>}
    </div>
  );
}
