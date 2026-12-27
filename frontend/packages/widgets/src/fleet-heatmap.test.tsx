// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  addWidget, parseDashboardDefinition, serializeDefinition, UNKNOWN_WIDGET_TYPE,
  type DatasourceSelector, type MeasurementBucket, type MemberRoster, type TimeRangeState, type WidgetDataSource,
} from '@devicechain/dashboards';
import { GraphQLRequestError } from '@devicechain/client';
import { createWidgetRegistry, WidgetTimeRangeProvider, WidgetTimeZoneProvider } from '@devicechain/widget-sdk';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import { createBuiltinWidgetRegistry } from './builtin-registry';
import { ConnectedWidget } from './connected-widget';
import { fleetHeatmapWidget } from './widgets/distribution-registration';
import { fleetHeatmapStrings } from './widgets/fleet-heatmap-strings';

const registry = createWidgetRegistry([fleetHeatmapWidget]);
const toMs = Date.parse('2026-10-14T06:00:00Z');
const fromMs = toMs - 6 * 3_600_000;
const past: TimeRangeState = { spanSeconds: 21_600, paused: true, pausedAt: toMs, absolute: { fromMs, toMs } };
const group: DatasourceSelector = { kind: 'fleet', target: { kind: 'group', token: 'pumps' }, measurements: [] };

const roster = (n: number, total = n): MemberRoster => ({
  members: Array.from({ length: n }, (_, i) => ({ token: `p${i + 1}`, name: `Pump ${i + 1}` })), total, unbound: false,
});
// One bucket an hour into the window: the device's number, or what `value` gives.
const buckets = (token: string, value = Number(token.slice(1))): MeasurementBucket[] =>
  [{ name: 'flow', bucketStart: '2026-10-14T01:00:00Z', avg: value, min: value - 1, max: value + 1, sum: value * 2, count: 2 }];
const tokenOf = (ds: DatasourceSelector) => (ds as { deviceToken: string }).deviceToken;

function source(overrides: Partial<WidgetDataSource> = {}) {
  return {
    isDatasourceAvailable: async () => true,
    subscribeWidget: vi.fn(() => () => {}), subscribeAlarms: vi.fn(() => () => {}),
    subscribeCommands: vi.fn(() => () => {}), subscribeLocations: vi.fn(() => () => {}),
    readMembers: vi.fn(async () => roster(3)),
    bucketMeasurements: vi.fn(async (ds: DatasourceSelector) => buckets(tokenOf(ds))),
    ...overrides,
  } satisfies WidgetDataSource;
}

function mount(hub: WidgetDataSource, { options = { measurement: 'flow' } as Record<string, unknown>, datasource = group as DatasourceSelector, range = past } = {}) {
  const { definition } = addWidget(parseDashboardDefinition({ schemaVersion: 2, widgets: [] }), fleetHeatmapWidget.descriptor);
  const saved = JSON.parse(JSON.stringify(definition));
  saved.widgets[0].datasource = datasource;
  saved.widgets[0].options = options;
  const [widget] = parseDashboardDefinition(saved, { catalog: registry.catalog }).widgets;
  if (widget.type === UNKNOWN_WIDGET_TYPE) throw new Error('The saved heat map did not resolve');
  const tree = (at: TimeRangeState) => (
    <WidgetTimeZoneProvider timeZone="UTC">
      <WidgetTimeRangeProvider range={at}><ConnectedWidget hub={hub} widget={widget} registry={registry} /></WidgetTimeRangeProvider>
    </WidgetTimeZoneProvider>
  );
  const view = render(tree(range));
  return { ...view, setRange: (next: TimeRangeState) => view.rerender(tree(next)) };
}

beforeEach(() => { document.documentElement.lang = 'en'; });
afterEach(() => { cleanup(); vi.useRealTimers(); document.documentElement.lang = ''; });

