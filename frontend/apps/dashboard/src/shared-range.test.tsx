// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import './i18n/config';
import { SharedDashboard } from './SharedDashboard';

vi.mock('./SharedWidget', () => ({ SharedWidget: () => null }));

let preset: string | undefined;
const asked: unknown[] = [];

beforeEach(() => {
  asked.length = 0;
  vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener: () => {}, removeEventListener: () => {} }));
  vi.stubGlobal('fetch', vi.fn(async (_url: string, init: { body: string }) => {
    const { id, variables } = JSON.parse(init.body);
    if (id === 'sharedHistory') asked.push(variables.preset);
    const data = id === 'sharedHistory' ? [{ seriesId: 'flow', buckets: [] }] : {
      series: [{ id: 'flow', available: true }],
      payload: {
        schemaVersion: 1, title: 'Plant', columns: 4, breakpoints: {}, preset,
        widgets: [{ id: 'chart', type: 'timeseries-chart', layout: { base: { col: 0, row: 0, cols: 4, rows: 2 } }, series: ['flow'], options: {} }],
      },
    };
    return { ok: true, status: 200, json: async () => ({ data: { [id]: data } }) };
  }));
});
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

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
