// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  addWidget, parseDashboardDefinition, UNKNOWN_WIDGET_TYPE,
  type DatasourceSelector, type MeasurementSample, type TimeRangeState, type WidgetDataSource,
} from '@devicechain/dashboards';
import { createWidgetRegistry, WidgetTimeRangeProvider, WidgetTimeZoneProvider } from '@devicechain/widget-sdk';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import { ConnectedWidget } from './connected-widget';
import { correlationChartStrings } from './widgets/correlation-chart-strings';
import { correlationChartWidget } from './widgets/distribution-registration';

const registry = createWidgetRegistry([correlationChartWidget]);
const toMs = Date.parse('2026-10-14T06:00:00Z');
const past: TimeRangeState = { spanSeconds: 3600, paused: true, pausedAt: toMs, absolute: { fromMs: toMs - 3_600_000, toMs } };
const pump: DatasourceSelector = { kind: 'device', deviceToken: 'p1', measurements: [] };
const group: DatasourceSelector = { kind: 'fleet', target: { kind: 'group', token: 'pumps' }, measurements: [] };
const words = correlationChartStrings('en');

const bucket = (name: string, minute: number, avg: number) => ({
  name, bucketStart: new Date(toMs - 3_600_000 + minute * 60_000).toISOString(), avg, min: avg, max: avg, sum: avg, count: 1,
});
const reading = (deviceToken: string, name: string, value: number, secondsBefore: number): MeasurementSample => ({
  id: `${deviceToken}${name}`, deviceToken, eventType: 2, occurredTime: new Date(toMs - secondsBefore * 1000).toISOString(), name, value, classifier: null,
});

function source(overrides: Partial<WidgetDataSource> = {}) {
  return {
    isDatasourceAvailable: async () => true,
    subscribeWidget: vi.fn(() => () => {}), subscribeAlarms: vi.fn(() => () => {}),
    subscribeCommands: vi.fn(() => () => {}), subscribeLocations: vi.fn(() => () => {}),
    now: () => toMs,
    readMembers: vi.fn(async () => ({ members: ['p1', 'p2', 'p3'].map((token) => ({ token, name: `Pump ${token.slice(1)}` })), total: 3, unbound: false })),
    bucketMeasurements: vi.fn(async () => [bucket('flow', 0, 5), bucket('pressure', 0, 50), bucket('flow', 1, 3), bucket('pressure', 1, 40), bucket('flow', 2, 9)]),
    latestMeasurements: vi.fn(async (token: string) => [reading(token, 'flow', Number(token.slice(1)), 10), reading(token, 'pressure', 9, 130)]),
    ...overrides,
  } satisfies WidgetDataSource;
}

function mount(hub: WidgetDataSource, datasource: DatasourceSelector, options: Record<string, unknown> = {}, range = past) {
  const { definition } = addWidget(parseDashboardDefinition({ schemaVersion: 2, widgets: [] }), correlationChartWidget.descriptor);
  const saved = JSON.parse(JSON.stringify(definition));
  Object.assign(saved.widgets[0], { datasource, options: { xMeasurement: 'flow', yMeasurement: 'pressure', ...options } });
  const [widget] = parseDashboardDefinition(saved, { catalog: registry.catalog }).widgets;
  if (widget.type === UNKNOWN_WIDGET_TYPE) throw new Error('The saved chart did not resolve');
  return render(
    <WidgetTimeZoneProvider timeZone="UTC">
      <WidgetTimeRangeProvider range={range}><ConnectedWidget hub={hub} widget={widget} registry={registry} /></WidgetTimeRangeProvider>
    </WidgetTimeZoneProvider>,
  );
}
const dots = () => document.querySelectorAll('[data-point]');

beforeEach(() => { document.documentElement.lang = 'en'; });
afterEach(() => { cleanup(); document.documentElement.lang = ''; });

it('draws one device as the averages of both measurements per bucket, and says so', async () => {
  const hub = source();
  mount(hub, pump);
  expect(await screen.findByText(/Each point is one .* bucket.*left out: 1\.$/)).toBeTruthy();
  expect(dots()).toHaveLength(2);
  expect(hub.bucketMeasurements).toHaveBeenCalledExactlyOnceWith({ ...pump, measurements: ['flow', 'pressure'] },
    expect.objectContaining({ startTime: '2026-10-14T05:00:00.000Z' }));
  expect(hub.latestMeasurements).not.toHaveBeenCalled();
});

it('takes its axes from two measurements on the data source when the options name none', async () => {
  const hub = source();
  mount(hub, { ...pump, measurements: ['flow', 'pressure'] } as DatasourceSelector, { xMeasurement: undefined, yMeasurement: undefined });
  expect(await screen.findByRole('region', { name: 'pressure / flow' })).toBeTruthy();
});

