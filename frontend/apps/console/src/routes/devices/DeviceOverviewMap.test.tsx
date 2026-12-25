// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The Overview's map shows the bundled world in the Console's theme and repaints it in place when the
// theme changes: the same map, the same marker, no rebuild.

import '@/i18n/config';
import { cleanup, render, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const rec = vi.hoisted(() => ({
  maps: [] as Array<{
    options: Record<string, unknown>;
    handlers: Array<{ event: string; fn: () => void }>;
    paint: ReturnType<typeof vi.fn<(...args: unknown[]) => void>>;
    center: ReturnType<typeof vi.fn<(...args: unknown[]) => void>>;
  }>,
  basemap: undefined as { tileUrl: string; attribution: string } | undefined,
}));

vi.mock('maplibre-gl', () => {
  class FakeMap {
    entry: (typeof rec.maps)[number];
    constructor(options: Record<string, unknown>) {
      this.entry = {
        options, handlers: [],
        paint: vi.fn<(...args: unknown[]) => void>(),
        center: vi.fn<(...args: unknown[]) => void>(),
      };
      rec.maps.push(this.entry);
    }
    on(event: string, fn: () => void) { this.entry.handlers.push({ event, fn }); }
    off() {}
    getContainer() { return this.entry.options.container; }
    setPaintProperty(...args: unknown[]) { this.entry.paint(...args); }
    setCenter(...args: unknown[]) { this.entry.center(...args); }
    remove() {}
  }
  class FakeMarker {
    setLngLat() { return this; }
    addTo() { return this; }
    remove() {}
  }
  return { Map: FakeMap, Marker: FakeMarker, setWorkerUrl: () => {} };
});
vi.mock('maplibre-gl/dist/maplibre-gl-worker.mjs?worker&url', () => ({ default: '/assets/maplibre-gl-worker.js' }));
vi.mock('maplibre-gl/dist/maplibre-gl.css', () => ({}));
vi.mock('@/auth/TenantProvider', () => ({ useTenantBasemap: () => rec.basemap }));

import DeviceOverviewMap from './DeviceOverviewMap';

afterEach(cleanup);
beforeEach(() => {
  rec.maps.length = 0;
  rec.basemap = undefined;
});

describe('DeviceOverviewMap theme', () => {
  it('paints the bundled world in the page theme and repaints the same map when it changes', async () => {
    const { getByTestId } = render(
      <section data-testid="page" data-theme="light"><DeviceOverviewMap latitude={52.37} longitude={4.89} /></section>,
    );
    await waitFor(() => expect(rec.maps).toHaveLength(1));
    const map = rec.maps[0];
    for (const handler of map.handlers.filter((h) => h.event === 'load')) handler.fn();
    expect(map.options.style).toMatchObject({ layers: [
      { id: 'ocean', paint: { 'background-color': '#dce7f1' } }, { id: 'land' }, { id: 'boundaries' },
    ] });

    getByTestId('page').dataset.theme = 'dark';
    await waitFor(() => expect(map.paint).toHaveBeenCalledWith('land', 'fill-color', '#1e293b'));
    expect(rec.maps).toEqual([map]);
  });

  it('leaves a tile provider\u2019s own tiles alone', async () => {
    rec.basemap = { tileUrl: 'https://tiles.example.invalid/{z}/{x}/{y}.png', attribution: '© Example' };
    render(<section data-theme="light"><DeviceOverviewMap latitude={1} longitude={2} /></section>);
    await waitFor(() => expect(rec.maps).toHaveLength(1));
    const style = rec.maps[0].options.style as { layers: Array<{ id: string }> };
    expect(style.layers.map((layer) => layer.id)).not.toContain('ocean');
  });
});
