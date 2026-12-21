// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { parseDashboardDefinition, serializeDefinition } from './definition';
import { popDashboardState, pushDashboardState, readStateStack, resolveStateStack, withStateStack } from './dashboard-states';
import { pruneSlots } from './slots';

const layout = { base: { mode: 'grid', row: 0, col: 0, rows: 2, cols: 3 } };
const card = (id: string, slot: string, pushState?: string) => ({
  type: 'latest-card', id, layout, pushState, datasource: { kind: 'slot', slot, measurements: ['temp'] },
});
const raw = {
  schemaVersion: 3,
  canvas: { depth: 'glass', fullPage: true },
  slots: { overview: { type: 'device' }, device: { type: 'device' }, sensor: { type: 'device' } },
  widgets: [card('overview-card', 'overview', 'detail')],
  states: [
    { id: 'detail', name: 'Device detail', deviceSlot: 'device', widgets: [card('detail-card', 'device', 'sensor')] },
    { id: 'sensor', name: 'Sensor detail', deviceSlot: 'sensor', widgets: [card('sensor-card', 'sensor')] },
    { id: 'hidden', name: 'Unlinked', widgets: [] },
  ],
};

describe('dashboard states', () => {
  it('pushes and pops nested layouts and restores their parameter from the URL', () => {
    const board = parseDashboardDefinition(raw);
    const detail = pushDashboardState(board, [], 'detail', 'pump-7')!;
    const sensor = pushDashboardState(board, detail, 'sensor', 'sensor-2')!;
    const query = withStateStack('?dashboard=plant&theme=dark', sensor);
    expect(query.get('theme')).toBe('dark');
    expect(readStateStack(query.toString())).toEqual(sensor);
    expect(resolveStateStack(board, readStateStack(query.toString()))).toMatchObject({
      widgets: [{ id: 'sensor-card' }], names: ['Device detail', 'Sensor detail'],
      device: { slot: 'sensor', token: 'sensor-2' },
    });
    expect(resolveStateStack(board, popDashboardState(sensor))?.device).toEqual({ slot: 'device', token: 'pump-7' });
    expect(resolveStateStack(board, popDashboardState(sensor, 0))?.widgets).toBe(board.widgets);
  });

  it('refuses invalid edges, parameters and excessive URL depth', () => {
    const board = parseDashboardDefinition(raw);
    expect(pushDashboardState(board, [], 'hidden', 'pump-7')).toBeNull();
    expect(pushDashboardState(board, [], 'detail', 'bad token')).toBeNull();
    expect(resolveStateStack(board, readStateStack('?boardState=detail'))).toBeNull();
    expect(readStateStack(Array(13).fill('boardState=detail~pump-7').join('&'))).toBeNull();
    expect(readStateStack('?boardState=detail~pump-7~sensor-2')).toBeNull();
  });

  it('round-trips states, nested widget fields, and the full-page look', () => {
    const board = parseDashboardDefinition({
      ...raw,
      states: [{ ...raw.states[0], futureStateField: 'keep', widgets: [{ ...raw.states[0].widgets[0], futureWidgetField: 'keep' }] }],
    });
    const stored = JSON.parse(serializeDefinition(pruneSlots(board)));
    expect(stored.canvas).toMatchObject({ fullPage: true, depth: 'glass' });
    expect(stored.states[0]).toMatchObject({
      id: 'detail', deviceSlot: 'device', futureStateField: 'keep',
      widgets: [{ id: 'detail-card', futureWidgetField: 'keep', pushState: 'sensor' }],
    });
    expect(stored.slots.device).toEqual({ type: 'device' });
  });
});

describe('a preserved future setting keeps the slot it names', () => {
  const board = {
    title: 'Plant',
    slots: { picked: { type: 'device' }, future: { type: 'device' }, unused: { type: 'device' } },
    widgets: [{
      id: 'a', type: 'latest-card', futureSetting: { kind: 'slot', slot: 'future' },
      layout: { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 2 } },
      datasource: { kind: 'slot', slot: 'picked', measurements: ['t'] },
    }],
    states: [{ id: 'd', name: 'D', widgets: [], laterSetting: { selectionTarget: 'laterSlot' } }],
  };

  it('survives pruneSlots and a save round trip, while a slot nothing names is pruned', () => {
    const parsed = parseDashboardDefinition({ ...board, slots: { ...board.slots, laterSlot: { type: 'device' } } });
    const pruned = pruneSlots(parsed);
    expect(Object.keys(pruned.slots ?? {}).sort()).toEqual(['future', 'laterSlot', 'picked']);
    const saved = JSON.parse(serializeDefinition(pruned)) as { widgets: Record<string, unknown>[]; states: Record<string, unknown>[] };
    expect(saved.widgets[0].futureSetting).toEqual({ kind: 'slot', slot: 'future' });
    expect(saved.states[0].laterSetting).toEqual({ selectionTarget: 'laterSlot' });
  });
});
