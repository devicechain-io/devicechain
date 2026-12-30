// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the building widget reads, always for the person looking at the board. Everything is held inside
// one mounted board for one viewer: useViewer() numbers them, and the widget remounts on a new number, so
// nothing read for one viewer is there when the next one signs in.
import { isForbiddenError } from '@devicechain/client';
import type { AlarmRow, BuildingRead, MeasurementSample, WidgetDataSource } from '@devicechain/dashboards';
import { useWidgetTimeRange } from '@devicechain/widget-sdk';
import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from 'react';

import type { FloorSelection } from './building/floor-selection';
import { alarmsByFloor, deviceState, devicesToRead, rank, type DeviceState, type placementsOf } from './building/room-view';
import { REFRESH_MS, useDeviceReadings } from './building/use-readings';
import { useHeld } from './use-held';

/** Enough for a fleet: a device past these may have an alarm that is not shown, which the widget says. */
const ALARMS = 1000;

const none = () => () => {};
const zero = () => 0;
let viewers = 0;

/** A number for this source, this sign-in and this building. It changes with any of them. */
export function useViewer(hub: WidgetDataSource | undefined, token: string | undefined): number {
  const read = hub?.fleetSession?.getSnapshot ?? zero;
  const generation = useSyncExternalStore(hub?.fleetSession?.subscribe ?? none, read, read);
  // eslint-disable-next-line react-hooks/exhaustive-deps -- the inputs are the identity
  return useMemo(() => ++viewers, [hub, generation, token]);
}

export type BuildingState = BuildingRead | { status: 'loading' | 'failed' };

/** Read now and every minute while in view. A failure is an answer too: rooms that may be revoked do not stay. */
export function useBuilding(hub: WidgetDataSource, token: string): BuildingState {
  const [state, setState] = useState<BuildingState>({ status: 'loading' });
  useEffect(() => {
    let turn = 0;
    const read = () => {
      const mine = ++turn;
      hub.readBuilding!(token).then(
        (answer) => {
          if (mine !== turn) return;
          setState(answer);
          feed?.settle(answer.status === 'ready' ? 'ready' : 'unavailable');
        },
        () => {
          if (mine !== turn) return;
          setState({ status: 'failed' });
          feed?.settle('failed');
        },
      );
    };
    const feed = hub.boardRefresh?.watch(read);
    read();
    const timer = window.setInterval(() => { if (!document.hidden) read(); }, REFRESH_MS);
    return () => { turn = -1; window.clearInterval(timer); feed?.dispose(); };
  }, [hub, token]);
  return state;
}

type Alarms = { of: ReadonlyMap<string, AlarmRow[]>; complete: boolean } | 'forbidden' | 'failed' | null;

function useAlarms(hub: WidgetDataSource): Alarms {
  const [alarms, setAlarms] = useState<Alarms>(null);
  useEffect(() => hub.subscribeAlarms({ state: 'ACTIVE', pageSize: ALARMS }, {
    next: ({ alarms: rows, total }) => {
      const of = new Map<string, AlarmRow[]>();
      for (const row of rows) {
        const device = row.originatorType === 'device' && row.originatorToken;
        if (device) of.set(device, [...(of.get(device) ?? []), row]);
      }
      for (const all of of.values()) all.sort((a, b) => rank(a.severity) - rank(b.severity));
      setAlarms({ of, complete: total <= rows.length });
    },
    error: (err) => setAlarms(isForbiddenError(err) ? 'forbidden' : 'failed'),
  }), [hub]);
  return alarms;
}

export interface RoomDevice {
  token: string;
  name: string;
  floor: string;
  room: string;
  /** Null when this viewer may not see it. Never drawn then. */
  point: { x: number; y: number } | null;
  readings: MeasurementSample[] | 'failed' | undefined;
  /** There are too many devices to read them all, and this one is not read now. */
  unread: boolean;
  /** The most urgent first. */
  alarms: AlarmRow[];
  state: DeviceState;
}

/** The devices with what they report. A paused board keeps the readings and alarms it shows. */
export function useRoomDevices(hub: WidgetDataSource, placements: ReturnType<typeof placementsOf>, names: ReadonlyMap<string, string>, chosen: FloorSelection, several: boolean) {
  const paused = useWidgetTimeRange()?.paused === true;
  const [refused, setRefused] = useState(false);
  const { tokens, crowded, crowdedFloor } = devicesToRead(placements, chosen, several);
  const mayRead = !refused && hub.latestMeasurements !== undefined;
  const read = useMemo(() => (mayRead ? async (device: string) => {
    try {
      return [...await hub.latestMeasurements!(device, [])].sort((a, b) => a.name.localeCompare(b.name));
    } catch (err) {
      if (isForbiddenError(err)) setRefused(true);
      throw err;
    }
  } : null), [hub, mayRead]);
  const generation = hub.fleetSession?.getSnapshot;
  const [started] = useState(() => generation?.());
  const owned = useCallback(() => generation?.() === started, [generation, started]);
  const readings = useHeld(useDeviceReadings(tokens, read, owned), paused, (now) => now.size > 0);
  const alarms = useHeld(useAlarms(hub), paused, (now) => now !== null);

  const key = tokens.join('\n');
  const devices = useMemo<RoomDevice[]>(() => {
    const reads = new Set(key.split('\n'));
    const of = alarms !== null && typeof alarms === 'object' ? alarms.of : undefined;
    return placements.map(({ deviceToken: token, floorKey, roomKey, point }) => ({
      token, name: names.get(token) ?? token, floor: floorKey, room: roomKey, point,
      readings: readings.get(token), unread: !reads.has(token), alarms: of?.get(token) ?? [],
      state: deviceState(of?.get(token), readings.get(token)),
    }));
  }, [placements, key, names, readings, alarms]);
  return { devices, alarmsOn: alarmsByFloor(devices), mayRead, alarms, crowded, crowdedFloor };
}
