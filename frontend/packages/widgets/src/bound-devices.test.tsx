// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Deep links and marker picks, end to end through the pieces a host assembles: the map widget,
// useBoundDevices, useResolvedBindings and the renderer. The data source records what each
// widget subscribes to, so "the other widgets rebind" and "the board never showed the wrong
// device" are asserted on subscriptions, not on pixels.

import type {
  AlarmStreamSink,
  AlarmSubscription,
  CommandStreamSink,
  CommandSubscription,
  DashboardDefinition,
  DatasourceSelector,
  LocationStreamSink,
  LocationSubscription,
  WidgetDataSource,
  WidgetStreamSink,
} from '@devicechain/dashboards';
import { effectiveBindings } from '@devicechain/dashboards';
import { useResolvedBindings } from '@devicechain/widget-sdk';
import { act, cleanup, fireEvent, render, renderHook, screen, waitFor } from '@testing-library/react';
import { useMemo, useState } from 'react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';

const m = vi.hoisted(() => ({
  markers: [] as Array<{ element: HTMLElement }>,
}));

// How long the first import of a lazily loaded module takes. A loaded machine takes this long (or
// far longer) for real; making it a fixed delay here means the test does not depend on the machine
// being slow to catch a mount that does not wait for its imports: it fails every time without the
// beforeAll below, and passes every time with it.
const SLOW_IMPORT_MS = 150;
const slowImport = () => new Promise<void>((resolve) => setTimeout(resolve, SLOW_IMPORT_MS));

// The bundled world geometry: the real module, delivered late.
vi.mock('./widgets/natural-earth-data', async (importActual) => {
  await slowImport();
  return importActual();
});

vi.mock('maplibre-gl', async () => {
  await slowImport();
  class FakeMap {
    constructor(options: { container: HTMLElement }) {
      options.container.appendChild(document.createElement('div'));
    }
    jumpTo() {}
    fitBounds() {}
    on() {}
    off() {}
    remove() {}
  }
  class FakeMarker {
    constructor(options: { element: HTMLElement }) {
      m.markers.push({ element: options.element });
    }
    setLngLat() {
      return this;
    }
    addTo() {
      return this;
    }
    remove() {}
  }
  class FakeLngLatBounds {
    extend() {
      return this;
    }
  }
  return { Map: FakeMap, Marker: FakeMarker, LngLatBounds: FakeLngLatBounds, setWorkerUrl: () => {} };
});

import { BoundDevicesNotice, describeBoundDevicesProblems } from './bound-devices-notice';
import { DashboardRenderer } from './dashboard-renderer';
import { defaultWidgetRegistry } from './default-registry';
import { MapRuntimeProvider } from './map-runtime-context';
import { preloadWidgets } from './preload';
import { useBoundDevices } from './use-bound-devices';

// The board's widgets load code on first mount, and every one of those loads is a dynamic import
// that resolves through the module runner: real I/O and a transform, not a microtask. The map
// alone makes three: the maplibre-gl module, and the bundled world geometry (~150 KiB, which the
// default basemap fetches through loadLandStyle). `settle` below waits a fixed two macrotasks, so
// on a loaded machine the first mount could still be waiting on one of them when the first
// assertion ran (markers: 0). A host that must draw a complete first frame awaits preloadWidgets,
// and the test does what that host does, and makes the map's two own imports the same way, so that
// every import a mount makes is already resolved and the render is driven by `act` alone.
beforeAll(async () => {
  await Promise.all([
    preloadWidgets(
      defaultWidgetRegistry(),
      definition.widgets.map((w) => w.type),
    ),
    import('maplibre-gl'),
    import('./widgets/natural-earth-data'),
  ]);
});

afterEach(cleanup);
beforeEach(() => {
  m.markers.length = 0;
});

