// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import './i18n/config';
import { SharedDashboard } from './SharedDashboard';

let preset: string | undefined;
let widgetType: string;
const asked: unknown[] = [];

beforeEach(() => {
  asked.length = 0;
  widgetType = 'timeseries-chart';
  vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener: () => {}, removeEventListener: () => {} }));
  vi.stubGlobal('fetch', vi.fn(async (_url: string, init: { body: string }) => {
    const { id, variables } = JSON.parse(init.body);
    if (id === 'sharedHistory') asked.push(variables.preset);
    const data = id === 'sharedHistory' ? [{ seriesId: 'flow', buckets: [] }] : {
      series: [{ id: 'flow', available: true }],
      payload: {
        schemaVersion: 1, title: 'Plant', columns: 4, breakpoints: {}, preset,
        widgets: [{ id: 'chart', type: widgetType, layout: { base: { col: 0, row: 0, cols: 4, rows: 2 } }, series: ['flow'], options: {} }],
      },
    };
    return { ok: true, status: 200, json: async () => ({ data: { [id]: data } }) };
  }));
});
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

it('shows an unavailable message on a shared link without reading any series', async () => {
  widgetType = 'devicechain/fleet-history';
  render(<SharedDashboard credential="fixture" />);
  expect(await screen.findByText(/fleet history is unavailable/i)).toBeTruthy();
  expect(fetch).toHaveBeenCalledTimes(1);
});

it.each([
  ['DAY', 'DAY', 'Last 24 hours'],
  ['SIX_HOURS', 'SIX_HOURS', 'Last 6 hours'],
  [undefined, 'HOUR', 'Last hour'], // a link made before links carried a range
  ['WEEK', 'HOUR', 'Last hour'], // a window this page does not know
])('opens a link that carries %s on %s', async (carried, read, label) => {
  preset = carried;
  render(<SharedDashboard credential="made-up" />);
  const range = await screen.findByRole('combobox');
  expect(asked).toEqual([read]);
  expect(range.textContent).toContain(label);
});
