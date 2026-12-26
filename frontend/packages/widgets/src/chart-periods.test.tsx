// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { GraphQLRequestError } from '@devicechain/client';
import { parseDashboardDefinition, type DashboardDefinition, type HistoryWindow, type MeasurementBucket, type WidgetDataSource } from '@devicechain/dashboards';
import { createBoardExport } from '@devicechain/widget-sdk';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, expect, it, vi } from 'vitest';
import { aggregateStrings } from './aggregate-strings';
import { deadline, PERIOD_DEADLINE_MS } from './chart-period-feed';

import { DashboardRenderer } from './dashboard-renderer';

type Point = [number, number | null, number?, boolean?];
type PlotOption = {
  animation: boolean;
  series: Array<{ type: string; name: string; data: Point[]; areaStyle?: object; markArea?: object; barMinHeight?: number }>;
  tooltip: { formatter: (rows: Array<{ seriesIndex: number; value: Point }>) => string };
};
const chart = vi.hoisted(() => vi.fn());
vi.mock('@devicechain/widget-sdk/echarts', async (original) => ({
  ...await original<typeof import('@devicechain/widget-sdk/echarts')>(),
  EChart: (props: object) => { chart(props); return <div data-testid="chart" />; },
}));

const DAY = 86_400_000;
const start = Date.parse('2026-11-01T00:00:00Z');
const end = start + 7 * DAY;
const iso = (at: number) => new Date(at).toISOString();
const timeRange = { spanSeconds: 7 * 86_400, paused: true, pausedAt: end };
const ds = { kind: 'device' as const, deviceToken: 'meter-1', measurements: ['meter'] };

const board = (options: Record<string, unknown>): DashboardDefinition => ({
  schemaVersion: 3,
  title: 'Meter',
  canvas: { grid: { columns: 12, minCellSize: 56, gutter: 8, padding: 0 }, sizing: 'fill', breakpoints: { base: 0 } },
  widgets: [{
    id: 'chart', type: 'timeseries-chart', datasource: ds, options: { title: 'Meter history', ...options },
    layout: { base: { mode: 'grid', col: 0, row: 0, cols: 8, rows: 5 } },
  }],
});
const daily = (first: number, values: Array<number | null>): MeasurementBucket[] => values.flatMap((sum, i) =>
  sum === null ? [] : [{ name: 'meter', bucketStart: iso(first + DAY * i), avg: sum / 2, min: sum / 2, max: sum / 2, sum, count: 2 }]);
const mount = (
  options: Record<string, unknown>,
  read: (window: HistoryWindow) => MeasurementBucket[] | Promise<MeasurementBucket[]>,
  range = timeRange,
  extra: Partial<WidgetDataSource> = {},
) => {
  const bucketMeasurements = vi.fn<NonNullable<WidgetDataSource['bucketMeasurements']>>(async (_ds, window) => await read(window));
  const hub: WidgetDataSource = {
    bucketMeasurements,
    now: () => end,
    isDatasourceAvailable: async () => true,
    subscribeWidget: vi.fn(() => () => {}),
    subscribeAlarms: vi.fn(() => () => {}),
    subscribeCommands: vi.fn(() => () => {}),
    subscribeLocations: () => () => {},
    ...extra,
  };
  const evidence = createBoardExport();
  const view = render(<evidence.Provider>
    <DashboardRenderer definition={board(options)} hub={hub} timeRange={range} timeZone="America/New_York" />
  </evidence.Provider>);
  return { hub, bucketMeasurements, evidence, ...view };
};
const plot = (): PlotOption => chart.mock.lastCall![0].option;
const sums = { seriesType: 'bar', bucketStatistic: 'sum', bucketResolution: '86400' };

afterEach(() => { cleanup(); chart.mockClear(); vi.restoreAllMocks(); });

