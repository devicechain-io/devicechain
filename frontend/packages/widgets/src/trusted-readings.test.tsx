// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { absoluteRange, type DashboardDefinition, type MeasurementSample, type WidgetDataSource, type WidgetInstance } from '@devicechain/dashboards';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { DashboardRenderer } from './dashboard-renderer';

const h = vi.hoisted(() => ({ plot: vi.fn() }));
vi.mock('@devicechain/widget-sdk/echarts', async (importOriginal) => ({
  ...await importOriginal<typeof import('@devicechain/widget-sdk/echarts')>(),
  EChart: () => <div data-testid="plot" />,
  buildLineOption: (samples: MeasurementSample[]) => { h.plot(samples); return {}; },
}));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...await importOriginal<typeof import('@devicechain/client')>(),
  gql: vi.fn(async () => ({ bucketedMeasurements: [bucket] })),
}));

const now = Date.parse('2026-11-02T12:00:00Z');
const bucket = { name: 'fuel', bucketStart: '2026-11-02T11:55:00.000Z', avg: 50, min: 10, max: 90, sum: 100, count: 2 };
const reading = (value: number, occurredTime: string): MeasurementSample => ({
  id: String(value), deviceToken: 'tank', name: 'fuel', eventType: 2, classifier: null, value, occurredTime,
});
const exact = reading(73, '2026-11-02T11:58:00.000Z');
const source = (): WidgetDataSource => ({
  subscribeWidget: () => () => {},
  subscribeAlarms: () => () => {},
  subscribeCommands: () => () => {},
  subscribeLocations: () => () => {},
  isDatasourceAvailable: async () => true,
  now: () => now,
  latestMeasurements: vi.fn(async () => [exact]),
  bucketMeasurements: vi.fn(async () => [bucket]),
});

function board(type: WidgetInstance['type'], options: Record<string, unknown>): DashboardDefinition {
  return {
    schemaVersion: 3, title: 'Fuel dashboard',
    canvas: { grid: { columns: 12, minCellSize: 56, gutter: 8, padding: 0 }, sizing: 'fill', breakpoints: { base: 0 } },
    widgets: [{
      id: 'fuel', type, options: { title: 'Fuel', precision: 0, ...options },
      layout: { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 3 } },
      datasource: { kind: 'device', deviceToken: 'tank', measurements: ['fuel'] },
    } as WidgetInstance],
  };
}

afterEach(() => { cleanup(); vi.clearAllMocks(); vi.restoreAllMocks(); });

it('seeds a latest-value card from device state, retaining the exact value after a late delivery', async () => {
  const hub = source();
  const subscribe = vi.fn<WidgetDataSource['subscribeWidget']>(() => () => {});
  hub.subscribeWidget = subscribe;
  render(<DashboardRenderer definition={board('latest-card', { exactSeed: true })} hub={hub} />);
  expect(await screen.findByText('73')).toBeDefined();
  expect(hub.latestMeasurements).toHaveBeenCalledWith('tank', ['fuel'], undefined);
  expect(gql).not.toHaveBeenCalled();
  act(() => subscribe.mock.calls[0][1].next(reading(12, '2026-11-02T11:40:00Z')));
  expect(screen.getByText('73')).toBeDefined();
  act(() => subscribe.mock.calls[0][1].next(reading(81, '2026-11-02T11:59:00Z')));
  expect(screen.getByText('81')).toBeDefined();
});

it('uses the fixed-window bounds for an exact stat-card reading', async () => {
  const hub = source();
  const time = absoluteRange(Date.parse('2026-11-02T09:10:00Z'), Date.parse('2026-11-02T10:10:00Z'), now);
  if (!('state' in time)) throw new Error('Invalid test range');
  hub.latestMeasurements = vi.fn(async (_token, _names, bounds) => bounds ? [reading(34, '2026-11-02T09:55:00Z')] : [exact]);
  render(<DashboardRenderer definition={board('stat-card', { stat: 'last', exactSeed: true })} hub={hub} timeRange={time.state} />);
  expect(await screen.findByText('34')).toBeDefined();
  expect(screen.queryByText('73')).toBeNull();
  expect(hub.latestMeasurements).toHaveBeenCalledWith('tank', ['fuel'], {
    startTime: '2026-11-02T09:10:00.000Z', endTime: '2026-11-02T10:10:00.000Z',
  });
});

