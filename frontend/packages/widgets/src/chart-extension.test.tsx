// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A registered widget that declares its own seriesType option is not the built-in chart: it
// keeps its measurement stream whatever it stores in that option.

import { parseDashboardDefinition, type WidgetDataSource } from '@devicechain/dashboards';
import { createWidgetRegistry, defineWidget } from '@devicechain/widget-sdk';
import { cleanup, render, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { builtinWidgetDefinitions } from './builtin-registry';
import { DashboardRenderer } from './dashboard-renderer';

afterEach(cleanup);

const barsWidget = defineWidget({
  descriptor: {
    id: 'acme/bars',
    version: '1.0.0',
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Bars' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ['device'] },
    binding: { window: { option: 'samples', min: 1 } },
    options: { samples: { kind: 'number', integer: true, min: 1, doc: 'Window.' }, seriesType: { kind: 'enum', values: ['bar', 'line'], doc: 'Own chart style.' } },
    defaults: {},
    interactions: {},
  },
  implementation: { kind: 'trusted-react', component: () => <div /> },
});

it('opens the measurement stream of an extension widget whose own seriesType is bar', async () => {
  const registry = createWidgetRegistry([...builtinWidgetDefinitions, barsWidget]);
  const definition = parseDashboardDefinition({
    schemaVersion: 2,
    title: 'Ext',
    slots: { s: { type: 'device' } },
    canvas: { grid: { columns: 12, minCellSize: 56, gutter: 8, padding: 0 }, sizing: 'fill', breakpoints: { base: 0 } },
    widgets: [{
      id: 'x', type: 'acme/bars', widget: { id: 'acme/bars', version: '1.0.0', optionsVersion: 1 },
      datasource: { kind: 'slot', slot: 's', measurements: ['m'] },
      options: { seriesType: 'bar' }, layout: { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 3 } },
    }],
  }, { catalog: registry.catalog });
  const subscribeWidget = vi.fn(() => () => {});
  const hub = {
    subscribeWidget, subscribeAlarms: () => () => {}, subscribeCommands: () => () => {}, subscribeLocations: () => () => {},
    isDatasourceAvailable: async () => true,
  } as unknown as WidgetDataSource;
  render(<DashboardRenderer definition={definition} hub={hub} registry={registry} seedHistory={false}
    bindings={{ s: { kind: 'device', deviceToken: 'd1' } }} />);
  await waitFor(() => expect(subscribeWidget).toHaveBeenCalled());
});
