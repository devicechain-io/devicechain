// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the building widget reads, always for the person looking at the board. Everything is held inside
// one mounted board for one viewer: useViewer() numbers them, and the widget remounts on a new number, so
// nothing read for one viewer is there when the next one signs in.
import { isForbiddenError } from '@devicechain/client';
import type { AlarmRow, BuildingRead, MeasurementSample, WidgetDataSource } from '@devicechain/dashboards';
import { useWidgetTimeRange } from '@devicechain/widget-sdk';
import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react';

import type { FloorSelection } from './building/floor-selection';
import { alarmsByFloor, deviceState, devicesToRead, rank, type DeviceState, type placementsOf } from './building/room-view';
import { REFRESH_MS, useDeviceReadings, useVisible } from './building/use-readings';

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

/** A read without an answer by then has failed. */
export const BUILDING_DEADLINE_MS = 30_000;

/**
 * Read now, and again a minute after each read has ended: one at a time, and one asked for by hand joins the
 * one that runs. Nothing is read while the page is hidden, and nothing by itself while the board is paused
 * and holds an answer; the return from either reads once. A failure is an answer too: rooms that may be
 * revoked do not stay.
 */
export function useBuilding(hub: WidgetDataSource, token: string, paused: boolean): BuildingState {
  const [state, setState] = useState<BuildingState>({ status: 'loading' });
  const gate = useRef({ paused, changed: () => {} });
  useEffect(() => {
    gate.current.paused = paused;
    gate.current.changed();
  }, [paused]);
  useEffect(() => {
    const board = gate.current;
    let running: AbortController | undefined;
    let timer: number | undefined;
    let answered = false;
    const due = () => !document.hidden && !(board.paused && answered);
    const read = () => {
      if (running || document.hidden) return;
      window.clearTimeout(timer);
      const mine = running = new AbortController();
      const ended = (next: BuildingState, outcome: 'ready' | 'unavailable' | 'failed') => {
        if (running !== mine) return;
        running = undefined;
        window.clearTimeout(limit);
        answered = outcome !== 'failed';
        setState(next);
        feed?.settle(outcome);
        if (due()) timer = window.setTimeout(read, REFRESH_MS);
      };
      const failed = () => ended({ status: 'failed' }, 'failed');
      const limit = window.setTimeout(() => { failed(); mine.abort(); }, BUILDING_DEADLINE_MS);
      mine.signal.addEventListener('abort', () => window.clearTimeout(limit));
      hub.readBuilding!(token, { signal: mine.signal }).then((answer) => ended(answer, answer.status === 'ready' ? 'ready' : 'unavailable'), failed);
    };
    const stop = () => {
      window.clearTimeout(timer);
      const stopped = running;
      running = undefined;
      stopped?.abort();
    };
    const changed = () => (due() ? read() : stop());
    const feed = hub.boardRefresh?.watch(read);
    board.changed = changed;
    document.addEventListener('visibilitychange', changed);
    changed();
    return () => {
      board.changed = () => {};
      document.removeEventListener('visibilitychange', changed);
      stop();
      feed?.dispose();
    };
  }, [hub, token]);
  return state;
}

type Alarms = { of: ReadonlyMap<string, AlarmRow[]>; complete: boolean } | 'forbidden' | 'failed' | null;

const settledAlarms = (alarms: Alarms) => alarms !== null && alarms !== 'failed';

/** Followed while the page is in view. A paused board follows them until it has an answer to hold. */
function useAlarms(hub: WidgetDataSource, paused: boolean): Alarms {
  const [alarms, setAlarms] = useState<Alarms>(null);
  const follow = useVisible() && !(paused && settledAlarms(alarms));
  useEffect(() => (follow ? hub.subscribeAlarms({ state: 'ACTIVE', pageSize: ALARMS }, {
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
  }) : undefined), [hub, follow]);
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
  /** This one is not read: there are too many devices to read them all, or readings may not be read. */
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
  const alarms = useAlarms(hub, paused);
  // A reading from before an alarm is read again.
  const marks = useMemo(() => (alarms !== null && typeof alarms === 'object'
    ? new Map([...alarms.of].map(([device, rows]) => [device, rows.map((row) => `${row.token} ${row.severity}`).sort().join()])) : undefined), [alarms]);
  const readings = useDeviceReadings(tokens, read, owned, paused, marks);

  // Since when everything shown is held. Not told when some of it was read later than the rest.
  const whole = settledAlarms(alarms) && (!mayRead || tokens.every((device) => Array.isArray(readings.get(device))));
  const [held, setHeld] = useState<{ since: number | null } | null>(null);
  useEffect(() => {
    setHeld((was) => {
      if (!paused) return null;
      if (!was) return whole ? { since: hub.now?.() ?? Date.now() } : null;
      return whole || was.since === null ? was : { since: null };
    });
  }, [paused, whole, hub]);

  const key = tokens.join('\n');
  const devices = useMemo<RoomDevice[]>(() => {
    const reads = new Set(key.split('\n'));
    const of = alarms !== null && typeof alarms === 'object' ? alarms.of : undefined;
    return placements.map(({ deviceToken: token, floorKey, roomKey, point }) => ({
      token, name: names.get(token) ?? token, floor: floorKey, room: roomKey, point,
      readings: readings.get(token), unread: !mayRead || !reads.has(token), alarms: of?.get(token) ?? [],
      state: deviceState(of?.get(token), readings.get(token)),
    }));
  }, [placements, key, names, readings, alarms, mayRead]);
  return { devices, alarmsOn: alarmsByFloor(devices), mayRead, alarms, crowded, crowdedFloor, heldSince: held?.since ?? null };
}
