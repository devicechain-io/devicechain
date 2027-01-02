// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The data feed of an aggregate widget: the exact aggregates of its measurements over its span,
// plus the newest live reading of each. Loaded on first use (connected-widget.tsx imports it
// dynamically), so a board with no aggregate widget never downloads it.
//
// The aggregates are folded from the source's own buckets (WidgetDataSource.bucketMeasurements: each
// carries the exact count, min, max and sum), never from the chart seed: a seed is a series of bucket
// AVERAGES, and a minimum or maximum cannot be recovered from those. A source that produces no
// buckets is an explained state, not a guess.
//
//   - the span is the widget's pinned one, else the board's (DEFAULT_TIME_RANGE_SECONDS off a board);
//   - the window is whole minutes (aggregateWindow), so it holds no reading from before the span;
//   - live, the read ends at the last minute and repeats on the boundaries of aggregateRefreshMs
//     (one chart bucket of the span: a minute for an hour, 42 minutes for a week), so every card on
//     the board reads at the same moment and the hub serves identical reads once; paused, it ends
//     at the freeze instant and is read once, so the number on screen does not move;
//   - a card with `sparkline` set reads the SAME window in the span's chart buckets
//     (bucketSecondsFor) instead of one, and keeps each bucket as a trend point; the figure is
//     folded from those buckets and is the same number either way;
//   - a hidden tab does not read; it reads once when it is shown again;
//   - a live feed that resumes after an interruption reads again at once, so the figures take in
//     the readings sent during the outage (and a read that failed during it stops saying so) without
//     waiting for the next refresh, which on a week's span is 42 minutes away;
//   - a read for a different selector, span or freeze instant is not shown under the new one: a
//     result is tagged with the key it was read for, and a mismatch reads as loading;
//   - a card showing the latest reading ('last') is also handed the newest stored bucket by the board
//     (initialSamples), a minute's mean standing in until a live reading arrives and never over one.

import {
  bucketSecondsFor,
  DEFAULT_TIME_RANGE_SECONDS,
  type AggregateResult,
  type AggregateStreamState,
  type MeasurementSample,
  type WidgetActions,
  type WidgetDataSource,
  type WidgetDescriptor,
  type WidgetInstance,
} from '@devicechain/dashboards';
import { isForbiddenError } from '@devicechain/client';
import { optBoolean, optString, useMeasurementStream, useWidgetTimeRange } from '@devicechain/widget-sdk';
import { useEffect, useMemo, useReducer, useState, type ComponentType } from 'react';

import { aggregateBuckets, aggregateRefreshMs, aggregateSeries, aggregateWindow } from './aggregate-fold';
import { measurementSpan } from './binding-policy';
import { parseStat, statReading } from './aggregate-reading';
import { usePeriodDelta } from './period-delta';
import { newestActual, readingStrings, useExactSeed, useStoredLatest } from './reading-feeds';
import { chartHistory, comparesPeriods, seedNames, wantsExactSeed } from './reading-options';

const LOADING: AggregateResult = { status: 'loading' };

export interface AggregateFeedProps {
  hub: WidgetDataSource;
  widget: WidgetInstance;
  descriptor: WidgetDescriptor;
  // The widget's component, and the host's pane for a stream that failed (before any figure).
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  Component: ComponentType<any>;
  actions: WidgetActions | undefined;
  // The stored latest reading of a card that shows it (see seedKey in dashboard-renderer.tsx).
  initialSamples?: MeasurementSample[];
  initialSamplesAsOf?: number;
  onReconnect?: () => void;
  ErrorFrame: ComponentType<{ widget: WidgetInstance; error: unknown }>;
}

