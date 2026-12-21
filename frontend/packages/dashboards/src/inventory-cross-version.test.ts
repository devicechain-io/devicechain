// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The fleet inventory slot across a rolling upgrade. A browser tab still running v1.18 shares the
// store with the new release. Its parser rebuilds the board from the fields it knows and its
// editor saves the result, which would drop `inventorySlot` on the first unrelated edit. So a
// board that uses it is written in the states format (5), which v1.18 refuses whole
// ('schemaTooNew'): see states-cross-version.test.ts for the v1.18 reader this models.

import { describe, expect, it } from 'vitest';

import { parseDashboardDefinition, serializeDefinition } from './definition';
import { CURRENT_SCHEMA_VERSION, STATES_SCHEMA_VERSION } from './types';

class V118SchemaTooNew extends Error {}

// v1.18: refuses a format above 3 other than 4, otherwise rebuilds from the fields it knows.
function v118Edit(text: string): string {
  const raw = JSON.parse(text) as Record<string, unknown>;
  const stored = typeof raw.schemaVersion === 'number' ? raw.schemaVersion : 3;
  if (stored > 3 && stored !== 4) throw new V118SchemaTooNew(`schemaVersion ${stored} is too new`);
  return JSON.stringify({
    schemaVersion: stored, title: `${String(raw.title)} (renamed)`, canvas: raw.canvas, widgets: raw.widgets, slots: raw.slots,
  });
}

const board = (extra: object = {}) => ({ title: 'p', widgets: [], slots: { machine: { type: 'device' } }, ...extra });
const version = (def: unknown) =>
  (JSON.parse(serializeDefinition(parseDashboardDefinition(def))) as { schemaVersion: number }).schemaVersion;

describe('fleet inventory across a rolling upgrade', () => {
  it('writes a board that browses an inventory in the states format, and one that does not in the current one', () => {
    expect(version(board({ widgets: [widget()], inventorySlot: 'machine' }))).toBe(STATES_SCHEMA_VERSION);
    expect(version(board({ widgets: [widget()] }))).toBe(CURRENT_SCHEMA_VERSION);
  });

  it('is refused whole by v1.18, so the setting is never stripped by an unrelated edit', () => {
    const text = serializeDefinition(parseDashboardDefinition(board({ widgets: [widget()], inventorySlot: 'machine' })));
    expect(() => v118Edit(text)).toThrow(V118SchemaTooNew);
    expect(parseDashboardDefinition(JSON.parse(text)).inventorySlot).toBe('machine');
  });

  // The control: the same board stored in a format v1.18 reads loses the setting on an edit.
  it('would lose the setting if it were stored in the format v1.18 reads', () => {
    const text = serializeDefinition(parseDashboardDefinition(board({ widgets: [widget()], inventorySlot: 'machine' })));
    const asOld = JSON.stringify({ ...(JSON.parse(text) as object), schemaVersion: CURRENT_SCHEMA_VERSION });
    expect(parseDashboardDefinition(JSON.parse(v118Edit(asOld))).inventorySlot).toBeUndefined();
  });
});

function widget() {
  return {
    id: 'a', type: 'latest-card',
    layout: { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 2 } },
    datasource: { kind: 'slot', slot: 'machine', measurements: ['temperature'] },
  };
}
