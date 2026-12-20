// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import {
  broadcastAlarmPriority, broadcastAlarmScopes, broadcastFrame, createBroadcastDirector,
  parseDashboardDefinition, serializeDefinition, type AlarmRow, type BroadcastEvent, type BroadcastShow,
} from './index';

const show: BroadcastShow = {
  site: 'North Plant',
  scenes: [
    { title: 'Station overview', durationSeconds: 10, transition: 'push' },
    { title: 'Water pressure', widgetIds: ['pressure'], durationSeconds: 5, transition: 'reveal' },
  ],
  alarm: { minimumSeverity: 'MAJOR', holdSeconds: 4 },
};
const rawBoard = {
  schemaVersion: 3,
  title: 'Hydraulics',
  widgets: [{
    id: 'pressure', type: 'stat-card',
    layout: { base: { mode: 'grid', col: 1, row: 0, cols: 3, rows: 2 } },
    datasource: { kind: 'slot', slot: 'pump', measurements: ['pressure'] },
    options: { unit: 'bar' },
  }],
};

describe('stored broadcast settings', () => {
  it('round-trips as an additive field and preserves the old viewer’s board shape', () => {
    const legacy = parseDashboardDefinition(rawBoard);
    const authoring = parseDashboardDefinition({ ...rawBoard, broadcast: show });
    const { broadcast, ...storedLegacyFields } = JSON.parse(serializeDefinition(authoring));
    expect(broadcast).toEqual(show);
    expect(storedLegacyFields).toEqual(JSON.parse(serializeDefinition(legacy)));
    expect(parseDashboardDefinition(storedLegacyFields)).toEqual(legacy);
    expect(parseDashboardDefinition(JSON.parse(serializeDefinition(authoring)))).toEqual(authoring);
    expect(legacy).not.toHaveProperty('broadcast');
  });

  it('opens an ordinary board for invalid or empty scene lists', () => {
    for (const broadcast of [{ scenes: [] }, { scenes: [{ ...show.scenes[0], durationSeconds: 0 }] },
      { scenes: [{ ...show.scenes[0], transition: 'wipe-all' }] }, { scenes: [{ ...show.scenes[1], widgetIds: [] }] }]) {
      expect(parseDashboardDefinition({ ...rawBoard, broadcast })).toEqual(parseDashboardDefinition(rawBoard));
    }
  });

  it('keeps the whole board as authored and enlarges only selected widgets', () => {
    const board = parseDashboardDefinition(rawBoard);
    expect(broadcastFrame(board, show.scenes[0])).toBe(board);
    const frame = broadcastFrame(board, show.scenes[1]);
    expect(frame.widgets[0].layout.base).toEqual({ mode: 'grid', col: 0, row: 0, cols: 4, rows: 3 });
    expect(board.widgets[0].layout.base).toEqual(rawBoard.widgets[0].layout.base);
    expect(broadcastFrame(board, { ...show.scenes[1], widgetIds: ['deleted'] }).widgets).toEqual([]);
  });

  it('watches only settled bindings and ranks the focused matching scene above the full board', () => {
    const board = parseDashboardDefinition(rawBoard);
    expect(broadcastAlarmScopes(board, show, {})).toEqual([]);
    const [scope] = broadcastAlarmScopes(board, show, { pump: { kind: 'device', deviceToken: 'pump-1' } });
    expect(scope.datasource).toMatchObject({ kind: 'device', deviceToken: 'pump-1' });
    expect(scope.frames.map((frame) => frame.scene)).toEqual([0, 1]);
    const sample = alarm('pump-alert', START + 1);
    expect(broadcastAlarmPriority(sample, 1, true, ['pressure']))
      .toBeGreaterThan(broadcastAlarmPriority(sample, 4, true, ['pressure']));
    expect(broadcastAlarmPriority(sample, undefined, true, []))
      .toBeGreaterThan(broadcastAlarmPriority(sample, 1, false, ['pressure']));
  });
});

const START = Date.UTC(2026, 5, 9);
function alarm(token: string, raised: number, patch: Partial<AlarmRow> = {}) {
  return {
    scene: 1,
    row: {
      token, originatorType: 'device', originatorToken: 'pump-1', alarmKey: 'high-pressure',
      metricKey: 'pressure', state: 'ACTIVE', severity: 'MAJOR', acknowledged: false,
      raisedTime: new Date(raised).toISOString(), clearedTime: null, acknowledgedTime: null,
      acknowledgedBy: null, lastValue: 4.82, ...patch,
    },
  };
}

function rehearsal(program = show) {
  let now = START;
  const director = createBroadcastDirector(program, () => now);
  let state = director.start();
  return (seconds: number, event: BroadcastEvent = { type: 'tick' }) => {
    now = START + seconds * 1000;
    state = director.reduce(state, event);
    return state;
  };
}

