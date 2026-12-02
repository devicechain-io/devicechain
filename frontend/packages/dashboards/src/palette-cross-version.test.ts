// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A board's palette across a rolling upgrade. Consoles are browser tabs, so for a while after an
// upgrade a tab still running the previous release shares the store with the new one. That
// release's parser rebuilds the canvas from the fields it knows and its editor saves the result,
// so a palette stored in a format it reads would be erased by the first unrelated edit made from
// such a tab. The palette therefore travels in a format of its own, which that release refuses.
//
// `v110` below is the v1.10.0 load/edit/save path reduced to what decides the outcome
// (v1.10.0 packages/dashboards/src/definition.ts: parseDashboardDefinition refuses a
// schemaVersion above 3 with code 'schemaTooNew', and parseCanvas builds a fresh canvas from
// grid, sizing, breakpoints, frame, density and background; the editor saves
// serializeDefinition of the parsed board, written at schemaVersion 3).

import { describe, expect, it } from 'vitest';

import { parseDashboardDefinition, serializeDefinition } from './definition';
import { setCanvasPalette } from './editor-model';
import { CURRENT_SCHEMA_VERSION, PALETTE_SCHEMA_VERSION, type DashboardDefinition } from './types';

const V110_SCHEMA_VERSION = 3;
const V110_CANVAS_FIELDS = ['grid', 'sizing', 'breakpoints', 'frame', 'density', 'background'] as const;

class V110SchemaTooNew extends Error {
  readonly code = 'schemaTooNew';
}

const v110 = {
  // Opens a stored board, or refuses it whole.
  open(text: string): Record<string, unknown> {
    const raw = JSON.parse(text) as Record<string, unknown>;
    const stored = typeof raw.schemaVersion === 'number' ? raw.schemaVersion : V110_SCHEMA_VERSION;
    if (stored > V110_SCHEMA_VERSION) throw new V110SchemaTooNew(`schemaVersion ${stored} is too new`);
    const rec = (raw.canvas ?? {}) as Record<string, unknown>;
    const canvas: Record<string, unknown> = {};
    for (const key of V110_CANVAS_FIELDS) if (rec[key] !== undefined) canvas[key] = rec[key];
    const board: Record<string, unknown> = {
      schemaVersion: V110_SCHEMA_VERSION,
      title: typeof raw.title === 'string' ? raw.title : '',
      canvas,
      widgets: raw.widgets,
    };
    if (raw.slots !== undefined) board.slots = raw.slots;
    if (raw.timeRange !== undefined) board.timeRange = raw.timeRange;
    return board;
  },
  // Opens the board, renames it (an edit that has nothing to do with the palette) and saves it.
  editAndSave(text: string): string {
    const board = v110.open(text);
    return JSON.stringify({ ...board, title: `${String(board.title)} (renamed)` });
  },
};

const read = (text: string): DashboardDefinition => parseDashboardDefinition(JSON.parse(text));

function operatorBoard(): string {
  const board = setCanvasPalette(parseDashboardDefinition({ title: 'Plant', widgets: [] }), 'operator');
  return serializeDefinition(board);
}

describe('a palette across a rolling upgrade', () => {
  it('writes an operator board in the palette format, and only that board', () => {
    const stored = JSON.parse(operatorBoard()) as { schemaVersion: number; canvas: { palette?: string } };
    expect(stored.schemaVersion).toBe(PALETTE_SCHEMA_VERSION);
    expect(stored.canvas.palette).toBe('operator');

    const standard = JSON.parse(serializeDefinition(parseDashboardDefinition({ title: 'Plant', widgets: [] }))) as {
      schemaVersion: number;
    };
    expect(standard.schemaVersion).toBe(CURRENT_SCHEMA_VERSION);
    expect(CURRENT_SCHEMA_VERSION).toBe(V110_SCHEMA_VERSION);
  });

  it('keeps the palette: the older console refuses the board, so it has nothing to save', () => {
    let store = operatorBoard();
    let refusal: unknown;
    try {
      store = v110.editAndSave(store);
    } catch (err) {
      refusal = err;
    }
    expect((refusal as V110SchemaTooNew | undefined)?.code).toBe('schemaTooNew');
    // Nothing was written, and this release still reads what it stored.
    expect(store).toBe(operatorBoard());
    expect(read(store).canvas.palette).toBe('operator');
    expect(read(store).schemaVersion).toBe(PALETTE_SCHEMA_VERSION);
  });

  // The control: the same board in the format the older console DOES read is opened, edited and
  // saved, and the palette is gone. This is the loss the palette format exists to prevent, and it
  // shows the stand-in above loses a palette exactly where the real one does.
  it('would lose the palette if it were stored in the format the older console reads', () => {
    const asCurrent = JSON.stringify({ ...(JSON.parse(operatorBoard()) as object), schemaVersion: V110_SCHEMA_VERSION });
    const saved = v110.editAndSave(asCurrent);
    expect(read(saved).title).toBe('Plant (renamed)');
    expect(read(saved).canvas.palette).toBeUndefined();
  });

  it('leaves a standard board open to the older console, and its edits readable here', () => {
    const saved = v110.editAndSave(serializeDefinition(parseDashboardDefinition({ title: 'Plant', widgets: [] })));
    expect(read(saved).title).toBe('Plant (renamed)');
    expect(read(saved).schemaVersion).toBe(CURRENT_SCHEMA_VERSION);
  });

  it('hands a board back to the older console once it is set to standard again', () => {
    const back = serializeDefinition(setCanvasPalette(read(operatorBoard()), 'standard'));
    expect((JSON.parse(back) as { schemaVersion: number }).schemaVersion).toBe(CURRENT_SCHEMA_VERSION);
    expect(read(v110.editAndSave(back)).title).toBe('Plant (renamed)');
  });

  it('writes the palette format whatever version a definition with a palette claims', () => {
    // Assembled by hand, or stored before the palette had a format of its own.
    const claimed = { ...read(operatorBoard()), schemaVersion: CURRENT_SCHEMA_VERSION };
    expect((JSON.parse(serializeDefinition(claimed)) as { schemaVersion: number }).schemaVersion).toBe(PALETTE_SCHEMA_VERSION);

    const loaded = parseDashboardDefinition({ schemaVersion: CURRENT_SCHEMA_VERSION, widgets: [], canvas: { palette: 'operator' } });
    expect(loaded.canvas.palette).toBe('operator');
    expect(loaded.schemaVersion).toBe(PALETTE_SCHEMA_VERSION);
    expect(() => v110.open(serializeDefinition(loaded))).toThrow(V110SchemaTooNew);
  });

  it('reads a palette-format board that carries no palette, and writes it in the current format', () => {
    const loaded = parseDashboardDefinition({ schemaVersion: PALETTE_SCHEMA_VERSION, widgets: [] });
    expect(loaded.canvas.palette).toBeUndefined();
    expect(loaded.schemaVersion).toBe(CURRENT_SCHEMA_VERSION);
    expect((JSON.parse(serializeDefinition(loaded)) as { schemaVersion: number }).schemaVersion).toBe(CURRENT_SCHEMA_VERSION);
  });
});