it('draws a row per device of a group and reads each device once, over the board range', async () => {
  const hub = source();
  mount(hub);
  const table = await screen.findByRole('table');
  expect(within(table).getAllByRole('rowheader').map((r) => r.textContent)).toEqual(['Pump 1', 'Pump 2', 'Pump 3']);
  const cells = (r: number) => within(within(table).getAllByRole('row')[r + 1]!).getAllByRole('cell');
  // Six hours is 36 ten-minute columns; 01:00 is the seventh.
  expect(cells(0)).toHaveLength(36);
  expect(cells(0).map((c) => c.getAttribute('aria-label')).filter((l) => l !== 'No reading')).toEqual(['1']);
  expect(cells(2)[6]!.getAttribute('aria-label')).toBe('3');
  expect(cells(0)[6]!.style.background).not.toBe(cells(2)[6]!.style.background);
  expect(cells(0)[5]!.style.background).toBe('');
  expect(hub.readMembers).toHaveBeenCalledExactlyOnceWith(group);
  expect(hub.bucketMeasurements).toHaveBeenCalledTimes(3);
  expect(hub.bucketMeasurements).toHaveBeenCalledWith({ kind: 'device', deviceToken: 'p1', measurements: ['flow'] },
    expect.objectContaining({ startTime: '2026-10-14T00:00:00.000Z', intervalSeconds: 600 }));
  expect(screen.queryByText(/Showing/)).toBeNull();
  // It shows the chosen window, so it does not carry the badge of a widget that cannot.
  expect(document.querySelector('[data-current-state-badge]')).toBeNull();
});

it('bounds the rows and says how many devices there are', async () => {
  const hub = source({ readMembers: vi.fn(async () => roster(30, 134)) });
  mount(hub, { options: { measurement: 'flow', maxRows: 4 } });
  expect(await screen.findByText('Showing 4 of 134 devices.')).toBeTruthy();
  expect(screen.getAllByRole('rowheader').map((r) => r.textContent)).toEqual(['Pump 1', 'Pump 2', 'Pump 3', 'Pump 4']);
  expect(hub.bucketMeasurements).toHaveBeenCalledTimes(4);
});

it('says which row it could not read and still draws the others', async () => {
  mount(source({ bucketMeasurements: vi.fn(async (ds) => { if (tokenOf(ds) === 'p2') throw new Error('down'); return buckets(tokenOf(ds)); }) }));
  expect(await screen.findByText('Devices that could not be read: 1.')).toBeTruthy();
  const row = screen.getByRole('rowheader', { name: 'Pump 2' }).closest('tr')!;
  expect(within(row).getAllByRole('cell').map((c) => c.textContent)).toEqual(['Could not be read']);
});

it.each([
  ['The readings could not be loaded.', { bucketMeasurements: vi.fn(async () => { throw new Error('down'); }) }],
  ['You do not have access to this data.', { readMembers: vi.fn(async () => { throw new GraphQLRequestError('no', 200, [{ message: 'forbidden: missing required authority' }]); }) }],
  ['The chosen source has no devices.', { readMembers: vi.fn(async () => roster(0)) }],
  ['No numeric readings', { bucketMeasurements: vi.fn(async () => []) }],
  [fleetHeatmapStrings('en').unsupported, { readMembers: undefined }],
] as Array<[string, Partial<WidgetDataSource>]>)('says "%s" in place of a picture', async (text, overrides) => {
  mount(source(overrides));
  expect(await screen.findByText(text)).toBeTruthy();
  expect(screen.queryByRole('table')).toBeNull();
});

it('asks for a source and a measurement before it reads anything', async () => {
  const hub = source();
  mount(hub, { datasource: { ...group, target: { kind: 'group', token: '' } } as DatasourceSelector });
  expect(await screen.findByText(fleetHeatmapStrings('en').chooseSource)).toBeTruthy();
  cleanup();
  mount(hub, { options: {} });
  expect(await screen.findByText('Choose one numeric measurement.')).toBeTruthy();
  expect(hub.readMembers).not.toHaveBeenCalled();
});

it('reads a cell out by pointer and by arrow key, with its device, time and unit', async () => {
  mount(source(), { options: { measurement: 'flow', unit: 'L/min', precision: 1, bucketStatistic: 'max' } });
  const table = await screen.findByRole('table');
  fireEvent.click(within(within(table).getAllByRole('row')[2]!).getAllByRole('cell')[6]!);
  expect(screen.getByText(/^Pump 2 · .*1:00.* · 3\.0 L\/min$/)).toBeTruthy();
  const region = screen.getByRole('region');
  fireEvent.keyDown(region, { key: 'ArrowDown' });
  expect(screen.getByText(/^Pump 3 · .* · 4\.0 L\/min$/)).toBeTruthy();
  fireEvent.keyDown(region, { key: 'ArrowRight' });
  expect(screen.getByText(/^Pump 3 · .* · No reading$/)).toBeTruthy();
});