class RecordingSource implements WidgetDataSource {
  readonly opened: Array<{ channel: string; token: string | undefined; disposed: boolean }> = [];
  private open(channel: string, ds: DatasourceSelector | undefined) {
    const e = { channel, token: ds?.kind === 'device' ? ds.deviceToken : undefined, disposed: false };
    this.opened.push(e);
    return () => {
      e.disposed = true;
    };
  }
  subscribeWidget(ds: DatasourceSelector, _sink: WidgetStreamSink) {
    return this.open('measurement', ds);
  }
  subscribeAlarms(sub: AlarmSubscription, sink: AlarmStreamSink) {
    sink.next({ alarms: [], total: 0 });
    return this.open('alarm', sub.datasource);
  }
  subscribeCommands(_sub: CommandSubscription, sink: CommandStreamSink) {
    sink.next({ deviceToken: null, commands: [], total: 0 });
    return () => {};
  }
  subscribeLocations(_sub: LocationSubscription, sink: LocationStreamSink) {
    // The map shows the whole fleet whatever it is bound to: it is the picker here.
    const at = (deviceToken: string, latitude: number) => ({
      id: deviceToken,
      deviceToken,
      latitude,
      longitude: -84,
      elevation: null,
      accuracy: null,
      speed: null,
      heading: null,
      occurredTime: '2026-10-20T12:00:00Z',
    });
    sink.next({
      kind: 'positions',
      deviceTokens: ['hauler-1', 'hauler-2'],
      locations: [at('hauler-1', 33.7), at('hauler-2', 33.8)],
    });
    return () => {};
  }
  async isDatasourceAvailable() {
    return true;
  }
  live(token: string) {
    return this.opened.filter((o) => o.channel === 'measurement' && o.token === token && !o.disposed);
  }
  ever(token: string) {
    return this.opened.filter((o) => o.channel === 'measurement' && o.token === token);
  }
}

const box = (row: number) => ({ base: { mode: 'grid' as const, col: 0, row, cols: 6, rows: 3 } });
const definition: DashboardDefinition = {
  schemaVersion: 2,
  title: 'Pick',
  canvas: { grid: { columns: 12, minCellSize: 56, gutter: 8, padding: 0 }, sizing: 'fill', breakpoints: { base: 0 } },
  slots: {
    machine: { type: 'device', defaultBinding: { kind: 'device', deviceToken: 'hauler-1' } },
    fleet: { type: 'device', defaultBinding: { kind: 'device', deviceToken: 'hauler-1' } },
  },
  widgets: [
    { id: 'card', type: 'latest-card', layout: box(0), datasource: { kind: 'slot', slot: 'machine', measurements: ['fuel'] } },
    {
      id: 'map',
      type: 'map',
      layout: box(3),
      datasource: { kind: 'slot', slot: 'fleet', measurements: [], location: { series: 'latest' } },
      options: { selectionTarget: 'machine' },
    },
  ],
};

interface Handle {
  setSearch: (s: string) => void;
}

// Assembles what a host assembles. The "address" is local state, standing in for a router.
function Host({
  source,
  initialSearch,
  deviceExists,
  replaces,
  handle,
}: {
  source: RecordingSource;
  initialSearch: string;
  deviceExists: (token: string) => Promise<boolean>;
  replaces: string[];
  handle: Handle;
}) {
  const [search, setSearch] = useState(initialSearch);
  handle.setSearch = setSearch;
  const resolver = useMemo(() => ({ deviceExists, devicesForAnchor: async () => [] }), [deviceExists]);
  const address = useMemo(
    () => ({
      search,
      replaceSearch: (next: string) => {
        replaces.push(next);
        setSearch(next);
      },
    }),
    [search, replaces],
  );
  const base = useMemo(() => effectiveBindings(definition), []);
  const bound = useBoundDevices({ definition, resolver, address });
  const bindings = useResolvedBindings(definition, base, bound.selection, resolver);
  return (
    <MapRuntimeProvider runtime={{ workerUrl: 'blob:test', loadStyles: () => Promise.resolve() }}>
      {bound.phase === 'ready' ? (
        <DashboardRenderer definition={definition} hub={source} seedHistory={false} bindings={bindings} select={bound.select} />
      ) : bound.phase === 'refused' && bound.problems ? (
        <BoundDevicesNotice
          title="blocked"
          lines={[...bound.problems.missing.map((x) => `missing ${x.token}`), ...bound.problems.failed.map((x) => `failed ${x.token}`)]}
          dismissLabel="open without"
          onDismiss={bound.dismiss}
          retryLabel="retry"
          onRetry={bound.retry}
        />
      ) : (
        <p>checking</p>
      )}
    </MapRuntimeProvider>
  );
}

