// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { DEFAULT_TIME_RANGE_SECONDS, type MeasurementSample, type WidgetDataSource } from '@devicechain/dashboards';
import { css, fontVar, formatDateTime, useMeasurementStream, useWidgetTimeZone } from '@devicechain/widget-sdk';
import { createContext, useContext, useRef, useState, type ReactNode } from 'react';

import { commandReviewStrings } from './command-review-strings';
import { newestActual, useExactSeed } from './reading-feeds';

const ActualState = createContext<{ measurement: string; sample?: MeasurementSample } | undefined>(undefined);

export function CommandActualStateFeed({ hub, deviceToken, measurement, children }: {
  hub: WidgetDataSource;
  deviceToken: string | undefined;
  measurement: string;
  children: ReactNode;
}) {
  const [reconnects, setReconnects] = useState(0);
  const names = [measurement];
  const live = useMeasurementStream(
    hub, deviceToken ? { kind: 'device', deviceToken, measurements: names } : undefined, {
      window: 1, onReconnect: () => setReconnects((n) => n + 1),
    },
  );
  const seed = useExactSeed(hub, deviceToken, names, DEFAULT_TIME_RANGE_SECONDS, undefined, reconnects);
  // The stream's `latest` is the last reading to ARRIVE, not the last one OBSERVED: a delayed
  // reading that lands after a newer one replaces it there. So the newest reading this feed has
  // seen is kept here, per device and measurement, and every new candidate is compared against
  // it by observation time. Taking the newest is idempotent, so a repeated render changes nothing.
  const scope = JSON.stringify([deviceToken ?? null, measurement]);
  const seen = useRef<{ scope: string; sample?: MeasurementSample }>({ scope });
  if (seen.current.scope !== scope) seen.current = { scope };
  const readings = [
    ...(seed?.status === 'ready' ? seed.samples : []),
    ...Object.values(live.latest),
    ...(seen.current.sample ? [seen.current.sample] : []),
  ].filter((reading) => reading.deviceToken === deviceToken && reading.name === measurement);
  const newest = Object.values(newestActual(undefined, readings))[0];
  if (newest) seen.current.sample = newest;
  const sample = live.error || !deviceToken ? undefined : newest;
  return <ActualState.Provider value={{ measurement, sample }}>{children}</ActualState.Provider>;
}

export function CommandActualState() {
  const bound = useContext(ActualState);
  const zone = useWidgetTimeZone();
  if (!bound) return null;

  const strings = commandReviewStrings();
  const sample = bound.sample;
  const value = sample?.value ?? sample?.textValue;
  const observed = sample?.occurredTime;
  return (
    <div style={{ fontSize: fontVar('xs'), color: css('muted-foreground'), overflowWrap: 'anywhere' }}>
      <strong>{strings.actual} ({bound.measurement})</strong>{' · '}
      {value == null || !observed ? strings.unavailable : (
        <>{value} · {strings.observed} <time dateTime={observed}>{formatDateTime(observed, zone)}</time></>
      )}
    </div>
  );
}
