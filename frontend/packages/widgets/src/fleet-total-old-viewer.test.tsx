// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What a viewer that predates the fleet total does with a board that holds one: the SAVED payload, read
// against the widget catalog as it was before the type existed (every built-in but the fleet total),
// is an unsupported-widget placeholder -- in the live viewer and in the synthetic preview alike, where
// a card that merely carried a different data source would be drawn as one device's reading, or as a
// generated waveform summed over a fleet.

import { parseDashboardDefinition, SyntheticDataSource, UNKNOWN_WIDGET_TYPE, type DashboardHub, type WidgetDataSource } from '@devicechain/dashboards';
import { createWidgetRegistry } from '@devicechain/widget-sdk';
import { cleanup, render } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';

import { builtinWidgetDefinitions } from './builtin-registry';
import { builtinWidgetDescriptors } from './builtin-descriptors';
import { DashboardRenderer } from './dashboard-renderer';
import { loadAggregateWidgets } from './widgets/aggregate-lazy';

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});
beforeAll(async () => {
  document.documentElement.lang = 'en';
  await loadAggregateWidgets();
}, 30_000);

// The catalog as it is on main: every widget this build has, less the fleet total.
const MAIN = createWidgetRegistry(builtinWidgetDefinitions.filter((d) => d.descriptor.id !== 'fleet-total'));

// The payload the editor saves for a fleet total (what a draft or a published version stores).
const SAVED = {
  schemaVersion: 3,
  title: 'Plant',
  canvas: { grid: { columns: 12 }, sizing: 'fill' },
  widgets: [
    {
      id: 'fuel-total',
      type: 'fleet-total',
      widget: { version: '1.0.0', optionsVersion: 1, sdkApiVersion: 1 },
      layout: { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 3 } },
      datasource: { kind: 'fleet', target: { kind: 'group', token: 'tanks' }, measurements: ['fuel'] },
      options: { title: 'Fuel on site', stat: 'sum', precision: 0 },
    },
  ],
};

describe('a board with a fleet total, in a viewer that predates it', () => {
  it('is an unsupported widget in the catalog as it is on main, with the saved widget kept whole', () => {
    expect(MAIN.catalog.has('fleet-total')).toBe(false);
    const parsed = parseDashboardDefinition(SAVED, { catalog: MAIN.catalog });
    const [w] = parsed.widgets;
    expect(w?.type).toBe(UNKNOWN_WIDGET_TYPE);
    if (w?.type !== UNKNOWN_WIDGET_TYPE) throw new Error('not a placeholder');
    expect(w.reason?.code).toBe('unregistered');
    // Saving from the old viewer writes the widget back as it was, datasource and all.
    expect(w.raw).toMatchObject({ type: 'fleet-total', datasource: SAVED.widgets[0]!.datasource, options: SAVED.widgets[0]!.options });
  });

  it('leaves the stat card, which is what the old viewer would otherwise have drawn, as it was on main', () => {
    const stat = builtinWidgetDescriptors['stat-card'];
    expect(stat.datasource).toMatchObject({ selectors: ['device', 'slot'] });
    expect(Object.keys(stat.options).sort()).toEqual(
      ['bucketResolution', 'deltaPolarity', 'exactSeed', 'measurement', 'openBoard', 'openBoardSlot', 'precision', 'previousPeriodDelta', 'selectionTarget', 'showBandLabel', 'sparkline', 'stat', 'thresholds', 'title', 'unit', 'windowSeconds'].sort(),
    );
    expect((stat.options.stat as { values: readonly string[] }).values).toEqual(['avg', 'min', 'max', 'sum', 'count', 'last']);
  });

  const live = () => {
    const fleetLatest = vi.fn(async () => ({ ok: true as const, value: { sum: 480 } }));
    const hub = { fleetLatest, subscribeWidget: vi.fn(() => () => {}), bucketMeasurements: vi.fn(async () => []), isDatasourceAvailable: async () => true } as unknown as DashboardHub;
    return { hub: hub as WidgetDataSource, fleetLatest };
  };

  it.each([
    ['the live viewer', () => live().hub],
    ['the synthetic preview', () => new SyntheticDataSource({ generator: 'sine' }) as unknown as WidgetDataSource],
  ])('shows %s the unsupported-widget placeholder and no figure', async (_name, source) => {
    const hub = source();
    const definition = parseDashboardDefinition(SAVED, { catalog: MAIN.catalog });
    render(<DashboardRenderer definition={definition} hub={hub} registry={MAIN} seedHistory={false} />);
    await vi.waitFor(() => expect(document.body.textContent).toMatch(/fleet-total/));
    expect(document.querySelector('[data-level-readout]')).toBeNull();
    expect(document.body.textContent).toContain('needs a newer viewer');
    expect(document.body.textContent).not.toContain('480');
  });

  it('asks the server for no total', async () => {
    const { hub, fleetLatest } = live();
    render(<DashboardRenderer definition={parseDashboardDefinition(SAVED, { catalog: MAIN.catalog })} hub={hub} registry={MAIN} seedHistory={false} />);
    await vi.waitFor(() => expect(document.body.textContent).toMatch(/fleet-total/));
    expect(fleetLatest).not.toHaveBeenCalled();
  });
});