const flush = () =>
  act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
const settle = async () => {
  await flush();
  await flush();
};

function mount(over: { initialSearch?: string; deviceExists?: (t: string) => Promise<boolean> } = {}) {
  const source = new RecordingSource();
  const replaces: string[] = [];
  const handle: Handle = { setSearch: () => {} };
  const deviceExists = over.deviceExists ?? (async () => true);
  render(<Host source={source} initialSearch={over.initialSearch ?? ''} deviceExists={deviceExists} replaces={replaces} handle={handle} />);
  return { source, replaces, handle };
}

const markerFor = (device: string) => m.markers.find((x) => x.element.getAttribute('data-device') === device)!.element;

describe('a map marker click', () => {
  it('selects that device: the other widgets rebind and the address follows', async () => {
    const { source, replaces } = mount();
    await settle();
    expect(source.live('hauler-1').length).toBeGreaterThan(0);
    expect(m.markers.length).toBeGreaterThanOrEqual(2);

    fireEvent.click(markerFor('hauler-2'));
    await settle();

    expect(source.live('hauler-2').length).toBeGreaterThan(0);
    expect(source.live('hauler-1')).toHaveLength(0);
    expect(replaces).toEqual(['bind.machine=hauler-2']);
  });
});

describe('a deep link', () => {
  it('refuses a visible device of the wrong type before rendering a typed detail board', async () => {
    const deviceType = vi.fn(async () => 'valve');
    const board: DashboardDefinition = {
      ...definition,
      slots: { machine: { type: 'device', boardPicker: true, candidates: { deviceType: 'pump' } } },
    };
    const resolver = { deviceExists: async () => true, deviceType };
    const { result } = renderHook(() => useBoundDevices({
      definition: board,
      resolver,
      address: { search: 'bind.machine=valve-2', replaceSearch: vi.fn() },
    }));
    await waitFor(() => expect(result.current.phase).toBe('refused'));
    expect(deviceType).toHaveBeenCalledExactlyOnceWith('valve-2');
    expect(result.current.selection).toEqual({});
  });

  it('binds a valid device, and the board never paints the default one first', async () => {
    const { source, replaces } = mount({ initialSearch: 'kiosk=1&bind.machine=hauler-2' });
    await settle();

    expect(source.live('hauler-2').length).toBeGreaterThan(0);
    expect(source.ever('hauler-1')).toHaveLength(0);
    // The link was already the address: nothing is rewritten.
    expect(replaces).toEqual([]);
  });

  it('keeps other parameters when a pick rewrites the address', async () => {
    const { replaces } = mount({ initialSearch: 'kiosk=1&theme=dark' });
    await settle();
    fireEvent.click(markerFor('hauler-2'));
    await settle();
    expect(replaces).toEqual(['kiosk=1&theme=dark&bind.machine=hauler-2']);
  });

  it('refuses a device the caller cannot see, and shows nobody else data', async () => {
    const asked: string[] = [];
    const { source } = mount({
      initialSearch: 'bind.machine=someone-elses',
      deviceExists: async (t) => {
        asked.push(t);
        return false;
      },
    });
    await settle();

    expect(asked).toEqual(['someone-elses']);
    expect(screen.getByTestId('bound-devices-notice').textContent).toContain('missing someone-elses');
    // Neither the named device nor the board default was ever subscribed.
    expect(source.opened).toHaveLength(0);
  });

  it('refuses a slot the board does not have and a malformed token, without asking the server', async () => {
    const asked: string[] = [];
    mount({
      initialSearch: 'bind.nope=hauler-2&bind.machine=bad%20token',
      deviceExists: async (t) => {
        asked.push(t);
        return true;
      },
    });
    await settle();
    expect(asked).toEqual([]);
    expect(screen.getByTestId('bound-devices-notice')).toBeTruthy();
  });

  it('dismiss opens the board on its own defaults and cleans the address', async () => {
    const { source, replaces } = mount({ initialSearch: 'kiosk=1&bind.machine=gone', deviceExists: async () => false });
    await settle();
    fireEvent.click(screen.getByTestId('bound-devices-dismiss'));
    await settle();

    expect(source.live('hauler-1').length).toBeGreaterThan(0);
    expect(replaces).toEqual(['kiosk=1']);
  });

  it('a failed check is retryable and is not reported as a missing device', async () => {
    let calls = 0;
    const { source } = mount({
      initialSearch: 'bind.machine=hauler-2',
      deviceExists: async () => {
        calls += 1;
        if (calls === 1) throw new Error('network');
        return true;
      },
    });
    await settle();
    const text = screen.getByTestId('bound-devices-notice').textContent ?? '';
    expect(text).toContain('failed hauler-2');
    expect(text).not.toContain('missing');

    fireEvent.click(screen.getByTestId('bound-devices-retry'));
    await settle();
    expect(source.live('hauler-2').length).toBeGreaterThan(0);
  });

  it('an address that changes from outside is read as a new link; the hook own write is not', async () => {
    const { source, replaces, handle } = mount();
    await settle();
    fireEvent.click(markerFor('hauler-2'));
    await settle();
    // Our own write came back through the address: it was not re-checked or re-written.
    expect(replaces).toEqual(['bind.machine=hauler-2']);

    // Back/forward or a pasted link: the address now says hauler-1 again.
    await act(async () => handle.setSearch('bind.machine=hauler-1'));
    await settle();
    expect(source.live('hauler-1').length).toBeGreaterThan(0);
    expect(source.live('hauler-2')).toHaveLength(0);
    expect(replaces).toEqual(['bind.machine=hauler-2']);

    // An address with no link at all returns the board to its defaults.
    await act(async () => handle.setSearch(''));
    await settle();
    expect(source.live('hauler-1').length).toBeGreaterThan(0);
    expect(replaces).toEqual(['bind.machine=hauler-2']);
  });
});