it('keeps the stored Buildingpulse chart on its original line and measurement stream', async () => {
  const fixture = join(import.meta.dirname, '../../../testdata/sim-dashboards/bp-dashboard.json');
  const definition = parseDashboardDefinition(JSON.parse(readFileSync(fixture, 'utf8')));
  const stored = definition.widgets.find((widget) => widget.id === 'w-chart')!;
  const time = iso(end - 60_000);
  const hub: WidgetDataSource = {
    now: () => end,
    isDatasourceAvailable: async () => true,
    subscribeWidget: (_ds, sink) => {
      sink.next({ id: 'one', deviceToken: 'meter-1', eventType: 0, classifier: null, name: 'temperature', value: 22, occurredTime: time });
      return () => {};
    },
    subscribeAlarms: () => () => {},
    subscribeCommands: () => () => {},
    subscribeLocations: () => () => {},
    bucketMeasurements: vi.fn(async () => []),
  };
  render(<DashboardRenderer definition={{ ...definition, widgets: [stored] }} hub={hub} seedHistory={false}
    bindings={{ selectedThermostat: { kind: 'device', deviceToken: 'meter-1' } }} />);
  await waitFor(() => expect(plot().series).toMatchObject([{ type: 'line', name: 'temperature', data: [[time, 22]] }]));
  expect(hub.bucketMeasurements).not.toHaveBeenCalled();
  expect(chart.mock.lastCall![0].exportImage).toBeUndefined();
  expect(screen.queryByRole('list', { name: 'Chart periods' })).toBeNull();
});

it('plots seven daily sums as seven bars and keeps thresholds on the value axis', async () => {
  const values = [6, 4, 0, 20, 9, 5, 3];
  const { bucketMeasurements, hub } = mount(
    { ...sums, thresholds: [{ value: 5, level: 'warning' }], markAlarms: true, markCommands: true, timeBrush: true },
    () => daily(start, values),
  );
  await screen.findByTestId('chart', {}, { timeout: 10_000 });
  expect(bucketMeasurements.mock.calls).toEqual([[ds, {
    startTime: iso(start), endTime: '2026-11-07T23:59:59.999999Z', intervalSeconds: 86400,
  }]]);
  expect(plot().animation).toBe(false);
  expect(plot().series).toHaveLength(1);
  const series = plot().series[0];
  expect(series).toMatchObject({ type: 'bar', barMinHeight: 2, markArea: expect.any(Object) });
  expect(series.data.map((point) => point[1])).toEqual(values);
  expect(hub.subscribeWidget).not.toHaveBeenCalled();
  expect(hub.subscribeAlarms).not.toHaveBeenCalled();
  expect(hub.subscribeCommands).not.toHaveBeenCalled();
  expect(screen.getByText(/time brush.*unavailable/)).toBeDefined();
});

it('says that note markers are not drawn over time buckets', async () => {
  mount({ ...sums, markNotes: true }, () => daily(start, [6]));
  expect(await screen.findByText(/command and note markers.*unavailable/, {}, { timeout: 10_000 })).toBeDefined();
});

it('keeps a missing bucket distinct from zero in the plot, the keyboard readout and CSV', async () => {
  const { evidence, container } = mount(sums, () => daily(start, [0, null, 12, 2, 5, 5, 3]));
  await screen.findByTestId('chart');
  expect(plot().series[0].data.map((point) => point[1])).toEqual([0, 12, 2, 5, 5, 3]);
  expect(screen.getByText(/Some buckets have no readings/)).toBeDefined();
  fireEvent.click(screen.getByText('Bucket values'));
  fireEvent.click(screen.getByText('Current period · meter'));
  const slider = screen.getByRole('slider', { name: 'Bucket' });
  expect(slider.getAttribute('aria-valuetext')).toMatch(/ · 0$/);
  fireEvent.keyDown(slider, { key: 'ArrowRight' });
  expect(slider.getAttribute('aria-valuetext')).toMatch(/ · No reading$/);
  const frame = container.querySelector('[data-widget-body]')!.parentElement!;
  vi.spyOn(frame, 'getClientRects').mockReturnValue([new DOMRect(0, 0, 100, 100)] as unknown as DOMRectList);
  const download = await evidence.capture('Meter');
  expect(chart.mock.lastCall![0].exportImage).toBe(false);
  expect(download.files).toHaveLength(1);
  expect(download.files[0].name).toMatch(/\.csv$/);
  expect(download.files[0].data).toEqual(expect.stringContaining(',0,Sum'));
  expect(download.files[0].data).toEqual(expect.stringContaining('Some buckets have no readings'));
  expect(download.files[0].data).not.toEqual(expect.stringContaining('2026-11-02T00:00:00.000Z,'));
});

