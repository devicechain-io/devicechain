// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The wallboard evidence opt-in across a rolling upgrade. A browser tab still running v1.18 shares
// the store with the new release. Its parser rebuilds the board from the fields it knows and its
// editor saves the result, which would drop `wallboardEvidence` on the first unrelated edit. So a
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
  return JSON.stringify({ schemaVersion: stored, title: `${String(raw.title)} (renamed)`, canvas: raw.canvas, widgets: raw.widgets });
}

const version = (def: unknown) =>
  (JSON.parse(serializeDefinition(parseDashboardDefinition(def))) as { schemaVersion: number }).schemaVersion;

describe('wallboard evidence across a rolling upgrade', () => {
  it('writes a board that opts in in the states format, and one that does not in the current one', () => {
    expect(version({ title: 'p', widgets: [], wallboardEvidence: true })).toBe(STATES_SCHEMA_VERSION);
    expect(version({ title: 'p', widgets: [] })).toBe(CURRENT_SCHEMA_VERSION);
    expect(version({ title: 'p', widgets: [], wallboardEvidence: false })).toBe(CURRENT_SCHEMA_VERSION);
  });

  it('is refused whole by v1.18, so the setting is never stripped by an unrelated edit', () => {
    const text = serializeDefinition(parseDashboardDefinition({ title: 'p', widgets: [], wallboardEvidence: true }));
    expect(() => v118Edit(text)).toThrow(V118SchemaTooNew);
    expect(parseDashboardDefinition(JSON.parse(text)).wallboardEvidence).toBe(true);
  });

  // The control: the same board stored in a format v1.18 reads loses the setting on an edit.
  it('would lose the setting if it were stored in the format v1.18 reads', () => {
    const text = serializeDefinition(parseDashboardDefinition({ title: 'p', widgets: [], wallboardEvidence: true }));
    const asOld = JSON.stringify({ ...(JSON.parse(text) as object), schemaVersion: CURRENT_SCHEMA_VERSION });
    expect(parseDashboardDefinition(JSON.parse(v118Edit(asOld))).wallboardEvidence).toBeUndefined();
  });

  it('returns to the current format when the opt-in is switched off', () => {
    const on = parseDashboardDefinition({ title: 'p', widgets: [], wallboardEvidence: true });
    const { wallboardEvidence: _drop, ...off } = on;
    expect((JSON.parse(serializeDefinition(off)) as { schemaVersion: number }).schemaVersion).toBe(CURRENT_SCHEMA_VERSION);
  });
});