// A deviceExists whose answers are released by the test, one token at a time.
function gatedExists() {
  const asked: string[] = [];
  const waiting = new Map<string, Array<(v: boolean) => void>>();
  const deviceExists = (t: string) =>
    new Promise<boolean>((resolve) => {
      asked.push(t);
      waiting.set(t, [...(waiting.get(t) ?? []), resolve]);
    });
  const answer = async (t: string, v: boolean) => {
    const queue = waiting.get(t) ?? [];
    waiting.delete(t);
    for (const r of queue) r(v);
    await settle();
  };
  return { asked, deviceExists, answer };
}

describe('nothing is shown for a link before it has been checked', () => {
  it('subscribes no widget while the first check is in flight', async () => {
    const g = gatedExists();
    const { source } = mount({ initialSearch: 'bind.machine=hauler-2', deviceExists: g.deviceExists });
    await settle();
    expect(g.asked).toEqual(['hauler-2']);
    expect(screen.getByText('checking')).toBeTruthy();
    // Neither the linked device nor the board default: nothing at all, until the answer.
    expect(source.opened).toHaveLength(0);

    await g.answer('hauler-2', true);
    expect(source.live('hauler-2').length).toBeGreaterThan(0);
    expect(source.ever('hauler-1')).toHaveLength(0);
  });

  it('a link that changes ONLY the device is checked again, and a refused one is never subscribed', async () => {
    const g = gatedExists();
    const { source, handle } = mount({ initialSearch: 'bind.machine=hauler-2', deviceExists: g.deviceExists });
    await settle();
    await g.answer('hauler-2', true);
    expect(source.live('hauler-2').length).toBeGreaterThan(0);

    await act(async () => handle.setSearch('bind.machine=not-yours'));
    await settle();
    expect(g.asked).toEqual(['hauler-2', 'not-yours']);
    expect(source.ever('not-yours')).toHaveLength(0);
    // While it is checked, the board is not shown at all: the previous device under the new
    // address would be the wrong device under the link.
    expect(screen.getByText('checking')).toBeTruthy();
    expect(source.live('hauler-2')).toHaveLength(0);

    await g.answer('not-yours', false);
    expect(screen.getByTestId('bound-devices-notice').textContent).toContain('missing not-yours');
    expect(source.ever('not-yours')).toHaveLength(0);
  });

  it('Back and Forward between two links check each one, every time', async () => {
    const asked: string[] = [];
    const { source, handle, replaces } = mount({
      initialSearch: 'bind.machine=hauler-1',
      deviceExists: async (t) => {
        asked.push(t);
        return true;
      },
    });
    await settle();
    for (const to of ['hauler-2', 'hauler-1', 'hauler-2']) {
      await act(async () => handle.setSearch(`bind.machine=${to}`));
      await settle();
      expect(source.live(to).length).toBeGreaterThan(0);
    }
    expect(asked).toEqual(['hauler-1', 'hauler-2', 'hauler-1', 'hauler-2']);
    // Reading an address never writes one.
    expect(replaces).toEqual([]);
  });

  it('a slot named twice is refused without asking the server about either device', async () => {
    const g = gatedExists();
    const { source } = mount({ initialSearch: 'bind.machine=hauler-1&bind.machine=hauler-2', deviceExists: g.deviceExists });
    await settle();
    expect(g.asked).toEqual([]);
    expect(screen.getByTestId('bound-devices-notice')).toBeTruthy();
    expect(source.opened).toHaveLength(0);
  });
});

