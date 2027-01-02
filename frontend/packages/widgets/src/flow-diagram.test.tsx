// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { GraphQLRequestError } from '@devicechain/client';
import {
  addWidget, parseDashboardDefinition, UNKNOWN_WIDGET_TYPE, type DatasourceSelector, type TimeRangeState, type WidgetDataSource,
} from '@devicechain/dashboards';
import { createWidgetRegistry, WidgetTimeRangeProvider, WidgetTimeZoneProvider } from '@devicechain/widget-sdk';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import { ConnectedWidget } from './connected-widget';
import { flowDiagramWidget } from './widgets/distribution-registration';
import { flowDiagramStrings } from './widgets/flow-diagram-strings';

const registry = createWidgetRegistry([flowDiagramWidget]);
const toMs = Date.parse('2026-10-14T06:00:00Z');
const past: TimeRangeState = { spanSeconds: 3600, paused: true, pausedAt: toMs, absolute: { fromMs: toMs - 3_600_000, toMs } };
const words = flowDiagramStrings('en');

// Each device's total over the hour, spread over its minutes. A list gives the minutes that have readings.
type Meter = number | { total: number; minutes: number } | Error;
function source(meters: Record<string, Meter>): WidgetDataSource & { bucketMeasurements: ReturnType<typeof vi.fn> } {
  return {
    isDatasourceAvailable: async () => true,
    subscribeWidget: () => () => {}, subscribeAlarms: () => () => {}, subscribeCommands: () => () => {}, subscribeLocations: () => () => {},
    now: () => toMs,
    bucketMeasurements: vi.fn(async (ds: DatasourceSelector) => {
      const meter = ds.kind === 'device' ? meters[ds.deviceToken] : undefined;
      if (meter instanceof Error) throw meter;
      if (meter === undefined) return [];
      const { total, minutes } = typeof meter === 'number' ? { total: meter, minutes: 60 } : meter;
      return Array.from({ length: minutes }, (_, i) => {
        const value = total / minutes;
        return { name: 'used', bucketStart: new Date(toMs - 3_600_000 + i * 60_000).toISOString(), avg: value, min: value, max: value, sum: value, count: 1 };
      });
    }),
  };
}
const entry = (name: string, parent?: string) => ({ name, deviceToken: name.toLowerCase(), measurement: 'used', reads: 'amount', ...(parent ? { parent } : {}) });
const campus = [entry('Main'), entry('Pool', 'Main'), entry('Library', 'Main')];

function mount(hub: WidgetDataSource, options: Record<string, unknown> = {}, range = past) {
  const { definition } = addWidget(parseDashboardDefinition({ schemaVersion: 2, widgets: [] }), flowDiagramWidget.descriptor);
  const saved = JSON.parse(JSON.stringify(definition));
  saved.widgets[0].options = { entries: campus, unit: 'L', ...options };
  const [widget] = parseDashboardDefinition(saved, { catalog: registry.catalog }).widgets;
  if (widget.type === UNKNOWN_WIDGET_TYPE) throw new Error('The saved diagram did not resolve');
  return render(
    <WidgetTimeZoneProvider timeZone="UTC">
      <WidgetTimeRangeProvider range={range}><ConnectedWidget hub={hub} widget={widget} registry={registry} /></WidgetTimeRangeProvider>
    </WidgetTimeZoneProvider>,
  );
}
const rows = async () => {
  fireEvent.click(await screen.findByRole('button', { name: 'Show as table' }));
  return within(screen.getByRole('table')).getAllByRole('row').slice(1).map((row) => [...row.children].map(({ textContent }) => textContent));
};
const kinds = () => [...document.querySelectorAll('[data-flow-kind]')].map((g) => g.getAttribute('data-flow-kind'));

beforeEach(() => { document.documentElement.lang = 'en'; });
afterEach(() => { cleanup(); vi.useRealTimers(); document.documentElement.lang = ''; });

it('shows what each part took and what is left unaccounted', async () => {
  const hub = source({ main: 1000, pool: 600, library: 300 });
  mount(hub);
  expect(await rows()).toEqual([
    ['Main', '', '1000 L', '', '100%'],
    ['Pool', 'Main', '600 L', '60%', '100%'],
    ['Library', 'Main', '300 L', '30%', '100%'],
    ['Unaccounted', 'Main', '100 L', '10%', ''],
  ]);
  expect(hub.bucketMeasurements).toHaveBeenCalledTimes(3);
  fireEvent.click(screen.getByRole('button', { name: 'Show as chart' }));
  expect(kinds()).toEqual(['known', 'known', 'known', 'rest']);
});

it('marks a part with a silence, and does not call the rest unaccounted for certain', async () => {
  mount(source({ main: 1000, pool: 600, library: { total: 300, minutes: 30 } }));
  expect((await rows()).slice(2)).toEqual([
    ['Library', 'Main', '300 L', '30%', '50%'], ['Unaccounted or not measured', 'Main', '100 L', '10%', ''],
  ]);
  expect(screen.getByText('Library: readings for 50% of the time range.')).toBeTruthy();
  fireEvent.click(screen.getByRole('button', { name: 'Show as chart' }));
  expect(kinds()).toEqual(['known', 'known', 'open', 'rest']);
});