it.each([
  { type: 'latest-card', options: { exactSeed: true } },
  { type: 'gauge', options: { exactSeed: true } },
  { type: 'stat-card', options: { exactSeed: true, stat: 'last' } },
] as const)('explains unsupported exact readings on $type', async ({ type, options }) => {
  const hub = source();
  delete hub.latestMeasurements;
  render(<DashboardRenderer definition={board(type, options)} hub={hub} />);
  const message = await screen.findByText('This data source cannot provide exact readings');
  expect(message.closest('[data-empty-state="error"]')).not.toBeNull();
});

it('plots the exact seed at the reading time alongside legacy average history', async () => {
  vi.spyOn(Date, 'now').mockReturnValue(now);
  const hub = source();
  render(<DashboardRenderer definition={board('timeseries-chart', { exactSeed: true })} hub={hub} />);
  await waitFor(() => expect(h.plot).toHaveBeenLastCalledWith(expect.arrayContaining([
    expect.objectContaining({ value: 50, bucketSeconds: 60 }),
    expect.objectContaining({ value: 73, occurredTime: exact.occurredTime }),
  ])));
});

it.each([['avg', 50], ['min', 10], ['max', 90], ['sum', 100], ['count', 2]])(
  'plots the server %s field at the selected resolution without adding a raw tail',
  async (stat, value) => {
    const hub = source();
    const subscribe = vi.fn<WidgetDataSource['subscribeWidget']>(() => () => {});
    hub.subscribeWidget = subscribe;
    render(<DashboardRenderer definition={board('timeseries-chart', { bucketStatistic: stat, bucketResolution: '300' })} hub={hub} />);
    expect(await screen.findByTestId('plot')).toBeDefined();
    expect(hub.bucketMeasurements).toHaveBeenCalledWith(
      { kind: 'device', deviceToken: 'tank', measurements: ['fuel'] },
      expect.objectContaining({ intervalSeconds: 300 }),
    );
    expect(gql).not.toHaveBeenCalled();
    act(() => subscribe.mock.calls[0][1].next(exact));
    expect(h.plot).toHaveBeenLastCalledWith([expect.objectContaining({ value, bucketSeconds: 300 })]);
  },
);

it('shows an unavailable state if the configured bucket field is missing', async () => {
  const hub = source();
  hub.bucketMeasurements = vi.fn(async () => [{ ...bucket, max: undefined }]);
  render(<DashboardRenderer definition={board('timeseries-chart', { bucketStatistic: 'max' })} hub={hub} />);
  expect(await screen.findByText('Aggregates unavailable')).toBeDefined();
  expect(screen.queryByTestId('plot')).toBeNull();
});

it.each([
  { before: 60, text: '↑ +30 (+50.0%)', direction: 'up' },
  { before: 120, text: '↓ -30 (-25.0%)', direction: 'down' },
  { before: 90, text: '0 (0.0%)', direction: 'flat' },
  { before: 0, text: '↑ +90', direction: 'up' },
  { before: null, text: 'No comparable data', direction: undefined },
])('compares the same statistic in adjacent periods with previous max $before', async ({ before, text, direction }) => {
  const hub = source();
  hub.bucketMeasurements = vi.fn(async (_ds, window) => window.startTime.startsWith('2026-11-02T11')
    ? [bucket] : before === null ? [] : [{ ...bucket, max: before }]);
  render(<DashboardRenderer definition={board('stat-card', { stat: 'max', previousPeriodDelta: true })} hub={hub} />);
  expect(await screen.findByText('90')).toBeDefined();
  const delta = await screen.findByText(text);
  expect(delta.closest('[data-kpi-delta]')?.getAttribute('data-kpi-delta')).toBe(direction);
  expect(hub.bucketMeasurements).toHaveBeenCalledWith(expect.objectContaining({ measurements: ['fuel'] }), {
    startTime: '2026-11-02T11:00:00.000Z', endTime: '2026-11-02T11:59:59.999999999Z', intervalSeconds: 3600,
  });
  expect(hub.bucketMeasurements).toHaveBeenCalledWith(expect.objectContaining({ measurements: ['fuel'] }), {
    startTime: '2026-11-02T10:00:00.000Z', endTime: '2026-11-02T10:59:59.999999999Z', intervalSeconds: 3600,
  });
  if (before === 0) expect(screen.getByText(/previous value was zero/)).toBeDefined();
});