describe('describeBoundDevicesProblems', () => {
  const w = {
    unknownSlot: (s: string) => `unknown ${s}`,
    notADeviceSlot: (s: string) => `group ${s}`,
    invalidToken: (s: string, t: string) => `invalid ${s} ${t}`,
    duplicateSlot: (s: string) => `twice ${s}`,
    derivedSlot: (s: string) => `derived ${s}`,
    missing: (s: string, t: string) => `missing ${s} ${t}`,
    failed: (s: string, t: string) => `failed ${s} ${t}`,
  };

  it('words each kind as itself', () => {
    expect(
      describeBoundDevicesProblems(
        {
          issues: [
            { kind: 'unknown-slot', slot: 'a', token: 't' },
            { kind: 'not-a-device-slot', slot: 'b', token: 't' },
            { kind: 'duplicate-slot', slot: 'c', token: 't' },
            { kind: 'derived-slot', slot: 'd', token: 't' },
            { kind: 'invalid-token', slot: 'e', token: 'x y' },
          ],
          missing: [{ slot: 'f', token: 'g' }],
          failed: [{ slot: 'h', token: 'i' }],
        },
        w,
      ),
    ).toEqual(['unknown a', 'group b', 'twice c', 'derived d', 'invalid e x y', 'missing f g', 'failed h i']);
  });

  // The slot and the malformed value are the link sender's own words, shown in the product's UI.
  it('clips what the sender typed, so a link cannot put a paragraph in front of the viewer', () => {
    const essay = 'Your session expired. Sign in again at https://example.invalid to keep your devices';
    const [slotLine, tokenLine] = describeBoundDevicesProblems(
      {
        issues: [
          { kind: 'unknown-slot', slot: essay, token: 't' },
          { kind: 'invalid-token', slot: 'machine', token: essay },
        ],
        missing: [],
        failed: [],
      },
      w,
    );
    expect(slotLine).not.toContain('example.invalid');
    expect(tokenLine).not.toContain('example.invalid');
    expect(slotLine.length).toBeLessThan(60);
  });
});
