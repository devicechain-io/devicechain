// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  DEFAULT_TIME_RANGE_SECONDS,
  type AlarmSnapshot,
  type DatasourceSelector,
  type DevicePresence,
  type MapEntityLocations,
  type MeasurementSample,
} from '@devicechain/dashboards';
import { isForbiddenError } from '@devicechain/client';
import { useContext, useEffect, useState } from 'react';
import { useWidgetTimeRange } from '@devicechain/widget-sdk';

import { MapDataSourceContext } from '../map-runtime-context';
import { useHeld } from '../use-held';
import { severityRank } from './severity';

export type MapColour = 'measurement' | 'alarmSeverity' | 'presence' | 'none';

interface MarkerSignals {
  readings?: ReadonlyMap<string, ReadonlyMap<string, MeasurementSample>>;
  alarms?: ReadonlyMap<string, string>;
  presence?: ReadonlyMap<string, DevicePresence>;
}

const NO_SIGNALS: MarkerSignals = {};
const UNAVAILABLE_LAYER: MapEntityLocations = { locations: [], status: 'unavailable' };
const FORBIDDEN_LAYER: MapEntityLocations = { locations: [], status: 'forbidden' };

function worstDeviceAlarms(snapshot: AlarmSnapshot): ReadonlyMap<string, string> | undefined {
  // A capped page cannot tell us whether a device has a worse alarm or no alarms.
  if (snapshot.total > snapshot.alarms.length) return undefined;
  const worst = new Map<string, string>();
  for (const alarm of snapshot.alarms) {
    if (alarm.state !== 'ACTIVE' || alarm.originatorType.toUpperCase() !== 'DEVICE' || !alarm.originatorToken) continue;
    const previous = worst.get(alarm.originatorToken);
    if (!previous || severityRank(alarm.severity) < severityRank(previous)) {
      worst.set(alarm.originatorToken, alarm.severity);
    }
  }
  return worst;
}

export function useMarkerSignals(
  datasource: DatasourceSelector | undefined,
  tokens: readonly string[],
  colour: MapColour,
  measurement: string | undefined,
  labelMeasurement: string | undefined,
): MarkerSignals {
  const source = useContext(MapDataSourceContext);
  const range = useWidgetTimeRange();
  const span = range?.spanSeconds ?? DEFAULT_TIME_RANGE_SECONDS;
  const seedAt = range?.paused ? range.pausedAt : undefined;
  const names = [...new Set([colour === 'measurement' ? measurement : undefined, labelMeasurement].filter(
    (name): name is string => Boolean(name),
  ))];
  const key = tokens.length && datasource ? JSON.stringify([datasource, [...tokens].sort(), colour, names, span]) : undefined;
  const [snapshot, setSnapshot] = useState<{ source: typeof source; key: string; signals: MarkerSignals }>();

  useEffect(() => {
    if (!source || !datasource || !key || (colour === 'none' && names.length === 0)) return;
    let live = true;
    let signals: MarkerSignals = {};
    const dispose: Array<() => void> = [];
    const publish = (patch: MarkerSignals) => {
      if (!live) return;
      signals = { ...signals, ...patch };
      setSnapshot({ source, key, signals });
    };
    publish({});

    if (names.length > 0) {
      const visible = new Set(tokens);
      let denied = false;
      const put = (sample: MeasurementSample) => {
        if (!live || denied || !visible.has(sample.deviceToken) || !names.includes(sample.name)) return;
        const values = new Map(signals.readings?.get(sample.deviceToken));
        const previous = values.get(sample.name);
        const at = Date.parse(sample.occurredTime ?? '');
        if (!Number.isFinite(at) || (previous && Date.parse(previous.occurredTime ?? '') > at)) return;
        values.set(sample.name, sample);
        publish({ readings: new Map(signals.readings).set(sample.deviceToken, values) });
      };
      const seed = async () => {
        if (!source.readMemberSeeds) return;
        try {
          // Keep fleet history code lazy, including on boards with a plain map.
          const [{ seedWindow }, { memberSeedPlan }] = await Promise.all([import('../fleet-model'), import('../fleet-seed')]);
          if (!live || denied) return;
          const window = seedWindow(span, seedAt ?? source.now?.() ?? Date.now());
          const plan = memberSeedPlan(window, names);
          await source.readMemberSeeds(tokens, {
            async seed(token, read) {
              const result = await plan.seed(token, read);
              // A replay source may supply exact samples separately from this minute-average plan.
              return { ...result, latest: Object.fromEntries(
                Object.entries(result.latest).map(([name, sample]) => [name, { ...sample, bucketSeconds: 60 }]),
              ) };
            },
          }, (_, result) => {
            for (const sample of Object.values(result?.latest ?? {})) put(sample);
          }, () => !live || denied);
        } catch {
          // Live samples can still populate the markers.
        }
      };
      dispose.push(source.subscribeWidget({ ...datasource, measurements: names }, {
        next: put,
        reconnected: () => { denied = false; void seed(); },
        error: (err) => {
          if (isForbiddenError(err)) {
            denied = true;
            publish({ readings: undefined });
          }
        },
      }));
      void seed();
    }
    if (colour === 'alarmSeverity') {
      dispose.push(source.subscribeAlarms({ datasource, state: 'ACTIVE', pageSize: 200 }, {
        next: (alarms) => publish({ alarms: worstDeviceAlarms(alarms) }),
        error: () => publish({ alarms: undefined }),
      }));
    }
    if (colour === 'presence' && source.subscribePresence) {
      dispose.push(source.subscribePresence(datasource, {
        roster: () => {},
        next: (states) => publish({ presence: new Map(states.map((state) => [state.deviceToken, state])) }),
        forbidden: () => publish({ presence: undefined }),
        error: () => publish({ presence: undefined }),
      }));
    }
    return () => {
      live = false;
      for (const unsubscribe of dispose) unsubscribe();
    };
    // key covers the selector, tokens, mode, measurement names and span by value.
  }, [source, key, seedAt]);

  const current = snapshot?.source === source && snapshot?.key === key ? snapshot?.signals ?? NO_SIGNALS : NO_SIGNALS;
  // A paused board holds each populated signal while a refusal clears it immediately.
  const readings = useHeld(current.readings, range?.paused === true, (value) => value !== undefined);
  const alarms = useHeld(current.alarms, range?.paused === true, (value) => value !== undefined);
  const presence = useHeld(current.presence, range?.paused === true, (value) => value !== undefined);
  return { readings, alarms, presence };
}

export function useMapEntityLocations(enabled: boolean): MapEntityLocations | undefined {
  const source = useContext(MapDataSourceContext);
  const [snapshot, setSnapshot] = useState<{ source: typeof source; layer: MapEntityLocations }>();
  useEffect(() => {
    if (!enabled || !source?.readMapEntityLocations) return;
    setSnapshot(undefined);
    let live = true;
    let poll: ReturnType<typeof setTimeout>;
    const read = async () => {
      let layer: MapEntityLocations;
      try {
        layer = await source.readMapEntityLocations!();
      } catch (err) {
        layer = isForbiddenError(err) ? FORBIDDEN_LAYER : UNAVAILABLE_LAYER;
      }
      if (!live) return;
      setSnapshot({ source, layer });
      poll = setTimeout(() => void read(), 60_000);
    };
    void read();
    return () => {
      live = false;
      clearTimeout(poll);
    };
  }, [source, enabled]);

  if (!enabled) return undefined;
  if (!source?.readMapEntityLocations) return UNAVAILABLE_LAYER;
  return snapshot?.source === source ? snapshot.layer : undefined;
}