describe('broadcast director with an injected clock', () => {
  it('loops on deadline and crosses weeks of sleep without walking each missed scene', () => {
    const play = rehearsal();
    expect(play(9.999).scene).toBe(0);
    expect(play(10).scene).toBe(1);
    expect(play(15).scene).toBe(0);
    const weeks = 15 * 100_000;
    expect(play(weeks + 11)).toMatchObject({ scene: 1, deadline: START + (weeks + 15) * 1000 });
  });

  it('pauses with time remaining and wraps in both manual directions', () => {
    const play = rehearsal();
    expect(play(3, { type: 'pause' })).toMatchObject({ paused: true, remaining: 7000 });
    expect(play(100, { type: 'pause' })).toMatchObject({ scene: 0, paused: false, deadline: START + 107_000 });
    expect(play(101, { type: 'previous' }).scene).toBe(1);
    expect(play(102, { type: 'next' }).scene).toBe(0);
  });

  it('takes new qualifying alarms immediately and resumes the exact remainder once per occurrence', () => {
    const play = rehearsal();
    const active = alarm('new', START + 2000);
    const snapshot = { type: 'alarms', alarms: [alarm('old', START - 1000),
      alarm('low', START + 2000, { severity: 'MINOR' }),
      alarm('area', START + 2000, { originatorType: 'area' }), active] } as const;
    expect(play(2, snapshot)).toMatchObject({ scene: 0, remaining: 8000, cut: {
      row: { token: 'new', lastValue: 4.82 }, scene: 1, until: START + 6000,
    } });
    expect(play(5, snapshot).cut?.until).toBe(START + 6000);
    expect(play(6, snapshot)).toMatchObject({ cut: null, scene: 0, deadline: START + 14_000 });
    expect(play(14, snapshot)).toMatchObject({ cut: null, scene: 1, queue: [] });
    expect(play(15, { type: 'alarms', alarms: [alarm('new', START + 15_000)] }).cut?.row.token).toBe('new');
  });

  it('drops a cleared or unavailable current alarm immediately and never promotes a cleared queue entry', () => {
    const play = rehearsal();
    const a = alarm('a', START + 1000);
    const b = alarm('b', START + 2000, { severity: 'CRITICAL' });
    const c = alarm('c', START + 3000);
    expect(play(1, { type: 'alarms', alarms: [a] }).cut?.row.token).toBe('a');
    expect(play(3, { type: 'alarms', alarms: [a, b, c] }).queue.map(({ row }) => row.token)).toEqual(['b', 'c']);
    expect(play(4, { type: 'alarms', alarms: [a, { ...a, row: { ...a.row, state: 'CLEARED' } }, c] }).cut?.row.token).toBe('c');
    expect(play(4.1, { type: 'alarms', alarms: [] })).toMatchObject({ cut: null, queue: [] });
    expect(play(4.2, { type: 'alarms', alarms: [a, b, c] }).cut).toBeNull();
    const later = alarm('already-cleared', START + 5000);
    expect(play(5, { type: 'alarms', alarms: [{ ...later, row: { ...later.row, state: 'CLEARED' } }] }).cut).toBeNull();
    expect(play(6, { type: 'alarms', alarms: [later] }).cut).toBeNull();
  });

  it('bounds the waiting queue, counts overflow and never replays it', () => {
    const play = rehearsal();
    const alarms = Array.from({ length: 9 }, (_, i) => alarm(String(i), START + 1000 + i));
    expect(play(2, { type: 'alarms', alarms })).toMatchObject({ cut: { row: { token: '0' } } });
    expect(play(2.1).queue).toHaveLength(4);
    expect(play(2.1).overflow).toHaveLength(4);
    expect(play(2.2, { type: 'alarms', alarms: alarms.slice(0, -1) }).overflow).toHaveLength(3);
    for (const second of [6, 10, 14, 18, 22]) play(second, { type: 'alarms', alarms });
    expect(play(23, { type: 'alarms', alarms })).toMatchObject({ cut: null, queue: [], overflow: [] });
  });

  it('keeps read history bounded and refuses evicted old rows when they return', () => {
    const play = rehearsal();
    const alarms = Array.from({ length: 300 }, (_, i) => alarm(String(i), START + 1000 + i));
    expect(play(2, { type: 'alarms', alarms }).seen).toHaveLength(256);
    expect(play(3, { type: 'alarms', alarms: [] }).cut).toBeNull();
    expect(play(4, { type: 'alarms', alarms }).cut).toBeNull();
    expect(play(900, { type: 'alarms', alarms }).seen).toHaveLength(0);
  });

  it('holds the presenter’s manual pause through alarm cuts', () => {
    const play = rehearsal();
    expect(play(2, { type: 'pause' }).remaining).toBe(8000);
    const alarms = [alarm('once', START + 3000)];
    expect(play(3, { type: 'alarms', alarms }).cut).not.toBeNull();
    expect(play(7)).toMatchObject({ paused: true, scene: 0, cut: null, remaining: 8000 });
    expect(play(20, { type: 'pause' }).deadline).toBe(START + 28_000);
  });

  it('ignores disabled cut-ins, unknown severity and records without a confirmed raise', () => {
    expect(rehearsal({ ...show, alarm: undefined })(1, { type: 'alarms', alarms: [alarm('off', START + 1000)] }).cut).toBeNull();
    const play = rehearsal();
    expect(play(4, { type: 'alarms', alarms: [
      alarm('invalid-time', START + 1000, { raisedTime: null }),
      alarm('invalid-level', START + 2000, { severity: 'UNSET' }),
      alarm('already-cleared', START + 3000, { clearedTime: new Date(START + 4000).toISOString() }),
    ] })).toMatchObject({ cut: null, queue: [] });
  });
});