it('draws many devices by their latest readings inside the range, and says how far apart they are', async () => {
  const hub = source({ latestMeasurements: vi.fn(async (token: string) => token === 'p3'
    ? [reading(token, 'flow', 1, 10), reading(token, 'pressure', 1, 7200)] : [reading(token, 'flow', 1, 10), reading(token, 'pressure', 9, 130)]) });
  mount(hub, group);
  expect(await screen.findByText(/latest reading of each measurement\. .* up to 2m apart\. .*left out: 1\.$/)).toBeTruthy();
  expect(dots()).toHaveLength(2);
  expect(hub.latestMeasurements).toHaveBeenCalledWith('p1', ['flow', 'pressure'], { startTime: '2026-10-14T05:00:00.000Z', endTime: '2026-10-14T06:00:00.000Z' });
});

it('asks a live board for the current readings, not for a search of the range', async () => {
  const hub = source();
  mount(hub, group, {}, { spanSeconds: 3600, paused: false });
  await screen.findByRole('region');
  expect(hub.latestMeasurements).toHaveBeenCalledWith('p1', ['flow', 'pressure'], undefined);
});

it('bounds the devices and counts those it leaves out or cannot read', async () => {
  const hub = source({ latestMeasurements: vi.fn(async (token: string) => { if (token === 'p2') throw new Error('down'); return [reading(token, 'flow', 1, 10), reading(token, 'pressure', 9, 10)]; }) });
  mount(hub, group, { maxDevices: 2 });
  expect(await screen.findByText(/could not be read: 1\. Showing 2 of 3 devices\.$/)).toBeTruthy();
  expect(hub.latestMeasurements).toHaveBeenCalledTimes(2);
});

it('reads a point out by pointer and arrow key, and shows them all as a table', async () => {
  mount(source(), pump, { xUnit: 'L/min', yUnit: 'bar' });
  const region = await screen.findByRole('region');
  fireEvent.keyDown(region, { key: 'ArrowRight' });
  expect(screen.getByText(/5:01:00.* · flow 3 L\/min · pressure 40 bar$/)).toBeTruthy();
  fireEvent.keyDown(region, { key: 'ArrowRight' });
  expect(screen.getByText(/ · flow 5 L\/min · pressure 50 bar$/)).toBeTruthy();
  fireEvent.click(dots()[0]!);
  expect(screen.getByText(/ · flow 3 L\/min/)).toBeTruthy();
  fireEvent.click(screen.getByRole('button', { name: words.showTable }));
  const rows = within(screen.getByRole('table')).getAllByRole('row').slice(1);
  // In the table a device's buckets run in time.
  expect(rows.map((row) => within(row).getAllByRole('cell').map((c) => c.textContent))).toEqual([['5 L/min', '50 bar'], ['3 L/min', '40 bar']]);
  expect(dots()).toHaveLength(0);
});

it.each([
  [words.noPairs, pump, { bucketMeasurements: vi.fn(async () => [bucket('flow', 0, 5)]) }],
  [words.noPairs, group, { latestMeasurements: vi.fn(async () => []) }],
  ['The chosen source has no devices.', group, { readMembers: vi.fn(async () => ({ members: [], total: 0, unbound: false })) }],
  ['The readings could not be loaded.', group, { latestMeasurements: vi.fn(async () => { throw new Error('down'); }) }],
  [words.unsupported, group, { latestMeasurements: undefined }],
  [words.unsupported, pump, { bucketMeasurements: undefined }],
] as Array<[string, DatasourceSelector, Partial<WidgetDataSource>]>)('says "%s" in place of a chart', async (text, datasource, overrides) => {
  mount(source(overrides), datasource);
  expect(await screen.findByText(text)).toBeTruthy();
  expect(dots()).toHaveLength(0);
});

it('asks for both axes before it reads anything', async () => {
  const hub = source();
  mount(hub, { ...pump, measurements: ['flow'] } as DatasourceSelector, { yMeasurement: undefined });
  expect(await screen.findByText(words.chooseMeasurements)).toBeTruthy();
  expect(hub.bucketMeasurements).not.toHaveBeenCalled();
});

it('speaks every language the widgets carry', () => {
  for (const language of ['es', 'zh-CN', 'de']) {
    for (const key of Object.keys(words) as Array<keyof typeof words>) {
      expect(String(correlationChartStrings(language)[key]), `${language}.${key}`).not.toBe(String(words[key]));
    }
  }
  expect(correlationChartStrings('de').apart('2m')).toBe('Die beiden Messwerte eines Geräts liegen bis zu 2m auseinander.');
});
