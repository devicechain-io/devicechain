// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// /dash shows a published board's notes on a chart that marks them, and asks for none for a pasted
// definition, which is no board of the tenant's.

import { SyntheticDataSource } from '@devicechain/dashboards';
import { act, cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ gql: vi.fn(), hub: undefined as unknown, definition: '' }));
vi.mock('@devicechain/client', async (original) => ({ ...(await original<object>()), gql: h.gql }));
vi.mock('@devicechain/widget-sdk', async (original) => ({
  ...(await original<object>()),
  useDashboardHub: () => h.hub,
  useSlotCandidates: () => undefined,
}));
// The chart engine needs a canvas.
vi.mock('@devicechain/widget-sdk/echarts', async (original) => ({
  ...(await original<object>()),
  EChart: () => <div data-testid="echart" />,
}));

import './i18n/config';
import { View } from './App';
import { loadDashboard, loadPublishedDashboard, type Loaded } from './load';

h.definition = JSON.stringify({
  schemaVersion: 3,
  title: 'Plant',
  canvas: { grid: { columns: 12, minCellSize: 56, gutter: 8, padding: 0 }, sizing: 'fill', breakpoints: { base: 0 } },
  widgets: [{
    id: 'c', type: 'timeseries-chart', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 6, rows: 4 } },
    datasource: { kind: 'device', deviceToken: 'pump-1', measurements: ['fuel'] }, options: { markNotes: true },
  }],
});
const noteReads = () => h.gql.mock.calls.filter(([, doc]) => String(doc).includes('dashboardNotes')).map(([, , vars]) => vars.criteria);

beforeEach(() => {
  h.hub = new SyntheticDataSource({ generator: 'sine' });
  h.gql.mockReset();
  h.gql.mockImplementation(async (_area: string, doc: unknown) => {
    if (String(doc).includes('dashboardNotes')) {
      const startsAt = new Date(Date.now() - 60_000).toISOString();
      return { dashboardNotes: { results: [{ id: 'n', text: 'pump replaced', startsAt, endsAt: null, deviceToken: null, author: null }], pagination: { totalRecords: 1 } } };
    }
    if (JSON.stringify(doc).includes('publishedDashboard')) return { publishedDashboard: { definition: h.definition } };
    throw new Error('offline');
  });
});
afterEach(() => {
  (h.hub as SyntheticDataSource).disposeAll();
  cleanup();
});

const open = (loaded: Loaded) => render(<View loaded={loaded} authorities={[]} onChange={() => {}} onSignOut={() => {}} />);

it('lists the notes of the published board it opened', async () => {
  const result = await loadPublishedDashboard(' plant ', '');
  if (!('loaded' in result)) throw new Error(JSON.stringify(result));
  open(result.loaded);
  expect(await screen.findByText(/Note: pump replaced/, {}, { timeout: 4000 })).toBeTruthy();
  expect(noteReads()[0]).toMatchObject({ dashboardToken: 'plant', deviceToken: 'pump-1' });
});

it('asks for no notes for a pasted definition', async () => {
  const result = loadDashboard(h.definition, '');
  if (!('loaded' in result)) throw new Error(JSON.stringify(result));
  open(result.loaded);
  await screen.findByTestId('echart');
  await act(() => new Promise((r) => setTimeout(r, 100)));
  expect(noteReads()).toEqual([]);
});