it('aligns a previous-period area by exactly the board span across a DST change', async () => {
  const { bucketMeasurements } = mount(
    { ...sums, seriesType: 'area', compareTo: 'previousPeriod' },
    (window) => daily(Date.parse(window.startTime), [1, 2, 3, 4, 5, 6, 7]),
  );
  await screen.findByTestId('chart');
  const windows = bucketMeasurements.mock.calls.map(([, window]) => window);
  expect(windows).toEqual([
    { startTime: iso(start), endTime: '2026-11-07T23:59:59.999999Z', intervalSeconds: 86400 },
    { startTime: iso(start - 7 * DAY), endTime: '2026-10-31T23:59:59.999999Z', intervalSeconds: 86400 },
  ]);
  const [current, earlier] = plot().series;
  expect(current.areaStyle).toBeDefined();
  expect(earlier.areaStyle).toBeDefined();
  expect(earlier.data.map(([at]) => at)).toEqual(current.data.map(([at]) => at));
  expect(earlier.data[0][2]).toBe(start - 7 * DAY);
  const legend = screen.getByRole('list', { name: 'Chart periods' });
  const [currentLabel, earlierLabel] = within(legend).getAllByRole('listitem');
  expect(currentLabel.getAttribute('aria-label')).toContain('EST');
  expect(earlierLabel.getAttribute('aria-label')).toContain('EDT');
  const tooltip = plot().tooltip.formatter([{ seriesIndex: 1, value: earlier.data[0] }]);
  expect(tooltip).toContain('Earlier period');
  expect(tooltip).toContain('EDT');
});

it('assigns each reading around a sub-minute pause boundary to exactly one rollup window', async () => {
  const boundary = start + 9 * 3_600_000;
  const readings = [[boundary - 1, 3], [boundary, 5], [boundary + 40_000, 7]];
  const { bucketMeasurements, evidence, container } = mount(
    { seriesType: 'bar', compareTo: 'previousPeriod', bucketStatistic: 'sum', bucketResolution: '60' },
    (window) => {
      // The minute rollup filters its base buckets by flooring both inclusive query bounds.
      const minute = (at: number) => Math.floor(at / 60_000) * 60_000;
      const totals = new Map<number, { sum: number; count: number }>();
      for (const [at, value] of readings) {
        const bucket = minute(at);
        if (bucket >= minute(Date.parse(window.startTime)) && bucket <= minute(Date.parse(window.endTime))) {
          const { sum, count } = totals.get(bucket) ?? { sum: 0, count: 0 };
          totals.set(bucket, { sum: sum + value, count: count + 1 });
        }
      }
      return [...totals].map(([at, { sum, count }]) => ({ name: 'meter', bucketStart: iso(at), sum, count, avg: sum / count }));
    },
    { spanSeconds: 3600, paused: true, pausedAt: boundary + 3_630_000 },
  );
  await screen.findByTestId('chart');
  const frame = container.querySelector('[data-widget-body]')!.parentElement!;
  vi.spyOn(frame, 'getClientRects').mockReturnValue([new DOMRect(0, 0, 100, 100)] as unknown as DOMRectList);
  const csv = (await evidence.capture('Meter')).files[0].data;
  expect(csv).toMatch(/Current period[^\n]+,12(?:,|\r?\n)/);
  expect(csv).toMatch(/Earlier period[^\n]+,3(?:,|\r?\n|$)/);
  expect(csv).not.toMatch(/Earlier period[^\n]+,12(?:,|\r?\n|$)/);
  const [current, earlier] = bucketMeasurements.mock.calls.map(([, window]) => window);
  expect([Date.parse(current.startTime), Date.parse(earlier.endTime)]).toEqual([boundary, boundary - 1]);
  expect(screen.getByText(/whole-minute/)).toBeTruthy();
});

it.each([['dayAgo', 1], ['weekAgo', 7]])('reads %s by its exact elapsed offset', async (compareTo, days) => {
  const { bucketMeasurements } = mount({ ...sums, compareTo }, (window) => daily(Date.parse(window.startTime), [1]),
    { spanSeconds: 86_400, paused: true, pausedAt: start + DAY });
  await screen.findByTestId('chart');
  expect(bucketMeasurements.mock.calls[1][1].startTime).toBe(iso(start - days * DAY));
});

it('reads only the current period when the comparison windows would overlap', async () => {
  const { bucketMeasurements } = mount({ ...sums, compareTo: 'dayAgo' }, () => daily(start, [1]));
  await screen.findByTestId('chart');
  expect(bucketMeasurements).toHaveBeenCalledTimes(1);
  expect(screen.getByText(/without overlap/)).toBeTruthy();
});

