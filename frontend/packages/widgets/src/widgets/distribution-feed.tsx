// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { isForbiddenError } from '@devicechain/client';
import {
  DEFAULT_TIME_RANGE_SECONDS,
  MAX_ABSOLUTE_SPAN_SECONDS,
  RAW_MEASUREMENT_ROW_LIMIT,
  rangeWindow,
  type WidgetDataSource,
  type WidgetInstance,
} from '@devicechain/dashboards';
import { optString, useWidgetTimeRange, type WidgetProps } from '@devicechain/widget-sdk';
import { useEffect, useState } from 'react';

import { calendarDays, DAY_SECONDS, histogramBins } from './distribution-model';
import { CalendarHeatmap, DistributionFrame, Histogram, type DistributionView } from './distribution-views';

type DistributionSource = Pick<WidgetDataSource, 'now' | 'rawMeasurementValues' | 'bucketMeasurements'>;
type Mode = 'raw' | 'daily';

interface DistributionFeedProps {
  widget: WidgetInstance;
  hub: DistributionSource;
  mode: Mode;
}

type Read = { hub: DistributionSource; key: string; view: DistributionView };
const REFRESH_MS = 60_000;

export function DistributionWidget({ widget, source, mode }: WidgetProps & { source?: DistributionSource; mode?: Mode }) {
  return source && mode
    ? <DistributionFeed widget={widget} hub={source} mode={mode} />
    : <DistributionFrame widget={widget} status="unsupported" />;
}

function DistributionFeed({ widget, hub, mode }: DistributionFeedProps) {
  const range = useWidgetTimeRange();
  const datasource = widget.datasource;
  const deviceToken = datasource?.kind === 'device' ? datasource.deviceToken : undefined;
  const soleName = datasource?.measurements.length === 1 ? datasource.measurements[0] : undefined;
  const measurement = optString(widget.options, 'measurement')?.trim() || soleName;
  const spanSeconds = range?.spanSeconds ?? DEFAULT_TIME_RANGE_SECONDS;
  const pausedAt = range?.absolute?.toMs ?? (range?.paused ? range.pausedAt : undefined);
  const fromMs = range?.absolute?.fromMs;
  const span = fromMs !== undefined && pausedAt !== undefined ? (pausedAt - fromMs) / 1000 : spanSeconds;
  const inRange = span > 0 && span <= MAX_ABSOLUTE_SPAN_SECONDS;
  const supported = mode === 'raw' ? !!hub.rawMeasurementValues : !!hub.bucketMeasurements;
  const key = JSON.stringify([mode, deviceToken, measurement, span, fromMs, pausedAt]);
  const [read, setRead] = useState<Read>();

  useEffect(() => {
    if (!deviceToken || !measurement || !inRange || !supported) return;
    const name = measurement;
    const device = { kind: 'device' as const, deviceToken, measurements: [name] };
    let active = true;
    let pending = false;
    async function refresh() {
      if (pending) return;
      pending = true;
      try {
        const bounds = rangeWindow({ spanSeconds: span, paused: false }, pausedAt ?? hub.now?.() ?? Date.now());
        let view: DistributionView;
        if (mode === 'raw') {
          const { values, truncated } = await hub.rawMeasurementValues!(device.deviceToken, name, bounds);
          if (typeof truncated !== 'boolean' || values.length > RAW_MEASUREMENT_ROW_LIMIT || values.some((value) => !Number.isFinite(value))) {
            throw new Error('Invalid raw measurement values');
          }
          view = { status: 'histogram', measurement: name, bins: histogramBins(values), truncated };
        } else {
          const buckets = await hub.bucketMeasurements!(
            device,
            { ...bounds, intervalSeconds: DAY_SECONDS },
          );
          view = { status: 'calendar', measurement: name, days: calendarDays(bounds, name, buckets) };
        }
        if (active) setRead({ hub, key, view });
      } catch (error) {
        if (active) setRead({ hub, key, view: { status: isForbiddenError(error) ? 'forbidden' : 'failed' } });
      } finally {
        pending = false;
      }
    }

    void refresh();
    if (pausedAt !== undefined) return () => { active = false; };
    const visibleRefresh = () => { if (!document.hidden) void refresh(); };
    const timer = setInterval(visibleRefresh, REFRESH_MS);
    document.addEventListener('visibilitychange', visibleRefresh);
    return () => {
      active = false;
      clearInterval(timer);
      document.removeEventListener('visibilitychange', visibleRefresh);
    };
  }, [deviceToken, hub, inRange, key, measurement, mode, pausedAt, span, supported]);

  let view: DistributionView;
  if (!deviceToken) view = { status: 'chooseDevice' };
  else if (!measurement) view = { status: 'chooseMeasurement' };
  else if (!inRange) view = { status: 'rangeTooLarge' };
  else if (!supported) view = { status: 'unsupported' };
  else if (read?.hub === hub && read.key === key) view = read.view;
  else view = { status: 'loading' };

  if (view.status === 'histogram') return <Histogram widget={widget} view={view} />;
  if (view.status === 'calendar') return <CalendarHeatmap widget={widget} view={view} />;
  return <DistributionFrame widget={widget} status={view.status} />;
}
