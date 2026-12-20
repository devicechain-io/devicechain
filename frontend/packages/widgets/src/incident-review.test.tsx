// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { moveSlider, releaseSlider } from '../tools/test-slider';
import { gql } from '@devicechain/client';
import { parseDashboardDefinition, timeRangeLinkFromSearch, type AbsoluteRange, type SlotBinding, type WidgetDataSource } from '@devicechain/dashboards';
import { createWidgetRegistry } from '@devicechain/widget-sdk';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import { builtinWidgetDefinitions } from './builtin-registry';
import { DashboardRenderer } from './dashboard-renderer';
import { readDeviceEventPage, type DeviceEventPage, type EventPageReader } from './event-page';
import { absoluteLinkFor, useBoardTimeRange } from './time-range-bar';
import { eventLogWidget } from './widgets/event-log-registration';

vi.mock('@devicechain/client', async (load) => ({
  ...await load<typeof import('@devicechain/client')>(),
  gql: vi.fn(),
}));
vi.mock('@devicechain/widget-sdk/echarts', async (load) => ({
  ...await load<typeof import('@devicechain/widget-sdk/echarts')>(),
  EChart: ({ option }: import('@devicechain/widget-sdk/echarts').EChartProps) => (
    <div data-testid="chart" data-option={JSON.stringify(option)} />
  ),
}));

const now = Date.parse('2026-12-17T12:00:00.000Z');
const iso = (time: number) => new Date(time).toISOString();
const hour = 3_600_000;
const fromMs = now - 30 * 60_000;
const toMs = now - 10 * 60_000;
const noPage: DeviceEventPage = { results: [], hasMore: false, endCursor: null };
const row = (source: string) => ({ id: source, eventType: 2, occurredTime: iso(fromMs), source });
const registry = createWidgetRegistry([...builtinWidgetDefinitions, eventLogWidget]);

function board({ chart = false, brush = true } = {}) {
  const datasource = { kind: 'slot', slot: 'incidentDevice', measurements: ['fuel'] };
  return parseDashboardDefinition({
    slots: { incidentDevice: { type: 'device' } },
    widgets: [
      ...(chart ? [{
        id: 'trend', type: 'timeseries-chart',
        layout: { base: { mode: 'grid', col: 0, row: 0, cols: 6, rows: 4 } },
        options: { timeBrush: brush, bucketStatistic: 'max' }, datasource,
      }] : []),
      {
        id: 'event-log', type: 'devicechain/event-log',
        widget: { version: '1.0.0', optionsVersion: 1, sdkApiVersion: 1 },
        layout: { base: { mode: 'grid', col: 0, row: 4, cols: 6, rows: 4 } },
        options: {}, datasource,
      },
    ],
  }, { catalog: registry.catalog });
}

const hub: WidgetDataSource = {
  subscribeWidget: vi.fn(() => () => {}),
  subscribeAlarms: () => () => {},
  subscribeCommands: () => () => {},
  subscribeLocations: () => () => {},
  isDatasourceAvailable: async () => true,
  now: () => now,
  bucketMeasurements: vi.fn(async () => [{
    name: 'fuel', bucketStart: iso(fromMs), avg: 10, min: 5, max: 11, sum: 20, count: 2,
  }]),
};
const bindings = (deviceToken?: string): Record<string, SlotBinding> =>
  deviceToken ? { incidentDevice: { kind: 'device', deviceToken } } : {};

beforeEach(() => {
  document.documentElement.lang = 'en';
  vi.spyOn(Date, 'now').mockReturnValue(now);
});
afterEach(() => { cleanup(); vi.mocked(gql).mockReset(); vi.clearAllMocks(); vi.restoreAllMocks(); });

function LiveBoard({ reader, absolute, definition = board({ chart: true }), enableBrush = true }: {
  reader?: EventPageReader;
  absolute?: AbsoluteRange;
  definition?: ReturnType<typeof board>;
  enableBrush?: boolean;
}) {
  const [timeRange, controls] = useBoardTimeRange(undefined, { absolute });
  return (
    <>
      {timeRange.absolute && <a href={absoluteLinkFor('https://example.test/dash/?dashboard=incident', timeRange.absolute)}>Incident link</a>}
      <DashboardRenderer definition={definition} registry={registry} hub={hub} bindings={bindings('tank')}
        readEventPage={reader} timeRange={timeRange} setAbsoluteTimeRange={enableBrush ? controls.setAbsolute : undefined} />
    </>
  );
}

it('applies both keyboard-adjustable handles to the chart, the event filter and a reopenable fixed-window link', async () => {
  const reader = vi.fn<EventPageReader>(async () => noPage);
  const { unmount } = render(<LiveBoard reader={reader} />);
  fireEvent.click(await screen.findByRole('button', { name: 'Select time range' }));
  const from = screen.getByRole('slider', { name: 'Selection start' });
  const to = screen.getByRole('slider', { name: 'Selection end' });
  from.focus();
  expect(document.activeElement).toBe(from);
  moveSlider(from, fromMs / 1000);
  releaseSlider(from);
  to.focus();
  expect(document.activeElement).toBe(to);
  moveSlider(to, toMs / 1000);
  releaseSlider(to);
  expect(JSON.parse(screen.getByTestId('chart').getAttribute('data-option')!).series[0].markArea.data.at(-1)).toEqual([
    expect.objectContaining({ xAxis: fromMs }), { xAxis: toMs },
  ]);
  fireEvent.click(screen.getByRole('button', { name: 'Apply to board' }));
  const link = new URL((await screen.findByRole('link', { name: 'Incident link' })).getAttribute('href')!);
  const reopened = timeRangeLinkFromSearch(link.search, now).absolute;
  expect(reopened).toEqual({ fromMs, toMs });
  const filters = { deviceToken: 'tank', startTime: iso(fromMs), endTime: iso(toMs) };
  await waitFor(() => expect(reader).toHaveBeenLastCalledWith(expect.objectContaining(filters), expect.any(Function)));
  expect(hub.bucketMeasurements).toHaveBeenLastCalledWith(expect.objectContaining({ deviceToken: 'tank' }),
    expect.objectContaining({ startTime: iso(fromMs), endTime: iso(toMs) }));

  unmount();
  render(<LiveBoard reader={reader} absolute={reopened} />);
  await screen.findByText('No events in this window.');
  expect(reader).toHaveBeenLastCalledWith(expect.objectContaining(filters), expect.any(Function));
});

