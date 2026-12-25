// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The parser of a release that predates the fleet total, run on a board that holds one. The widget-type
// list is the one the previous release shipped (this build's, less the fleet total), so this is what an
// old Console or dashboard viewer that carries no widget catalog does with the saved payload: it keeps
// the widget whole as an unsupported placeholder and never reads it as a built-in (a stat card or
// anything else) that could draw a figure for it.

import { describe, expect, it, vi } from 'vitest';

vi.mock('./types', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./types')>();
  return { ...actual, WIDGET_TYPES: actual.WIDGET_TYPES.filter((t) => t !== 'fleet-total') };
});

import { parseDashboardDefinition, serializeDefinition } from './definition';
import { UNKNOWN_WIDGET_TYPE, WIDGET_TYPES } from './types';

const SAVED = {
  schemaVersion: 3,
  widgets: [
    {
      id: 'fuel-total',
      type: 'fleet-total',
      widget: { version: '1.0.0', optionsVersion: 1, sdkApiVersion: 1 },
      layout: { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 3 } },
      datasource: { kind: 'fleet', target: { kind: 'group', token: 'tanks' }, measurements: ['fuel'] },
      options: { stat: 'sum' },
    },
  ],
};

describe('a release that predates the fleet total', () => {
  it('is simulated: the type is not one of its built-ins', () => {
    expect(WIDGET_TYPES).not.toContain('fleet-total');
    expect(WIDGET_TYPES).toContain('stat-card');
  });

  it('keeps the saved fleet total whole as an unsupported widget, and writes it back unchanged', () => {
    const parsed = parseDashboardDefinition(SAVED);
    const [w] = parsed.widgets;
    expect(w?.type).toBe(UNKNOWN_WIDGET_TYPE);
    const written = JSON.parse(serializeDefinition(parsed));
    expect(written.widgets[0]).toMatchObject({ id: 'fuel-total', type: 'fleet-total', datasource: SAVED.widgets[0]!.datasource, options: SAVED.widgets[0]!.options });
  });
});