export default function AggregateFeed({ hub, widget, descriptor, Component, actions, ErrorFrame, initialSamples, initialSamplesAsOf, onReconnect }: AggregateFeedProps) {
  const range = useWidgetTimeRange();
  const now = useMemo(() => (hub.now ? () => hub.now!() : Date.now), [hub]);
  const spanSeconds = measurementSpan(descriptor, widget, range?.spanSeconds) ?? DEFAULT_TIME_RANGE_SECONDS;
  const pausedAt = range?.paused ? range.pausedAt : undefined;
  const ds = widget.datasource;

  // The newest live reading per measurement. It holds one sample: only `latest` is read, and the
  // pause keeps it from moving.
  const [resumes, resumed] = useReducer((n: number) => n + 1, 0);
  const exact = wantsExactSeed(descriptor, widget);
  const exactSeed = useExactSeed(hub, exact && ds?.kind === 'device' ? ds.deviceToken : undefined, seedNames(descriptor, widget),
    spanSeconds, pausedAt, resumes);
  const seed = exact ? exactSeed?.status === 'ready' ? exactSeed.samples : undefined : initialSamples;
  const stream = useMeasurementStream(hub, ds, {
    window: exact ? 300 : 1,
    pausedAt,
    now,
    initialSamples: seed,
    initialSamplesAsOf,
    onReconnect: () => {
      resumed();
      onReconnect?.();
    },
  });

  const trend = optBoolean(widget.options, 'sparkline');
  const compare = comparesPeriods(descriptor, widget);
  const stat = parseStat(optString(widget.options, 'stat'));
  const resolution = trend ? chartHistory(widget).interval : undefined;
  const key = JSON.stringify([ds ?? null, spanSeconds, pausedAt ?? null, trend, resolution, compare && stat !== 'last']);
  const supported = hub.bucketMeasurements !== undefined;
  const [tagged, setTagged] = useState<{ key: string; result: AggregateResult }>({ key, result: LOADING });

  useEffect(() => {
    if (!supported || !ds) return;
    let current = true;
    // Reads overlap (a boundary, a tab shown, a reconnect); only the NEWEST one's outcome is applied.
    let latest = 0;
    const run = (): void => {
      const mine = ++latest;
      const { window, spanSeconds: covered } = aggregateWindow(spanSeconds, pausedAt ?? now(), trend ? bucketSecondsFor(spanSeconds) : undefined);
      if (resolution !== undefined) window.intervalSeconds = resolution;
      // Comparison periods include the same sub-millisecond edge on the raw path.
      if (compare && stat !== 'last') window.endTime = window.endTime.replace(/Z$/, '999999Z');
      // Folded inside the chain, so a bucket that cannot be trusted fails the read like a network error.
      hub.bucketMeasurements!(ds, window).then((buckets) => ({ byName: aggregateBuckets(buckets), buckets })).then(
        ({ byName, buckets }) => {
          if (!current || mine !== latest) return;
          freshness?.settle('ready');
          const { startTime, endTime } = window;
          const series = trend ? { series: aggregateSeries(buckets) } : {};
          setTagged({ key, result: { status: 'ready', byName, ...series, startTime, endTime, spanSeconds: covered } });
        },
        (err: unknown) => {
          if (!current || mine !== latest) return;
          freshness?.settle(isForbiddenError(err) ? 'unavailable' : 'failed');
          const message = err instanceof Error ? err.message : String(err);
          setTagged({ key, result: { status: 'unavailable', reason: 'failed', message } });
        },
      );
    };
    const freshness = ds.kind === 'unbound' ? undefined : hub.boardRefresh?.watch(run);
    const dispose = () => {
      current = false;
      freshness?.dispose();
    };
    run();
    // Paused, the window is fixed at the freeze instant: nothing new can land in it.
    if (pausedAt !== undefined) return dispose;
    const hidden = () => document.hidden;
    const every = aggregateRefreshMs(spanSeconds);
    let timer: ReturnType<typeof setTimeout>;
    const schedule = (): void => {
      timer = setTimeout(
        () => {
          if (!hidden()) run();
          schedule();
        },
        every - (now() % every),
      );
    };
    schedule();
    const shown = (): void => {
      if (!hidden()) run();
    };
    document.addEventListener('visibilitychange', shown);
    return () => {
      dispose();
      clearTimeout(timer);
      document.removeEventListener('visibilitychange', shown);
    };
    // `ds` is read through `key` (value identity), not by reference.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hub, supported, key, resumes]);

  let aggregates: AggregateResult;
  if (!supported) aggregates = { status: 'unavailable', reason: 'unsupported' };
  else if (!ds) aggregates = { status: 'ready', byName: {}, startTime: '', endTime: '', spanSeconds };
  else aggregates = tagged.key === key ? tagged.result : LOADING;

  const stored = useStoredLatest(hub, ds, !exact && stat === 'last', pausedAt, resumes, stream);
  const latest = exact ? newestActual(pausedAt, stream.samples, Object.values(stream.latest), seed ?? [])
    : stored.loading ? {} : stored.latest;
  const data: AggregateStreamState = { aggregates, latest, error: stream.error };
  const reading = compare ? statReading(widget, data, stat) : undefined;
  const comparison = usePeriodDelta(hub, compare, ds, spanSeconds, pausedAt, stat,
    reading?.kind === 'value' ? reading : undefined, { result: aggregates, fold: aggregateBuckets });
  if (exactSeed?.status === 'unavailable') return <ErrorFrame widget={widget} error={readingStrings().unsupported} />;
  if (exactSeed?.status === 'failed' && Object.keys(latest).length === 0) return <ErrorFrame widget={widget} error={exactSeed.error} />;
  const seeding = exactSeed ?? (stored.loading ? { status: 'loading' as const } : undefined);
  if (comparison || seeding) return data.error ? <ErrorFrame widget={widget} error={data.error} />
    : <Component widget={widget} data={{ ...data, comparison, exactSeed: seeding }} actions={actions} />;
  return data.error ? <ErrorFrame widget={widget} error={data.error} /> : <Component widget={widget} data={data} actions={actions} />;
}