it('compares a latest-value KPI with an exact previous reading', async () => {
  const hub = source();
  hub.latestMeasurements = vi.fn(async (_token, _names, bounds) => bounds ? [reading(60, '2026-11-02T10:50:00Z')] : [exact]);
  render(<DashboardRenderer definition={board('latest-card', { previousPeriodDelta: true })} hub={hub} />);
  expect(await screen.findByText('73')).toBeDefined();
  expect(await screen.findByText('↑ +13 (+21.7%)')).toBeDefined();
  expect(gql).not.toHaveBeenCalled();
});

it.each([
  { type: 'latest-card', at: now },
  { type: 'stat-card', at: now + 15_000, stat: 'last' },
] as const)('includes the first minute of the live comparison window on $type', async ({ type, at, ...options }) => {
  const hub = source();
  hub.now = () => at;
  hub.latestMeasurements = vi.fn(async (_token, _names, bounds) => bounds
    ? [reading(60, '2026-11-02T10:50:00Z')]
    : [reading(73, '2026-11-02T11:00:20Z')]);
  render(<DashboardRenderer definition={board(type, { ...options, previousPeriodDelta: true })} hub={hub} />);
  expect(await screen.findByText('↑ +13 (+21.7%)')).toBeDefined();
  expect(hub.latestMeasurements).toHaveBeenCalledWith('tank', ['fuel'], {
    startTime: '2026-11-02T10:00:00.000Z', endTime: '2026-11-02T10:59:59.999999999Z',
  });
});

// With no option set, a card of current values starts from the stored reading, never from the
// average of the newest history bucket (50 here, beside a stored 73).
it.each([
  { type: 'latest-card', options: {} },
  { type: 'gauge', options: {} },
  { type: 'linear-gauge', options: { min: 0, max: 100 } },
  { type: 'table', options: {} },
  { type: 'stat-card', options: { stat: 'last' } },
] as const)('starts $type from the latest stored reading', async ({ type, options }) => {
  vi.mocked(gql).mockImplementation(async () => ({ bucketedMeasurements: [bucket] }));
  const hub = source();
  render(<DashboardRenderer definition={board(type, options)} hub={hub} />);
  expect((await screen.findAllByText('73')).length).toBeGreaterThan(0);
  expect(screen.queryByText('50')).toBeNull();
});

it.each([
  { type: 'latest-card', options: {} },
  { type: 'stat-card', options: { stat: 'last' } },
] as const)('shows no average on $type while the stored reading is on its way', async ({ type, options }) => {
  const hub = source();
  let answer!: (samples: MeasurementSample[]) => void;
  hub.latestMeasurements = vi.fn(() => new Promise<MeasurementSample[]>((resolve) => { answer = resolve; }));
  render(<DashboardRenderer definition={board(type, options)} hub={hub} />);
  await waitFor(() => expect(gql).toHaveBeenCalled());
  await act(async () => {});
  expect(screen.queryByText('50')).toBeNull();
  await act(async () => answer([exact]));
  expect(await screen.findByText('73')).toBeDefined();
});

it.each(['missing', 'failing'] as const)('keeps the history seed when the stored read is %s', async (how) => {
  const hub = source();
  if (how === 'missing') delete hub.latestMeasurements;
  else hub.latestMeasurements = vi.fn(async () => { throw new Error('refused'); });
  render(<DashboardRenderer definition={board('latest-card', {})} hub={hub} />);
  expect(await screen.findByText('50')).toBeDefined();
});

it('leaves an average stat card on the average', async () => {
  const hub = source();
  render(<DashboardRenderer definition={board('stat-card', { stat: 'avg' })} hub={hub} />);
  expect(await screen.findByText('50')).toBeDefined();
  expect(hub.latestMeasurements).not.toHaveBeenCalled();
});
