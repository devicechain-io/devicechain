// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Detail states across a rolling upgrade. A browser tab still running v1.18 shares the store with
// the new release. Its parser rebuilds the board from the fields it knows (v1.18.0
// packages/dashboards/src/definition.ts: parseDashboardDefinition refuses a schemaVersion above
// 3 other than 4 with code 'schemaTooNew', and otherwise drops `states`, `pushState` and
// `canvas.fullPage`), and its editor saves the result. So a board carrying them travels in a
// format of its own, which v1.18 refuses whole, exactly as it does for a palette.

import { describe, expect, it } from 'vitest';

import { parseDashboardDefinition, serializeDefinition } from './definition';
import { setCanvasPalette } from './editor-model';
import { CURRENT_SCHEMA_VERSION, PALETTE_SCHEMA_VERSION, STATES_SCHEMA_VERSION } from './types';

const V118_KNOWN_FORMATS = [3, 4];
const V118_WIDGET_FIELDS = ['id', 'type', 'widget', 'layout', 'datasource', 'options', 'frame'] as const;
const V118_CANVAS_FIELDS = ['grid', 'sizing', 'breakpoints', 'frame', 'density', 'palette', 'depth', 'background'] as const;

class V118SchemaTooNew extends Error {
  readonly code = 'schemaTooNew';
}

// The v1.18 load/edit/save path reduced to what decides the outcome.
const v118 = {
  editAndSave(text: string): string {
    const raw = JSON.parse(text) as Record<string, unknown>;
    const stored = typeof raw.schemaVersion === 'number' ? raw.schemaVersion : 3;
    if (stored > 3 && !V118_KNOWN_FORMATS.includes(stored)) throw new V118SchemaTooNew(`schemaVersion ${stored} is too new`);
    const rec = (raw.canvas ?? {}) as Record<string, unknown>;
    const canvas: Record<string, unknown> = {};
    for (const key of V118_CANVAS_FIELDS) if (rec[key] !== undefined) canvas[key] = rec[key];
    const widgets = (raw.widgets as Record<string, unknown>[]).map((w) => {
      const kept: Record<string, unknown> = {};
      for (const key of V118_WIDGET_FIELDS) if (w[key] !== undefined) kept[key] = w[key];
      return kept;
    });
    return JSON.stringify({ schemaVersion: stored, title: `${String(raw.title)} (renamed)`, canvas, widgets });
  },
};

const layout = { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 2 } };
const card = (id: string, extra: object = {}) => ({
  id, type: 'latest-card', layout,
  datasource: { kind: 'slot', slot: 'picked', measurements: ['temperature'] }, ...extra,
});
const slots = { picked: { type: 'device' } };
const read = (text: string) => parseDashboardDefinition(JSON.parse(text));
const stored = (def: unknown) => JSON.parse(serializeDefinition(parseDashboardDefinition(def))) as { schemaVersion: number };

const withStates = {
  title: 'Plant', slots,
  widgets: [card('overview', { pushState: 'detail' })],
  states: [{ id: 'detail', name: 'Detail', deviceSlot: 'picked', widgets: [card('d1')] }],
};

describe('detail states across a rolling upgrade', () => {
  it('writes a board with states, a pushState or full page in the states format, and no other', () => {
    expect(stored(withStates).schemaVersion).toBe(STATES_SCHEMA_VERSION);
    expect(stored({ title: 'p', widgets: [], canvas: { fullPage: true } }).schemaVersion).toBe(STATES_SCHEMA_VERSION);
    expect(stored({ title: 'p', slots, widgets: [card('a', { pushState: 'x' })] }).schemaVersion).toBe(STATES_SCHEMA_VERSION);
    expect(stored({ title: 'p', widgets: [] }).schemaVersion).toBe(CURRENT_SCHEMA_VERSION);
    expect(stored({ title: 'p', widgets: [], canvas: { palette: 'operator' } }).schemaVersion).toBe(PALETTE_SCHEMA_VERSION);
    expect(stored({ title: 'p', widgets: [], states: [] }).schemaVersion).toBe(CURRENT_SCHEMA_VERSION);
  });

  it('keeps the states: v1.18 refuses the board, so it has nothing to save', () => {
    const store = serializeDefinition(parseDashboardDefinition(withStates));
    expect(() => v118.editAndSave(store)).toThrow(V118SchemaTooNew);
    const back = read(store);
    expect(back.states?.[0].widgets).toHaveLength(1);
    expect(back.widgets[0]).toMatchObject({ pushState: 'detail' });
  });

  // The control: the same board in a format v1.18 reads loses everything on an unrelated edit.
  it('would lose the states if they were stored in the format v1.18 reads', () => {
    const asOld = JSON.stringify({ ...(JSON.parse(serializeDefinition(parseDashboardDefinition(withStates))) as object), schemaVersion: 3 });
    const saved = read(v118.editAndSave(asOld));
    expect(saved.states).toBeUndefined();
  });

  it('carries the palette too when both are used, and still refuses in v1.18', () => {
    const both = setCanvasPalette(parseDashboardDefinition(withStates), 'operator');
    const text = serializeDefinition(both);
    expect((JSON.parse(text) as { schemaVersion: number; canvas: { palette: string } }).schemaVersion).toBe(STATES_SCHEMA_VERSION);
    expect(read(text).canvas.palette).toBe('operator');
    expect(() => v118.editAndSave(text)).toThrow(V118SchemaTooNew);
  });

  it('writes the states format whatever version a hand-built board claims, and returns to 3 without them', () => {
    const claimed = { ...parseDashboardDefinition(withStates), schemaVersion: CURRENT_SCHEMA_VERSION };
    expect((JSON.parse(serializeDefinition(claimed)) as { schemaVersion: number }).schemaVersion).toBe(STATES_SCHEMA_VERSION);
    const emptied = parseDashboardDefinition({ schemaVersion: STATES_SCHEMA_VERSION, title: 'p', widgets: [] });
    expect(emptied.schemaVersion).toBe(CURRENT_SCHEMA_VERSION);
    expect(stored({ schemaVersion: STATES_SCHEMA_VERSION, title: 'p', widgets: [] }).schemaVersion).toBe(CURRENT_SCHEMA_VERSION);
  });

  it('refuses a format above the states format', () => {
    expect(() => parseDashboardDefinition({ schemaVersion: 6, widgets: [] })).toThrow(/too new/);
  });
});