it.each([
  { chartOption: false, host: true },
  { chartOption: true, host: false },
])('keeps the brush off without both opt-ins ($chartOption, $host)', async ({ chartOption, host }) => {
  const enabled = render(<LiveBoard />);
  await screen.findByRole('button', { name: 'Select time range' });
  enabled.unmount();
  render(<LiveBoard definition={board({ chart: true, brush: chartOption })} enableBrush={host} />);
  await screen.findByTestId('chart');
  expect(screen.queryByRole('button', { name: 'Select time range' })).toBeNull();
});

it('sends bounded, count-free requests through the existing cursor query and holds bounds when paging', async () => {
  const request = vi.mocked(gql);
  request.mockResolvedValueOnce({ events: { results: [row('First source')], pagination: { hasMore: true }, endCursor: 'cursor-1' } });
  request.mockResolvedValueOnce({ events: { results: [row('Second source')], pagination: { hasMore: false }, endCursor: 'cursor-2' } });
  render(<LiveBoard definition={board()} reader={readDeviceEventPage} />);
  await screen.findByText('First source');
  vi.mocked(Date.now).mockReturnValue(now + hour);
  fireEvent.click(screen.getByRole('button', { name: 'Next page' }));
  await screen.findByText('Second source');
  expect(screen.queryByText('First source')).toBeNull();
  expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Next page' }).disabled).toBe(true);
  expect(hub.subscribeWidget).not.toHaveBeenCalled();
  expect(request.mock.calls.map(([area, document, variables]) => [area, String(document), variables])).toEqual(
    [undefined, 'cursor-1'].map((after) => [
      'event-management', expect.stringContaining('events(criteria: $criteria, after: $after)'),
      { criteria: {
        deviceToken: 'tank', startTime: iso(now - hour), endTime: iso(now), pageSize: 50, pageNumber: 1, includeTotal: false,
      }, after },
    ]),
  );
});

it('shows errors and refuses a missing or invalid device without asking for an unfiltered page', async () => {
  const reader = vi.fn<EventPageReader>(async () => { throw new Error('forbidden'); });
  const definition = board();
  const tree = (token?: string) => <DashboardRenderer definition={definition} hub={hub} registry={registry} bindings={bindings(token)} readEventPage={reader} />;
  const { rerender } = render(tree());
  expect(await screen.findByText('Select a device to see its events.')).toBeDefined();
  expect(reader).not.toHaveBeenCalled();
  rerender(tree('tank'));
  expect((await screen.findByRole('alert')).textContent).toContain('Could not load this event page');
  expect(screen.queryByText('No events in this window.')).toBeNull();
  await expect(readDeviceEventPage({ deviceToken: '', startTime: iso(fromMs), endTime: iso(toMs) }, () => true)).rejects.toThrow();
  expect(gql).not.toHaveBeenCalled();
});

it.each([
  { results: [], hasMore: true, endCursor: null },
  { results: [row('Available row')], hasMore: null, endCursor: null },
  { results: Array.from({ length: 51 }, (_, i) => row(`Event ${i}`)), hasMore: false, endCursor: 'oversized' },
])('labels an incomplete page without showing an empty state or exceeding its bound', async (page) => {
  render(<LiveBoard definition={board()} reader={async () => page} />);
  await screen.findByText(/This event page is incomplete/);
  expect(screen.queryByText('No events in this window.')).toBeNull();
  expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Next page' }).disabled).toBe(true);
  const log = screen.getByRole('region', { name: 'Event log' });
  expect(within(log).queryAllByRole('row').length).toBeLessThanOrEqual(51);
});

it('ignores a late result from the previous selected device', async () => {
  let resolveOld!: (page: DeviceEventPage) => void;
  let ownsOld!: () => boolean;
  const reader = vi.fn<EventPageReader>(({ deviceToken }, ownsRequest) => {
    if (deviceToken === 'old') {
      ownsOld = ownsRequest;
      return new Promise((resolve) => { resolveOld = resolve; });
    }
    return Promise.resolve({ ...noPage, results: [row('New device source')] });
  });
  const definition = board();
  const tree = (token: string) => <DashboardRenderer definition={definition} hub={hub} registry={registry}
    bindings={bindings(token)} readEventPage={reader} />;
  const { rerender } = render(tree('old'));
  await screen.findByText('Loading events…');
  rerender(tree('new'));
  await screen.findByText('New device source');
  expect(ownsOld()).toBe(false);
  await act(async () => resolveOld({ ...noPage, results: [row('Old device source')] }));
  expect(screen.queryByText('Old device source')).toBeNull();
  expect(screen.getByText('New device source')).toBeDefined();
});

it('explains the unavailable capability on a legacy host', async () => {
  render(<LiveBoard definition={board()} />);
  await screen.findByText('Event history is unavailable in this viewer.');
  expect(gql).not.toHaveBeenCalled();
});
