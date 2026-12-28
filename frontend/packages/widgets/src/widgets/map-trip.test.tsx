// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Trip playback through the map widget: the path, where the marker stands, and what the map says when
// there is no path to show. MapLibre is a stand-in that records what it was handed.

import { GraphQLRequestError } from '@devicechain/client';
import type { DatasourceSelector, TimeRangeState, WidgetDataSource, WidgetInstance } from '@devicechain/dashboards';
import { WidgetTimeRangeProvider, WidgetTimeZoneProvider, type LocationStreamState } from '@devicechain/widget-sdk';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

const m = vi.hoisted(() => ({ paths: [] as unknown[], markers: new Map<HTMLElement, [number, number]>(), fits: 0, styleLoaded: true, idle: new Set<() => void>() }));

vi.mock('maplibre-gl', () => {
  class FakeMap {
    sources = new Map<string, { setData: (d: unknown) => void }>();
    constructor(private options: { container: HTMLElement }) {}
    jumpTo() {}
    resize() {}
    fitBounds() { m.fits++; }
    getContainer() { return this.options.container; }
    on() {}
    once(event: string, handler: () => void) { if (event === 'idle') m.idle.add(handler); }
    off(_event: string, handler: () => void) { m.idle.delete(handler); }
    isStyleLoaded() { return m.styleLoaded; }
    getSource(id: string) { return this.sources.get(id); }
    addSource(id: string, { data }: { data: unknown }) {
      m.paths.push(data);
      this.sources.set(id, { setData: (next) => m.paths.push(next) });
    }
    addLayer() {}
    setPaintProperty() {}
    remove() {}
  }
  class FakeMarker {
    constructor(private options: { element: HTMLElement }) {}
    setLngLat(at: [number, number]) { m.markers.set(this.options.element, at); return this; }
    addTo() { return this; }
    remove() { m.markers.delete(this.options.element); }
  }
  class FakeBounds { extend() { return this; } }
  return { Map: FakeMap, Marker: FakeMarker, LngLatBounds: FakeBounds, setWorkerUrl: () => {} };
});

import { ConnectedWidget } from '../connected-widget';
import { createBuiltinWidgetRegistry } from '../builtin-registry';
import { MapDataSourceContext, MapRuntimeProvider } from '../map-runtime-context';
import { MapWidget } from './map';
import { mapTripStrings } from './map-trip';

const toMs = Date.parse('2026-10-14T06:00:00Z');
const past: TimeRangeState = { spanSeconds: 3600, paused: true, pausedAt: toMs, absolute: { fromMs: toMs - 3_600_000, toMs } };
const live: TimeRangeState = { spanSeconds: 3600, paused: false };
const truck: DatasourceSelector = { kind: 'device', deviceToken: 'truck', measurements: [], location: { series: 'latest' } };
const words = mapTripStrings('en');

const fix = (minute: number, longitude: number) => ({
  id: `f${minute}`, deviceToken: 'truck', latitude: 10, longitude, elevation: null, accuracy: null, speed: 10, heading: null,
  occurredTime: new Date(toMs - 3_600_000 + minute * 60_000).toISOString(),
});
const now: LocationStreamState = { locations: [{ ...fix(60, 99), id: 'live' }], deviceTokens: ['truck'], forbidden: false, loading: false, error: null };

function mount(readLocationHistory: WidgetDataSource['readLocationHistory'], { range = past, datasource = truck, options = {}, data = now } = {}) {
  const widget = { id: 'w', type: 'map', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 6, rows: 6 } }, datasource, options: { tripPlayback: true, ...options } } as unknown as WidgetInstance;
  return render(
    <MapRuntimeProvider runtime={{ workerUrl: 'blob:test' }}>
      <MapDataSourceContext.Provider value={{ readLocationHistory, now: () => toMs } as unknown as WidgetDataSource}>
        <WidgetTimeZoneProvider timeZone="UTC">
          <WidgetTimeRangeProvider range={range}><MapWidget widget={widget as never} data={data} /></WidgetTimeRangeProvider>
        </WidgetTimeZoneProvider>
      </MapDataSourceContext.Provider>
    </MapRuntimeProvider>,
  );
}
const path = async () => ({ locations: [fix(0, 1), fix(1, 2), fix(2, 3), fix(3, 4)], truncated: false });
const where = () => [...m.markers.values()];
const slider = () => screen.findByRole('slider', { name: words.position });

beforeEach(() => { document.documentElement.lang = 'en'; m.paths.length = 0; m.markers.clear(); m.fits = 0; m.styleLoaded = true; m.idle.clear(); });
afterEach(() => { cleanup(); vi.useRealTimers(); vi.unstubAllGlobals(); document.documentElement.lang = ''; });

it('draws the path of the board range and stands on its last position in a past range', async () => {
  const read = vi.fn(path);
  mount(read);
  await slider();
  await waitFor(() => expect(m.paths).toHaveLength(1));
  expect(m.paths[0]).toMatchObject({ geometry: { type: 'MultiLineString', coordinates: [[[1, 10], [2, 10], [3, 10], [4, 10]]] } });
  expect(where()).toEqual([[4, 10]]);
  expect(m.fits).toBe(1);
  expect(read).toHaveBeenCalledExactlyOnceWith('truck', { startTime: '2026-10-14T05:00:00.000Z', endTime: '2026-10-14T06:00:00.000Z' });
});

