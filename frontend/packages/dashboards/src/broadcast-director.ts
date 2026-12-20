// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { BROADCAST_MAX_WIDGETS, BROADCAST_SEVERITIES, type BroadcastShow } from './broadcast';
import type { AlarmRow } from './types';

export const BROADCAST_ALARM_QUEUE = 4;
const MAX_SEEN = 256;
const MAX_ALARM_AGE_MS = 10 * 60_000;

export interface BroadcastAlarm {
  row: AlarmRow;
  scene: number;
}

interface Cue extends BroadcastAlarm {
  id: string;
  raised: number;
}

export interface BroadcastState {
  scene: number;
  deadline: number;
  remaining: number;
  paused: boolean;
  cut: (Cue & { until: number }) | null;
  queue: readonly Cue[];
  overflow: readonly string[];
  seen: readonly { id: string; raised: number }[];
  cutoff: number;
}

export type BroadcastEvent =
  | { type: 'tick' | 'pause' | 'next' | 'previous' }
  | { type: 'alarms'; alarms: readonly BroadcastAlarm[] };

/** Every transition depends only on configuration, the supplied state, event and clock. */
export function createBroadcastDirector(show: BroadcastShow, clock: () => number) {
  const durations = show.scenes.map((scene) => scene.durationSeconds * 1000);
  const cycleDuration = durations.reduce((sum, duration) => sum + duration, 0);
  const minimum = show.alarm ? BROADCAST_SEVERITIES.indexOf(show.alarm.minimumSeverity) : Infinity;
  const hold = (show.alarm?.holdSeconds ?? 0) * 1000;

  function start(): BroadcastState {
    const now = clock();
    return {
      scene: 0, deadline: now + durations[0], remaining: durations[0], paused: false,
      cut: null, queue: [], overflow: [], seen: [], cutoff: now - 1,
    };
  }

  function finishCut(state: BroadcastState, now: number): BroadcastState {
    const [next, ...queue] = state.queue;
    return next
      ? { ...state, cut: { ...next, until: now + hold }, queue }
      : { ...state, cut: null, deadline: now + state.remaining, overflow: [] };
  }

  function advance(state: BroadcastState, now: number): BroadcastState {
    if (state.cut) return now >= state.cut.until ? finishCut(state, now) : state;
    if (state.paused || now < state.deadline) return state;
    const elapsed = (now - state.deadline) % cycleDuration;
    let deadline = now - elapsed;
    let scene = state.scene;
    do {
      scene = (scene + 1) % durations.length;
      deadline += durations[scene];
    } while (deadline <= now);
    return { ...state, scene, deadline, remaining: durations[scene] };
  }

  function reconcile(state: BroadcastState, alarms: readonly BroadcastAlarm[], now: number): BroadcastState {
    const eligible = new Map<string, Cue>();
    // An explicit clear beats any overlapping source's still-active copy.
    const cleared = new Map(alarms.filter(({ row }) => row.state === 'CLEARED' || !!row.clearedTime)
      .map(({ row }) => [occurrence(row), Date.parse(row.raisedTime ?? '')]));
    for (const alarm of alarms) {
      const { row, scene } = alarm;
      if (row.state !== 'ACTIVE' || row.clearedTime || row.originatorType !== 'device' || !row.originatorToken ||
          severity(row) < minimum || durations[scene] === undefined) continue;
      const id = occurrence(row);
      const raised = Date.parse(row.raisedTime ?? '');
      if (Number.isFinite(raised) && !cleared.has(id)) eligible.set(id, { ...alarm, id, raised });
    }
    let cutoff = Math.max(state.cutoff, now - MAX_ALARM_AGE_MS);
    const seen = state.seen.filter(({ raised }) => raised > cutoff);
    const seenIds = new Set(seen.map(({ id }) => id));
    for (const [id, raised] of cleared) {
      if (raised > cutoff && !seenIds.has(id)) seen.push({ id, raised });
    }
    const queue = state.queue.flatMap(({ id }) => eligible.get(id) ?? []);
    const overflow = state.overflow.filter((id) => eligible.has(id));
    const arrivals = [...eligible.values()].filter(({ id, raised }) => raised > cutoff && !seenIds.has(id));
    arrivals.sort((a, b) => severity(b.row) - severity(a.row) || a.raised - b.raised);
    for (const cue of arrivals) {
      seen.push({ id: cue.id, raised: cue.raised });
      if (queue.length < BROADCAST_ALARM_QUEUE + Number(!state.cut)) queue.push(cue);
      else if (overflow.length < MAX_SEEN) overflow.push(cue.id);
    }
    seen.sort((a, b) => a.raised - b.raised);
    if (seen.length > MAX_SEEN) cutoff = seen[seen.length - MAX_SEEN - 1].raised;
    const updated = { ...state, queue, overflow, seen: seen.filter(({ raised }) => raised > cutoff), cutoff };
    if (state.cut) {
      const cut = eligible.get(state.cut.id);
      return cut && now < state.cut.until
        ? { ...updated, cut: { ...cut, until: state.cut.until } }
        : finishCut(updated, now);
    }
    if (queue.length === 0) return updated;
    return finishCut({ ...updated, remaining: state.paused ? state.remaining : state.deadline - now }, now);
  }

  function reduce(previous: BroadcastState, event: BroadcastEvent): BroadcastState {
    const now = clock();
    if (event.type === 'alarms' && previous.cut) return reconcile(previous, event.alarms, now);
    const state = advance(previous, now);
    switch (event.type) {
      case 'tick': return state;
      case 'alarms': return reconcile(state, event.alarms, now);
      case 'pause':
        if (state.paused) return { ...state, paused: false, deadline: now + state.remaining };
        return { ...state, paused: true, remaining: state.cut ? state.remaining : state.deadline - now };
      case 'next':
      case 'previous': {
        const step = event.type === 'next' ? 1 : -1;
        const scene = (state.scene + step + durations.length) % durations.length;
        return { ...state, scene, deadline: now + durations[scene], remaining: durations[scene] };
      }
    }
  }

  return { start, reduce };
}

function severity(row: AlarmRow): number {
  return BROADCAST_SEVERITIES.findIndex((level) => level === row.severity);
}

export function broadcastAlarmPriority(alarm: BroadcastAlarm, focusSize: number | undefined, exactDevice: boolean, measurements: readonly string[]): number {
  const focus = focusSize === undefined ? 0 : BROADCAST_MAX_WIDGETS + 1 - focusSize;
  return Number(exactDevice) * 16 + Number(measurements.includes(alarm.row.metricKey)) * 8 + focus;
}

function occurrence(row: AlarmRow): string {
  return JSON.stringify([row.token, row.raisedTime]);
}