const capped = new GraphQLRequestError('Too many buckets', 200, [{ message: 'Too many buckets', extensions: { code: 'LIMIT_EXCEEDED' } }]);
it.each([
  { response: [], message: 'No readings in this period.' },
  { response: capped, message: /Read limit exceeded/ },
  { response: new Error('timed out'), message: 'Could not read this period.' },
  { response: daily(start - 7 * DAY, [1]).map((row) => ({ ...row, sum: undefined })), message: 'Could not read this period.' },
])('explains an unavailable baseline ($response) without drawing values for it', async ({ response, message }) => {
  mount({ ...sums, compareTo: 'previousPeriod' }, (window) => {
    if (window.startTime === iso(start)) return daily(start, [1, 2, 3, 4, 5, 6, 7]);
    if (response instanceof Error) throw response;
    return response;
  });
  const note = await screen.findByText(message);
  expect(note.closest('[role="status"]')?.textContent).toContain('Earlier period');
  expect(plot().series.map((s) => s.name)).toEqual(['Current period · meter']);
});

it('labels a sparse baseline and breaks an area at a missing bucket without inserting a zero', async () => {
  mount({ ...sums, seriesType: 'area', compareTo: 'previousPeriod' }, (window) =>
    window.startTime === iso(start) ? daily(start, [1, 2, 3, 4, 5, 6, 7]) : daily(start - 7 * DAY, [3, null, 0]));
  const note = await screen.findByText(/Some buckets have no readings/);
  expect(note.closest('[role="status"]')?.textContent).toContain('Earlier period');
  expect(plot().series[1].data.map((point) => point[1])).toEqual([3, null, 0]);
});

it('shows a rejected current read even when the baseline returned data', async () => {
  mount({ ...sums, compareTo: 'previousPeriod' }, (window) => {
    if (window.startTime === iso(start)) throw capped;
    return daily(start - 7 * DAY, [1, 2, 3, 4, 5, 6, 7]);
  });
  const note = await screen.findByText(/Read limit exceeded/);
  expect(note.closest('[role="status"]')?.textContent).toContain('Current period');
  await waitFor(() => expect(screen.queryByTestId('chart')).toBeNull());
});

it('marks the buckets the window cuts as partial in the plot, the readout and CSV', async () => {
  const cutEnd = end - 10 * 3_600_000;
  const { evidence, container } = mount(sums, () => daily(start - DAY, [1, 2, 3, 4, 5, 6, 7, 8]),
    { spanSeconds: 7 * 86_400, paused: true, pausedAt: cutEnd });
  await screen.findByTestId('chart');
  const data = plot().series[0].data as unknown as Array<Point | { value: Point }>;
  const flags = data.map((item) => (Array.isArray(item) ? item[3] : item.value[3]));
  expect(flags).toEqual([true, false, false, false, false, false, false, true]);
  const first = data[0] as { value: Point };
  expect(plot().tooltip.formatter([{ seriesIndex: 0, value: first.value }])).toContain('partial bucket');
  expect(screen.getByText(/first or last bucket is cut/)).toBeDefined();
  fireEvent.click(screen.getByText('Bucket values'));
  fireEvent.click(screen.getByText('Current period · meter'));
  expect(screen.getByRole('slider', { name: 'Bucket' }).getAttribute('aria-valuetext')).toMatch(/ · 1 · partial bucket$/);
  const frame = container.querySelector('[data-widget-body]')!.parentElement!;
  vi.spyOn(frame, 'getClientRects').mockReturnValue([new DOMRect(0, 0, 100, 100)] as unknown as DOMRectList);
  const download = await evidence.capture('Meter');
  expect(download.files[0].data).toEqual(expect.stringContaining('partial bucket'));
});

it.each([23, 25])('shows no earlier period when a %i-hour board shift is not a whole number of daily buckets', async (hours) => {
  const { bucketMeasurements } = mount({ ...sums, compareTo: 'previousPeriod' }, (window) => daily(Date.parse(window.startTime), [1]),
    { spanSeconds: hours * 3600, paused: true, pausedAt: end });
  await screen.findByTestId('chart');
  expect(bucketMeasurements).toHaveBeenCalledTimes(1);
  expect(plot().series).toHaveLength(1);
  expect(screen.getByText(/not a whole number of buckets/)).toBeDefined();
});

it('keeps one pair of reads in flight and merges the ticks between them', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  deadline.ms = 3_600_000;
  try {
    let release: () => void = () => {};
    const { bucketMeasurements } = mount(sums, () => new Promise<MeasurementBucket[]>((resolve) => { release = () => resolve([]); }),
      { spanSeconds: 7 * 86_400, paused: false } as typeof timeRange);
    await vi.advanceTimersByTimeAsync(0);
    for (let i = 0; i < 5; i++) await vi.advanceTimersByTimeAsync(300_000);
    expect(bucketMeasurements).toHaveBeenCalledTimes(1);
    release();
    await vi.advanceTimersByTimeAsync(0);
    expect(bucketMeasurements).toHaveBeenCalledTimes(2);
  } finally { vi.useRealTimers(); deadline.ms = PERIOD_DEADLINE_MS; }
});