it('prints the ends of the scale apart even when the values are close, and takes authored ends', async () => {
  const close = (ds: DatasourceSelector) => buckets(tokenOf(ds), 50 + Number(tokenOf(ds).slice(1)) / 100);
  mount(source({ bucketMeasurements: vi.fn(async (ds) => close(ds)) }), { options: { measurement: 'flow', precision: 0 } });
  await screen.findByRole('table');
  expect(screen.getByText(/50\.01/).textContent).toBe('50.0150.03');
  cleanup();
  mount(source(), { options: { measurement: 'flow', min: 0, max: 100 } });
  await screen.findByRole('table');
  expect(screen.getByText('0100')).toBeTruthy();
});

it('keeps the picture when a refresh fails, says how old it is, and drops it for another range', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: toMs });
  let down = false;
  const hub = source({ bucketMeasurements: vi.fn(async (ds: DatasourceSelector) => { if (down) throw new Error('down'); return buckets(tokenOf(ds)); }) });
  const view = mount(hub, { range: { spanSeconds: 21_600, paused: false } });
  await screen.findByRole('table');
  down = true;
  await act(() => vi.advanceTimersByTimeAsync(301_000));
  await waitFor(() => expect(screen.getByText(/The last refresh failed/)).toBeTruthy());
  expect(screen.getByRole('table')).toBeTruthy();
  view.setRange({ spanSeconds: 43_200, paused: false });
  expect(await screen.findByText('The readings could not be loaded.')).toBeTruthy();
  expect(screen.queryByRole('table')).toBeNull();
});

it('lets a slow read finish instead of starting it again at every refresh', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: toMs });
  let release!: () => void;
  const held = new Promise<void>((resolve) => { release = resolve; });
  const hub = source({ bucketMeasurements: vi.fn(async (ds: DatasourceSelector) => { await held; return buckets(tokenOf(ds)); }) });
  mount(hub, { range: { spanSeconds: 21_600, paused: false } });
  await waitFor(() => expect(hub.bucketMeasurements).toHaveBeenCalledTimes(3));
  await act(() => vi.advanceTimersByTimeAsync(700_000));
  expect(hub.bucketMeasurements).toHaveBeenCalledTimes(3);
  await act(async () => release());
  expect(await screen.findByRole('table')).toBeTruthy();
});

it('is an extension an older viewer keeps whole and shows as unsupported', () => {
  expect(createBuiltinWidgetRegistry().descriptor('devicechain/fleet-heatmap')).toBeUndefined();
  const saved = { id: 'h', type: 'devicechain/fleet-heatmap', widget: { version: '1.0.0', optionsVersion: 1 }, layout: { base: { mode: 'grid', col: 0, row: 0, cols: 8, rows: 5 } }, datasource: group, options: { measurement: 'flow', maxRows: 9 } };
  const old = parseDashboardDefinition({ schemaVersion: 3, widgets: [saved] }, { catalog: createBuiltinWidgetRegistry().catalog });
  expect(old.widgets[0]!.type).toBe(UNKNOWN_WIDGET_TYPE);
  expect(JSON.parse(serializeDefinition(old)).widgets[0]).toMatchObject(saved);
});

it('speaks every language the widgets carry', () => {
  const keys = Object.keys(fleetHeatmapStrings('en')) as Array<keyof ReturnType<typeof fleetHeatmapStrings>>;
  for (const language of ['es', 'zh-CN', 'de']) {
    for (const key of keys) expect(String(fleetHeatmapStrings(language)[key]), `${language}.${key}`).not.toBe(String(fleetHeatmapStrings('en')[key]));
  }
  expect(fleetHeatmapStrings('de').shown('4', '134')).toBe('4 von 134 Geräten angezeigt.');
  expect(fleetHeatmapStrings('fr')).toBe(fleetHeatmapStrings('en'));
});