it('fits the drawing to the space left after the hint and coverage note wrap', async () => {
  const observers = new Map<Element, ResizeObserverCallback>();
  vi.stubGlobal('ResizeObserver', class {
    constructor(private readonly callback: ResizeObserverCallback) {}
    observe(el: Element) { observers.set(el, this.callback); }
    disconnect() {}
  });
  try {
    mount(source({ main: 1000, pool: 600, library: { total: 300, minutes: 30 } }));
    const region = await screen.findByRole('region', { name: 'Main' });
    // The region is on the page a moment before the widget starts to watch its size.
    await vi.waitFor(() => expect(observers.has(region)).toBe(true));
    expect(screen.getByText('Library: readings for 50% of the time range.')).toBeTruthy();
    expect(screen.getByText(words.hint)).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Show as table' })).toBeTruthy();

    // Only the chart region shrinks. The outer widget stays the same size.
    for (const height of [180, 96]) {
      act(() => {
        observers.get(region)?.([{ target: region, contentRect: { width: 280, height } } as unknown as ResizeObserverEntry], {} as ResizeObserver);
      });
      expect(region.querySelector('svg')?.getAttribute('height')).toBe(String(height));
    }
  } finally {
    vi.unstubAllGlobals();
  }
});

it('keeps a part that cannot be read, or has no readings, in the diagram', async () => {
  mount(source({ main: 1000, pool: new Error('down') }));
  expect((await rows()).slice(1)).toEqual([
    ['Pool', 'Main', 'could not be read', '', '0%'], ['Library', 'Main', 'no readings', '', '0%'],
    ['Unaccounted or not measured', 'Main', '1000 L', '100%', ''],
  ]);
  expect(screen.getByText('Pool: could not be read. Library: no readings.')).toBeTruthy();
});

it('says when the parts add up to more than their parent measured', async () => {
  mount(source({ main: 1000, pool: 800, library: 450 }));
  expect(await screen.findByText('The parts of Main add up to 250 L more than it measured.')).toBeTruthy();
  expect((await rows()).map(([name, , amount]) => [name, amount])).toEqual([['Main', '1000 L'], ['Pool', '800 L'], ['Library', '450 L']]);
});

it('gives the sum of the parts where the parent has no amount', async () => {
  mount(source({ pool: 800, library: 200 }));
  expect(await screen.findByText(/Main has no amount of its own. Its parts add up to 1000 L./)).toBeTruthy();
  expect((await rows()).map(([, , , share]) => share)).toEqual(['', '', '']);
});

it('reads a flow out to the keyboard and to a pointer', async () => {
  mount(source({ main: 1000, pool: 600, library: { total: 300, minutes: 30 } }));
  const region = await screen.findByRole('region', { name: 'Main' });
  expect(screen.getByText(words.hint)).toBeTruthy();
  for (const key of ['ArrowDown', 'ArrowDown', 'ArrowDown']) fireEvent.keyDown(region, { key });
  expect(screen.getByText('Library · 300 L · 30% of Main · readings for 50% of the time range')).toBeTruthy();
  fireEvent.pointerOver(document.querySelectorAll('[data-flow-kind] rect')[1]!);
  expect(screen.getByText('Pool · 600 L · 60% of Main')).toBeTruthy();
});

it.each([
  [{ entries: [] }, words.noEntries],
  [{ entries: [entry('Main'), { name: 'x' }] }, words.incomplete('2')],
  [{ entries: [entry('Main'), entry('Pool', 'Mian')] }, words.parent('Pool')],
])('says what is wrong with the entries, and reads nothing', async (options, message) => {
  const hub = source({});
  mount(hub, options);
  expect(await screen.findByText(message)).toBeTruthy();
  expect(hub.bucketMeasurements).not.toHaveBeenCalled();
});

it('tells no access from a failed read when nothing could be read', async () => {
  const forbidden = new GraphQLRequestError('no', 403);
  mount(source({ main: forbidden, pool: forbidden, library: forbidden }));
  expect(await screen.findByText('You do not have access to this data.')).toBeTruthy();
});

it('keeps the last picture, and says so, when a refresh fails', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const hub = source({ main: 1000, pool: 600, library: 400 });
  mount(hub, {}, { spanSeconds: 3600, paused: false });
  await screen.findByRole('region', { name: 'Main' });
  hub.bucketMeasurements.mockRejectedValue(new Error('down'));
  await vi.advanceTimersByTimeAsync(120_000);
  expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
  expect(kinds()).toEqual(['known', 'known', 'known']);
});

it('stays whole in a viewer that does not know it', () => {
  const { definition } = addWidget(parseDashboardDefinition({ schemaVersion: 2, widgets: [] }), flowDiagramWidget.descriptor);
  const saved = JSON.parse(JSON.stringify(definition));
  saved.widgets[0].options = { entries: campus };
  const [widget] = parseDashboardDefinition(saved, { catalog: createWidgetRegistry([]).catalog }).widgets;
  expect(widget.type).toBe(UNKNOWN_WIDGET_TYPE);
  expect(JSON.stringify(widget)).toContain('"parent":"Main"');
});

it('speaks every language the widgets carry', () => {
  for (const language of ['es', 'zh-CN', 'de']) {
    const other = flowDiagramStrings(language);
    for (const key of Object.keys(words) as Array<keyof typeof words>) expect(String(other[key]), `${language}.${key}`).not.toBe(String(words[key]));
  }
  expect(flowDiagramStrings('de').rest).toBe('Nicht zugeordnet');
});