it('turns a baseline that never answers into a visible failure while the current period still draws', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  try {
    mount({ ...sums, compareTo: 'previousPeriod' }, (window) => Date.parse(window.startTime) < start
      ? new Promise<MeasurementBucket[]>(() => {}) : daily(start, [1, 2, 3, 4, 5, 6, 7]));
    await vi.advanceTimersByTimeAsync(PERIOD_DEADLINE_MS + 1_000);
    await screen.findByText(/took too long/);
    expect(plot().series[0].data.length).toBe(7);
  } finally { vi.useRealTimers(); }
});

it('names the statistics in German', () => {
  expect(aggregateStrings('de-DE').stats.sum).toBe('Summe');
  expect(aggregateStrings('de').loading).toBe('Wird geladen');
});

it('puts the comparison ranges on one line with full accessible dates and board-zone hour ticks', async () => {
  const { container } = mount({ ...sums, compareTo: 'previousPeriod', bucketResolution: '3600' }, (window) =>
    daily(Date.parse(window.startTime), [6, 4, 2, 2, 2, 2, 2]));
  await screen.findByTestId('chart');
  const summary = container.querySelector<HTMLElement>('[data-period-summary]')!;
  expect(summary.style.whiteSpace).toBe('nowrap');
  expect(summary.getAttribute('aria-description')).toContain('Sum · 1h');
  expect(summary.getAttribute('aria-description')).toMatch(/Current period.*EST.*Earlier period.*EDT/);
  const full = screen.getByRole('list', { name: 'Chart periods' });
  expect(within(full).getAllByRole('listitem').map((item) => item.getAttribute('aria-label'))).toEqual([
    expect.stringContaining('EST'), expect.stringContaining('EDT'),
  ]);
  const option = plot() as PlotOption & { xAxis: { axisLabel: { formatter: (at: number) => string } } };
  expect(option.xAxis.axisLabel.formatter(start)).toBe('Oct 31, 8:00 PM');
});

it('uses loaded measurement names for the comparison legend while tooltips retain keys', async () => {
  const { hub, bucketMeasurements } = mount({ ...sums, compareTo: 'previousPeriod' }, (window) =>
    daily(Date.parse(window.startTime), [2]).map((row) => ({
      ...row, ...(window.startTime === iso(start) ? { displayName: 'Electricity use' } : {}),
    })));
  await screen.findByTestId('chart');
  const option = plot() as PlotOption & { legend: { formatter: (key: string) => string } };
  const current = option.series[0];
  expect(option.legend.formatter(current.name)).toBe('Current period · Electricity use');
  expect(option.tooltip.formatter([{ seriesIndex: 0, value: current.data[0] }])).toContain('Electricity use (meter)');
  expect(option.legend.formatter(option.series[1].name)).toBe('Earlier period · Electricity use');
  expect(bucketMeasurements).toHaveBeenCalledTimes(2);
  expect(hub.subscribeWidget).not.toHaveBeenCalled();
});

it('names a comparison legend from the device profile, and by its key until or unless it can', async () => {
  const read = (window: HistoryWindow) => daily(Date.parse(window.startTime), [2]);
  const legend = () => (plot() as PlotOption & { legend: { formatter: (key: string) => string } }).legend.formatter(plot().series[1].name);
  let answer!: (names: ReadonlyMap<string, string>) => void;
  const metricNamesForDevice = vi.fn(() => new Promise<ReadonlyMap<string, string>>((resolve) => { answer = resolve; }));
  mount({ ...sums, compareTo: 'previousPeriod' }, read, timeRange, { metricNamesForDevice });
  await screen.findByTestId('chart');
  expect(legend()).toBe('Earlier period · meter');
  answer(new Map([['meter', 'Electricity use']]));
  await waitFor(() => expect(legend()).toBe('Earlier period · Electricity use'));
  expect(metricNamesForDevice.mock.calls).toEqual([['meter-1']]);
  cleanup();
  mount({ ...sums, compareTo: 'previousPeriod' }, read, timeRange, { metricNamesForDevice: async () => new Map() });
  await screen.findByTestId('chart');
  expect(legend()).toBe('Earlier period · meter');
});
