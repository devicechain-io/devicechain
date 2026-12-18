// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  addWidget, parseDashboardDefinition, UNKNOWN_WIDGET_TYPE,
  type DatasourceSelector, type MeasurementBucket, type TimeRangeState, type WidgetDataSource,
} from '@devicechain/dashboards';
import { createWidgetRegistry, WidgetTimeRangeProvider, WidgetTimeZoneProvider } from '@devicechain/widget-sdk';
import { act, cleanup, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import { takesHistorySeed } from './binding-policy';
import { createBuiltinWidgetRegistry } from './builtin-registry';
import { ConnectedWidget } from './connected-widget';
import { histogramBins } from './widgets/distribution-model';
import { calendarHeatmapWidget, histogramWidget } from './widgets/distribution-registration';

const registry = createWidgetRegistry([histogramWidget, calendarHeatmapWidget]);
const fromMs = Date.parse('2026-03-07T00:00:00-05:00');
const toMs = Date.parse('2026-03-10T00:00:00-04:00');
const range = { spanSeconds: (toMs - fromMs) / 1000, paused: true, pausedAt: toMs, absolute: { fromMs, toMs } };
const datasource: DatasourceSelector = { kind: 'device', deviceToken: 'pump', measurements: ['flow'] };

function source(overrides: Partial<WidgetDataSource> = {}): WidgetDataSource {
  return {
    isDatasourceAvailable: async () => true,
    subscribeWidget: vi.fn(() => () => {}),
    subscribeAlarms: vi.fn(() => () => {}),
    subscribeCommands: vi.fn(() => () => {}),
    subscribeLocations: vi.fn(() => () => {}),
    ...overrides,
  };
}

function mount(
  registration: typeof histogramWidget | typeof calendarHeatmapWidget,
  hub: WidgetDataSource,
  selector = datasource,
  boardRange: TimeRangeState = range,
) {
  const empty = parseDashboardDefinition({ schemaVersion: 2, widgets: [] });
  const { definition } = addWidget(empty, registration.descriptor);
  const [authored] = parseDashboardDefinition(JSON.parse(JSON.stringify(definition)), { catalog: registry.catalog }).widgets;
  if (authored.type === UNKNOWN_WIDGET_TYPE) throw new Error('The saved distribution widget did not resolve');
  const tree = (ds: DatasourceSelector) => (
    <WidgetTimeZoneProvider timeZone="America/New_York">
      <WidgetTimeRangeProvider range={boardRange}>
        <ConnectedWidget hub={hub} widget={{ ...authored, datasource: ds }} registry={registry} />
      </WidgetTimeRangeProvider>
    </WidgetTimeZoneProvider>
  );
  const view = render(tree(selector));
  return { ...view, setDevice: (ds: DatasourceSelector) => view.rerender(tree(ds)) };
}

beforeEach(() => { document.documentElement.lang = 'en'; });
afterEach(() => { cleanup(); document.documentElement.lang = ''; });

it('opts widgets in through the catalog without changing default registry or seeding live history', () => {
  const defaults = createBuiltinWidgetRegistry();
  for (const { descriptor } of [histogramWidget, calendarHeatmapWidget]) {
    expect(defaults.descriptor(descriptor.id)).toBeUndefined();
    const empty = parseDashboardDefinition({ schemaVersion: 2, widgets: [] });
    const { definition } = addWidget(empty, descriptor);
    expect(takesHistorySeed(descriptor, definition.widgets[0])).toBe(false);
  }
});

it('counts raw readings in exact half-open bins and includes the maximum', async () => {
  const rawMeasurementValues = vi.fn(async () => ({ values: [0, 0.5, 1, 1.9, 5, 9, 10], truncated: false }));
  const hub = source({ rawMeasurementValues });
  mount(histogramWidget, hub);
  const table = await screen.findByRole('table');
  const rows = within(table).getAllByRole('row').slice(1);
  expect(rows.map((row) => within(row).getByRole('cell').textContent)).toEqual(['2', '2', '0', '0', '0', '1', '0', '0', '0', '2']);
  expect(within(table).getByRole('rowheader', { name: '[9, 10]' })).toBeTruthy();
  expect(rawMeasurementValues).toHaveBeenCalledExactlyOnceWith('pump', 'flow', {
    startTime: '2026-03-07T05:00:00.000Z', endTime: '2026-03-10T04:00:00.000Z',
  });
  expect(hub.subscribeWidget).not.toHaveBeenCalled();
});

it('uses one bin for identical readings and does not overflow opposite floating-point extremes', () => {
  expect(histogramBins([2, 2])).toEqual([{ from: 2, to: 2, count: 2 }]);
  const bins = histogramBins([-Number.MAX_VALUE, 0, Number.MAX_VALUE]);
  expect(bins.every(({ from, to }) => Number.isFinite(from) && Number.isFinite(to))).toBe(true);
  expect(bins.map(({ count }) => count)).toEqual([1, 0, 0, 0, 0, 1, 0, 0, 0, 1]);
});

it('displays truncation and how to narrow the board even when the scanned rows contain no usable readings', async () => {
  document.documentElement.lang = 'de';
  const hub = source({ rawMeasurementValues: async () => ({ values: [], truncated: true }) });
  mount(histogramWidget, hub);
  expect(await screen.findByText(/Teilergebnisse.*1\.000.*Verkürzen/)).toBeTruthy();
  expect(screen.getByText('Keine numerischen Messwerte')).toBeTruthy();
});

it('uses UTC daily averages across a DST transition and distinguishes a real zero from missing days', async () => {
  const daily = (day: number, avg: number | null): MeasurementBucket => ({
    name: 'flow', bucketStart: `2026-03-${String(day).padStart(2, '0')}T00:00:00Z`, avg, count: avg === null ? 0 : 2,
    min: avg, max: avg, sum: avg === null ? null : avg * 2,
  });
  const bucketMeasurements = vi.fn(async () => [daily(7, 0), daily(8, 4), daily(10, null)]);
  mount(calendarHeatmapWidget, source({ bucketMeasurements }));
  const table = await screen.findByRole('table');
  expect(table.textContent).toContain('Daily average (UTC)');
  const cell = (date: string) => within(table).getByText(date).closest('td')!;
  expect(cell('Mar 7').textContent).toBe('Mar 70');
  expect(cell('Mar 8').textContent).toBe('Mar 84');
  expect(cell('Mar 9').textContent).toContain('No numeric readings');
  expect(cell('Mar 10').textContent).toContain('No numeric readings');
  expect(cell('Mar 7').style.background).not.toBe(cell('Mar 9').style.background);
  expect(bucketMeasurements).toHaveBeenCalledExactlyOnceWith(datasource, {
    startTime: '2026-03-07T05:00:00.000Z', endTime: '2026-03-10T04:00:00.000Z', intervalSeconds: 86400,
  });
});

it('refuses a range past 31 days or an ambiguous measurement selection before making a request', async () => {
  const bucketMeasurements = vi.fn(async () => []);
  const hub = source({ bucketMeasurements });
  const wide = mount(calendarHeatmapWidget, hub, datasource, { spanSeconds: 32 * 86400, paused: true, pausedAt: toMs });
  expect(await screen.findByText(/Shorten the board time range/)).toBeTruthy();
  wide.unmount();
  mount(calendarHeatmapWidget, hub, { ...datasource, measurements: ['flow', 'pressure'] });
  expect(await screen.findByText('Choose one numeric measurement.')).toBeTruthy();
  expect(bucketMeasurements).not.toHaveBeenCalled();
});

it('discards a snapshot that completes after changing the device', async () => {
  let finish!: (value: { values: number[]; truncated: boolean }) => void;
  const rawMeasurementValues = vi.fn(async (deviceToken: string) => deviceToken === 'pump'
    ? new Promise<{ values: number[]; truncated: boolean }>((resolve) => { finish = resolve; })
    : { values: [20], truncated: false });
  const mounted = mount(histogramWidget, source({ rawMeasurementValues }));
  await screen.findByText('Loading readings…');
  mounted.setDevice({ ...datasource, deviceToken: 'other' });
  await screen.findByRole('rowheader', { name: '20' });
  await act(async () => { finish({ values: [30], truncated: true }); });
  expect(screen.getByRole('rowheader', { name: '20' })).toBeTruthy();
  expect(screen.queryByRole('rowheader', { name: '30' })).toBeNull();
  expect(screen.queryByText(/Partial results/)).toBeNull();
});