// MapLibre's `load` fires once, and the style can read as loading again after it (tiles on the way).
it('draws the path once the map is idle when the style is still loading as the path arrives', async () => {
  m.styleLoaded = false;
  mount(path);
  await slider();
  await waitFor(() => expect(m.idle.size).toBe(1));
  expect(m.paths).toHaveLength(0);
  m.styleLoaded = true;
  act(() => { for (const handler of m.idle) handler(); });
  expect(m.paths).toHaveLength(1);
});

it('keeps the live position on a live board until someone moves along the path', async () => {
  mount(path, { range: live });
  const bar = await slider();
  await waitFor(() => expect(where()).toEqual([[99, 10]]));
  fireEvent.keyDown(bar, { key: 'Home' });
  await waitFor(() => expect(where()).toEqual([[1, 10]]));
  expect(screen.getByTestId('map-trip-time').textContent).toMatch(/5:00:00.* · 36 km\/h$/);
});

it('plays from the start, jumps from position to position, and stops at the end', async () => {
  mount(path);
  await slider();
  await waitFor(() => expect(m.markers.size).toBe(1));
  vi.useFakeTimers();
  fireEvent.click(screen.getByRole('button', { name: words.play }));
  const seen = new Set<number>();
  for (let i = 0; i < 320; i++) {
    await act(() => vi.advanceTimersByTimeAsync(100));
    seen.add(where()[0]![0]);
  }
  expect([...seen]).toEqual([1, 2, 3, 4]);
  expect(screen.getByRole('button', { name: words.play })).toBeTruthy();
});

it('plays four times as fast, and in steps for someone who asked for less motion', async () => {
  vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener() {}, removeEventListener() {} }));
  mount(path);
  await slider();
  await waitFor(() => expect(m.markers.size).toBe(1));
  vi.useFakeTimers();
  fireEvent.click(screen.getByRole('button', { name: words.speed(1) }));
  fireEvent.click(screen.getByRole('button', { name: words.play }));
  await act(() => vi.advanceTimersByTimeAsync(900));
  expect(where()).toEqual([[1, 10]]);
  await act(() => vi.advanceTimersByTimeAsync(100));
  for (let i = 0; i < 2; i++) await act(() => vi.advanceTimersByTimeAsync(1000));
  // Three steps of 4 s in 30 s of play: 12/30 of three minutes is past the second position.
  expect(where()).toEqual([[2, 10]]);
});

it('drops present colours and labels from a marker that stands in the past', async () => {
  mount(path, { options: { colorBy: 'alarmSeverity', labelMeasurement: 'speed' } });
  await slider();
  await waitFor(() => expect(m.markers.size).toBe(1));
  expect([...m.markers.keys()][0]!.getAttribute('aria-label')).not.toMatch(/alarm/i);
});

it.each([
  [words.none, async () => ({ locations: [], truncated: false }), past],
  [words.failed, async () => { throw new Error('down'); }, past],
  ['You do not have access to this data.', async () => { throw new GraphQLRequestError('no', 403); }, past],
  [words.unsupported, undefined, past],
  ['The chart needs a time range of up to 31 days. Shorten the board time range.', path, { ...past, absolute: { fromMs: toMs - 40 * 86_400_000, toMs } }],
] as Array<[string, WidgetDataSource['readLocationHistory'], TimeRangeState]>)('says "%s" and shows no position in a past range', async (text, read, range) => {
  mount(read, { range });
  expect(await screen.findByText(text)).toBeTruthy();
  expect(where()).toEqual([]);
  expect(screen.queryByRole('slider')).toBeNull();
});

it('says from when the path is shown when the range holds more', async () => {
  mount(async () => ({ ...(await path()), truncated: true }));
  expect(await screen.findByText(/^The path starts at .*5:00:00/)).toBeTruthy();
});

it('needs one device, and shows a group as it always has', async () => {
  const read = vi.fn(path);
  mount(read, { datasource: { kind: 'anchor', anchor: { relationship: 'r', targetType: 'area', targetToken: 'z' }, measurements: [], location: { series: 'latest' } } });
  expect(await screen.findByText(words.oneDevice)).toBeTruthy();
  await waitFor(() => expect(where()).toEqual([[99, 10]]));
  expect(read).not.toHaveBeenCalled();
});

it('reads nothing and draws no control when the option is off', async () => {
  const read = vi.fn(path);
  mount(read, { options: { tripPlayback: false } });
  await waitFor(() => expect(where()).toEqual([[99, 10]]));
  expect(read).not.toHaveBeenCalled();
  expect(screen.queryByRole('button', { name: words.play })).toBeNull();
});

it('drops the "current state" badge in a fixed window only while it plays back one device', () => {
  const badge = (tripPlayback: boolean) => {
    const hub = { isDatasourceAvailable: async () => true, subscribeLocations: () => () => {} } as unknown as WidgetDataSource;
    const widget = { id: 'w', type: 'map', layout: {}, datasource: truck, options: { tripPlayback } } as unknown as WidgetInstance;
    render(<WidgetTimeRangeProvider range={past}><ConnectedWidget hub={hub} widget={widget as never} registry={createBuiltinWidgetRegistry()} /></WidgetTimeRangeProvider>);
    const found = document.querySelector('[data-current-state-badge]') !== null;
    cleanup();
    return found;
  };
  expect(badge(false)).toBe(true);
  expect(badge(true)).toBe(false);
});

it('speaks every language the widgets carry', () => {
  for (const language of ['es', 'zh-CN', 'de']) {
    for (const key of Object.keys(words) as Array<keyof typeof words>) {
      if (key !== 'speedValue') expect(String(mapTripStrings(language)[key]), `${language}.${key}`).not.toBe(String(words[key]));
    }
  }
  expect(mapTripStrings('de').speed(4)).toBe('Geschwindigkeit 4×');
});
