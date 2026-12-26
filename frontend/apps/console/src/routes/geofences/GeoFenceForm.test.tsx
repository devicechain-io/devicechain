// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Runs under jsdom (set globally in vite.config.ts). The real i18n catalogs are
// wired in by importing the config for its side effect, so every assertion below
// is on the STRING AN OPERATOR SEES rather than on a translation key.
//
// Only two seams are faked:
//
//   1. the GraphQL transport (`gql`) — the module is spread through
//      `importOriginal`, so GraphQLRequestError, the token grammar and the rest
//      of the client stay genuine.
//
//   2. `./FenceMap` — MapLibre cannot run in jsdom (no WebGL, no canvas), and
//      the component loads it through a dynamic import that would never resolve
//      here.
//
// 🔴 WHAT THE FenceMap FAKE MAKES UNTESTABLE IN THIS FILE, and where it IS tested:
//
//   * the map INTERACTION itself — a click becoming a vertex, the projection, the
//     close gesture's pixel radius, the camera fit. The RULES behind all of it
//     live in `./geometry.ts` (`toVertex`, `isCloseGesture`, `boundsOf`) and are
//     pinned by `./geometry.test.ts` without a DOM; what remains inside FenceMap
//     is MapLibre wiring, which only a real browser can exercise.
//   * that MapLibre stays OUT of the console's entry chunk — that is a bundling
//     property, not a rendering one, and `bundle-boundaries.test.ts` is its gate.
//
// So the fake is deliberately inert: it renders ONE button that hands the form a
// vertex list the test staged. It reimplements no validation, no serialization
// and no geometry — every one of those runs for real below, which is the only
// reason the assertions on the document actually sent mean anything.
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { FenceMapProps } from './FenceMap';
import { MAX_FENCE_VERTICES, type Vertex } from './geometry';

// vi.mock factories are hoisted above the imports, so the doubles they close over
// have to be created in a hoisted block or they are still in their TDZ.
const { gqlMock, staged, tenantBasemap } = vi.hoisted(() => ({
  gqlMock: vi.fn(),
  // What the fake map will emit on its next click. The TEST supplies the ring;
  // the fake invents nothing.
  staged: { vertices: [] as { lng: number; lat: number }[] },
  // The tenant's effective basemap, as the context would hand it over.
  tenantBasemap: {
    value: null as { tileUrl?: string | null; attribution?: string | null; centerLat?: number | null; centerLon?: number | null; zoom?: number | null } | null,
  },
}));

vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql: (...args: unknown[]) => gqlMock(...args) };
});

// The tenant basemap arrives through context in the real app. Only the HOOK is
// faked — resolveBasemap/fallbackView above are the real ones, so the precedence
// rules run for real here rather than being reimplemented by a double.
vi.mock('@/auth/TenantProvider', () => ({
  useTenantBasemap: () => tenantBasemap.value,
}));

// The form's TokenField reads the entity token masks over whichever session is
// live, so it needs the auth flags. A geofence form is a TENANT-scoped screen, so
// that is the session it is given here — the same lane the real screen would use.
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ isAuthenticated: true, isIdentityAuthenticated: false }),
}));

// The fake reflects `disabled` and exposes `onClose` as a button. Both were
// props the form silently failed to wire, and a fake that ignored them could not
// have shown that — it would have made the form's omission invisible, which is
// the exact failure mode this file's header warns about.
//
// 🔴 That is why EVERY prop the form is responsible for computing is reflected here,
// including the ones no test asserted when they were added. `attribution` and the
// opening camera were the next two to arrive (ADR-079); a fake that took `tileUrl`
// alone would have let the form pass the tenant's credit line under a personal tile
// URL, and nothing here would have noticed.
vi.mock('./FenceMap', () => ({
  FenceMap: ({
    onChange,
    onClose,
    disabled,
    closed,
    tileUrl,
    tileUrlField,
    attribution,
    initialCenter,
    initialZoom,
    vertices,
  }: FenceMapProps) => (
    <div
      data-testid="fake-map"
      data-first-lat={vertices[0]?.lat ?? ''}
      data-disabled={String(!!disabled)}
      data-closed={String(!!closed)}
      data-tile-url={tileUrl ?? ''}
      data-tile-url-field={String(!!tileUrlField)}
      data-attribution={attribution ?? ''}
      data-initial-center={initialCenter ? initialCenter.join(',') : ''}
      data-initial-zoom={initialZoom === undefined ? '' : String(initialZoom)}
    >
      <button type="button" data-testid="fake-map-emit" onClick={() => onChange(staged.vertices)}>
        draw
      </button>
      <button type="button" data-testid="fake-map-close" onClick={() => onClose?.()}>
        close
      </button>
    </div>
  ),
}));

import { GraphQLRequestError } from '@devicechain/client';
import { GeoFenceForm } from './GeoFenceForm';
import type { GeoFence } from '@/lib/api/geofences';

afterEach(cleanup);
beforeEach(() => {
  gqlMock.mockReset();
  staged.vertices = [];
  tenantBasemap.value = null;
  // 🔴 The form seeds its basemap fields from localStorage AT MOUNT, so a test
  // that applies a tile URL would otherwise hand it to every test after it —
  // including ones asserting the no-basemap path. vitest.setup.ts installs a
  // deterministic in-memory store; this clears it between cases.
  window.localStorage.clear();
  // The default transport: token masks answer (TokenField asks for them on
  // mount), and every device-management mutation succeeds by echoing nothing
  // the form reads. Individual tests override this.
  gqlMock.mockImplementation((service: string) => {
    if (service === 'user-management/settings') return Promise.resolve({ tokenMasks: '{}' });
    return Promise.resolve({ createGeoFence: {}, updateGeoFence: {} });
  });
});

// ── Strings, exactly as an operator reads them ──────────────────────────────
const CLOSED_HINT = "Shape closed. Drag a corner to move it, or undo a corner to keep drawing.";
const UNDO_ACTION = 'Undo last point';
const UNREADABLE =
  'This geofence uses a shape this editor cannot draw. It is stored intact and is still ' +
  'enforced — only editing it here is unavailable. Leave it as it is rather than recreating it.';
const CREATE_ACTION = 'Create geofence';
const SAVE_ACTION = 'Save changes';
const BOUNDARY_LABEL = 'Boundary';

// ── Fixtures ────────────────────────────────────────────────────────────────
//
// 🔴 Longitude 12.4924 and latitude 41.8902 (the Colosseum) are BOTH individually
// valid as either coordinate — |lng| ≤ 180 and |lat| ≤ 90 hold for both numbers —
// so a [lat, lng] transposition cannot slip past on range alone. Only the exact
// ordered document asserted below catches it.
const ROME: Vertex[] = [
  { lng: 12.4924, lat: 41.8902 },
  { lng: 12.51, lat: 41.9 },
  { lng: 12.48, lat: 41.88 },
];
const ROME_RING = [
  [12.4924, 41.8902],
  [12.51, 41.9],
  [12.48, 41.88],
  [12.4924, 41.8902],
];

const OUTER_RING = ROME_RING;
// A second, smaller ring inside the first — a HOLE. Well-formed on its own; it is
// the SECOND ring that this editor refuses, not any defect in it.
const HOLE_RING = [
  [12.492, 41.889],
  [12.4925, 41.889],
  [12.4925, 41.8895],
  [12.492, 41.889],
];

function polygonDoc(rings: number[][][]): string {
  return JSON.stringify({
    kind: 'POLYGON_2D',
    geometry: { type: 'Polygon', coordinates: rings },
  });
}

function fence(overrides: Partial<GeoFence> = {}): GeoFence {
  return {
    id: 'gf-1',
    token: 'yard-perimeter',
    name: 'Yard perimeter',
    description: null,
    geometry: polygonDoc([OUTER_RING]),
    kind: 'POLYGON_2D',
    metadata: null,
    createdAt: '2026-08-09T12:00:00Z',
    ...overrides,
  };
}

// The mutation calls actually sent to device-management. TokenField's mask lookup
// goes to a different service, so filtering by service keeps that noise out.
function fenceCalls(): unknown[][] {
  return gqlMock.mock.calls.filter(
    (call) => call[0] === 'device-management' && !String(call[1]).includes('geoFenceKinds'),
  );
}

function requestFrom(call: unknown[]): { token: string; geometry: string; metadata?: unknown } {
  return (call[2] as { request: { token: string; geometry: string; metadata?: unknown } }).request;
}

function button(name: string): HTMLButtonElement {
  return screen.getByRole('button', { name }) as HTMLButtonElement;
}

// Stage a ring and hand it to the form the way the map would.
function draw(vertices: Vertex[]) {
  staged.vertices = vertices;
  fireEvent.click(screen.getByTestId('fake-map-emit'));
}

describe('GeoFenceForm height range', () => {
  const TOGGLE = 'Limit by height (Preview)';
  const LOWEST = 'Lowest height (m)';
  const HIGHEST = 'Highest height (m)';
  const prism = JSON.stringify({
    kind: 'POLYGON_2_5D',
    geometry: { type: 'Polygon', coordinates: [ROME_RING] },
    altitude: { minMeters: 10, maxMeters: 120 },
  });
  function serve(geoFenceKinds: string[]) {
    gqlMock.mockImplementation((service: string) =>
      Promise.resolve(service === 'user-management/settings'
        ? { tokenMasks: '{}' }
        : { geoFenceKinds, createGeoFence: {}, updateGeoFence: {} }));
  }

  it('is not offered where the instance does not accept it', async () => {
    serve(['POLYGON_2D']);
    render(<GeoFenceForm onDone={vi.fn()} />);
    await waitFor(() => expect(gqlMock.mock.calls.some((c) => String(c[1]).includes('geoFenceKinds'))).toBe(true));
    await screen.findByTestId('fake-map');
    expect(screen.queryByLabelText(TOGGLE)).toBeNull();
  });

  it('saves a flat fence, with no error, while a pod of the previous release answers', async () => {
    const message = 'Cannot query field "geoFenceKinds" on type "Query".';
    gqlMock.mockImplementation((service: string, document: unknown) =>
      service === 'user-management/settings'
        ? Promise.resolve({ tokenMasks: '{}' })
        : String(document).includes('geoFenceKinds')
          ? Promise.reject(new GraphQLRequestError(message, 200, [{ message }]))
          : Promise.resolve({ createGeoFence: {} }));
    const done = vi.fn();
    render(<GeoFenceForm onDone={done} />);
    fireEvent.change(await screen.findByLabelText('Token'), { target: { value: 'yard' } });
    draw(ROME);
    fireEvent.click(button(CREATE_ACTION));
    await waitFor(() => expect(done).toHaveBeenCalled());
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.queryByLabelText(TOGGLE)).toBeNull();
  });

  it('sends the range, and refuses to save one that is incomplete or upside down', async () => {
    serve(['POLYGON_2D', 'POLYGON_2_5D']);
    render(<GeoFenceForm onDone={vi.fn()} />);
    fireEvent.change(await screen.findByLabelText('Token'), { target: { value: 'air' } });
    draw(ROME);
    fireEvent.click(await screen.findByLabelText(TOGGLE));
    expect(button(CREATE_ACTION).disabled, 'no heights yet').toBe(true);
    fireEvent.change(screen.getByLabelText(LOWEST), { target: { value: '120' } });
    fireEvent.change(screen.getByLabelText(HIGHEST), { target: { value: '10' } });
    expect(button(CREATE_ACTION).disabled, 'upside down').toBe(true);
    expect(screen.getByTestId('fence-height-problem')).toBeTruthy();
    fireEvent.change(screen.getByLabelText(LOWEST), { target: { value: '-5.5' } });
    fireEvent.click(button(CREATE_ACTION));
    await waitFor(() => expect(fenceCalls()).toHaveLength(1));
    expect(JSON.parse(requestFrom(fenceCalls()[0]).geometry)).toEqual({
      kind: 'POLYGON_2_5D',
      geometry: { type: 'Polygon', coordinates: [ROME_RING] },
      altitude: { minMeters: -5.5, maxMeters: 10 },
    });
  });

  it('keeps an existing range when a corner moves, even where new ones are refused', async () => {
    serve(['POLYGON_2D']);
    render(<GeoFenceForm entity={fence({ geometry: prism, kind: 'POLYGON_2_5D' })} onDone={vi.fn()} />);
    draw([{ lng: 12.4, lat: 41.8 }, ...ROME.slice(1)]);
    fireEvent.click(await screen.findByRole('button', { name: SAVE_ACTION }));
    await waitFor(() => expect(fenceCalls()).toHaveLength(1));
    expect(JSON.parse(requestFrom(fenceCalls()[0]).geometry).altitude).toEqual({ minMeters: 10, maxMeters: 120 });
  });

  it('names only what was changed, for a flat fence too', async () => {
    render(<GeoFenceForm entity={fence({ name: 'Yard', description: 'Old' })} onDone={vi.fn()} />);
    fireEvent.change(await screen.findByLabelText('Name'), { target: { value: 'North yard' } });
    fireEvent.click(button(SAVE_ACTION));
    await waitFor(() => expect(fenceCalls()).toHaveLength(1));
    expect(requestFrom(fenceCalls()[0])).toEqual({ name: 'North yard' });
  });

  it('compares with what the form opened on, not with a later read of the fence', async () => {
    const view = render(<GeoFenceForm entity={fence({})} onDone={vi.fn()} />);
    view.rerender(<GeoFenceForm entity={fence({ geometry: prism, kind: 'POLYGON_2_5D', name: 'Elsewhere' })} onDone={vi.fn()} />);
    fireEvent.click(await screen.findByRole('button', { name: SAVE_ACTION }));
    await waitFor(() => expect(fenceCalls()).toHaveLength(1));
    expect(requestFrom(fenceCalls()[0])).toEqual({});
  });

  it('does not name an unchanged shape, so a rename is not refused', async () => {
    serve(['POLYGON_2D']);
    render(<GeoFenceForm entity={fence({ geometry: prism, kind: 'POLYGON_2_5D' })} onDone={vi.fn()} />);
    fireEvent.click(await screen.findByRole('button', { name: SAVE_ACTION }));
    await waitFor(() => expect(fenceCalls()).toHaveLength(1));
    expect('geometry' in requestFrom(fenceCalls()[0])).toBe(false);
  });

  it('refuses to edit a fence whose range it cannot read', async () => {
    render(<GeoFenceForm entity={fence({ geometry: prism.replace('"maxMeters":120', '"top":120') })} onDone={vi.fn()} />);
    expect(await screen.findByText(UNREADABLE)).toBeTruthy();
  });
});

describe('GeoFenceForm box in a local frame', () => {
  const FRAME = {
    id: 'lf-1', token: 'race-course', name: 'Race course', description: null, revision: 3,
    latitude: 35.25, longitude: -115.75, elevationMeters: 800, yawDegrees: 0, createdAt: '2026-12-01T12:00:00Z',
  };
  const size = { depth: 1.4, width: 9, height: 6 };
  const stored = JSON.stringify({
    kind: 'BOX_3D',
    geometry: { type: 'Polygon', coordinates: [ROME_RING] },
    box: { frame: { token: 'race-course', revision: 2 }, center: { x: 40, y: 0, z: 3 }, headingDegrees: 90, size },
  }).replace('"revision":2', '"revision":2,"latitude":35.5,"longitude":-115.75,"elevationMeters":800,"yawDegrees":0');
  const boxFence = (geometry = stored) => fence({ geometry, kind: 'BOX_3D' });
  function serve(geoFenceKinds: string[]) {
    gqlMock.mockImplementation((service: string) =>
      Promise.resolve(service === 'user-management/settings'
        ? { tokenMasks: '{}' }
        : {
            geoFenceKinds, createGeoFence: {}, updateGeoFence: {},
            localFrames: { results: [FRAME], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } },
          }));
  }
  const saves = () => fenceCalls().filter((c) => (c[2] as { request?: unknown } | undefined)?.request);
  const type = (label: string, value: string) =>
    fireEvent.change(screen.getByLabelText(label), { target: { value } });

  it('is offered only where the instance accepts it', async () => {
    serve(['POLYGON_2D', 'POLYGON_2_5D']);
    render(<GeoFenceForm onDone={vi.fn()} />);
    await screen.findByLabelText('Limit by height (Preview)');
    expect(screen.queryByText('Box in a local frame (Preview)')).toBeNull();
  });

  it('sends the frame, centre, heading and size, and no outline of its own', async () => {
    serve(['POLYGON_2D', 'POLYGON_2_5D', 'BOX_3D']);
    render(<GeoFenceForm onDone={vi.fn()} />);
    fireEvent.change(await screen.findByLabelText('Token'), { target: { value: 'gate-1' } });
    fireEvent.click(await screen.findByText('Box in a local frame (Preview)'));
    fireEvent.click(await screen.findByLabelText('Local frame'));
    fireEvent.click(await screen.findByRole('button', { name: /Race course/ }));
    type('Centre x (m)', '40');
    type('Centre z (m)', '3');
    type('Heading (degrees)', '90');
    type('Depth (m)', '1.4');
    type('Width (m)', '9');
    expect(button(CREATE_ACTION).disabled, 'no height yet').toBe(true);
    type('Height (m)', '6');
    fireEvent.click(button(CREATE_ACTION));
    await waitFor(() => expect(saves()).toHaveLength(1));
    expect(JSON.parse(requestFrom(saves()[0]).geometry)).toEqual({
      kind: 'BOX_3D',
      box: { frame: { token: 'race-course' }, center: { x: 40, y: 0, z: 3 }, headingDegrees: 90, size },
    });
  });

  it('says when the frame has moved, and a rename leaves the box where it was saved', async () => {
    serve(['POLYGON_2D']);
    render(<GeoFenceForm entity={boxFence()} onDone={vi.fn()} />);
    expect((await screen.findByTestId('fence-box-frame-moved')).textContent).toMatch(/has moved/);
    fireEvent.click(button(SAVE_ACTION));
    await waitFor(() => expect(saves()).toHaveLength(1));
    expect('geometry' in requestFrom(saves()[0])).toBe(false);
  });

  it('draws the box where it was saved, and where a change would put it', async () => {
    serve(['BOX_3D']);
    // The same token and revision number on another site: a frame deleted and made again.
    render(<GeoFenceForm entity={boxFence(stored.replace('"revision":2', '"revision":3'))} onDone={vi.fn()} />);
    await screen.findByTestId('fence-box-frame-moved');
    const drawnAt = () => Number(screen.getByTestId('fake-map').dataset.firstLat).toFixed(2);
    expect(drawnAt()).toBe('35.50');
    type('Centre z (m)', '4');
    expect(drawnAt()).toBe('35.25');
  });

  it('does not say a frame has moved when only its revision number differs', async () => {
    serve(['BOX_3D']);
    render(<GeoFenceForm entity={boxFence(stored.replace('"latitude":35.5', '"latitude":35.25'))} onDone={vi.fn()} />);
    await screen.findByText('Race course');
    expect(screen.queryByTestId('fence-box-frame-moved')).toBeNull();
  });

  it('refuses to edit a box it cannot read', async () => {
    serve(['BOX_3D']);
    render(<GeoFenceForm entity={fence({ geometry: stored.replace('"depth":1.4', '"length":1.4'), kind: 'BOX_3D' })} onDone={vi.fn()} />);
    expect(await screen.findByText(UNREADABLE)).toBeTruthy();
  });
});

describe('GeoFenceForm', () => {
  // ── 1. THE SAFETY CASE ────────────────────────────────────────────────────
  //
  // 🔴 updateGeoFence is a FULL REPLACE. A fence whose geometry this editor
  // cannot represent must therefore not open at all: an editor that showed a
  // blank map would destroy the stored shape on the first save. A hole-bearing
  // polygon is the concrete case — readable as a document, not representable as
  // the single open ring this editor edits.
  it('refuses to edit a geometry it cannot represent, offering no way to save', async () => {
    render(<GeoFenceForm entity={fence({ geometry: polygonDoc([OUTER_RING, HOLE_RING]) })} onDone={vi.fn()} />);

    expect(await screen.findByText(UNREADABLE)).toBeTruthy();
    // No editor and, crucially, no save: there must be nothing to press.
    expect(screen.queryByTestId('fake-map-emit')).toBeNull();
    expect(screen.queryByRole('button', { name: SAVE_ACTION })).toBeNull();
    // 🔴 queryByLabelText(BOUNDARY_LABEL) is deliberately NOT used here. The
    // Boundary field carries no htmlFor — `label[for]` must reference a LABELABLE
    // element and the drawing surface is a div, so the map is named by its own
    // role="application" + aria-label instead. A label-text query would therefore
    // return null whether the editor is on the page or not, making it a check
    // that cannot fail. The label's TEXT is a real signal; its association is not.
    expect(screen.queryByText(BOUNDARY_LABEL)).toBeNull();
  });

  // The counterweight. Without it the test above would pass just as well because
  // the fixture was malformed in some unrelated way (a bad kind, an unclosed
  // ring, a typo in the envelope) — the SAME document minus the hole has to open
  // normally, so the hole is provably what did the refusing.
  it('opens the editor for the same document without the hole', async () => {
    render(<GeoFenceForm entity={fence({ geometry: polygonDoc([OUTER_RING]) })} onDone={vi.fn()} />);

    expect(await screen.findByTestId('fake-map-emit')).toBeTruthy();
    expect(screen.getByText(BOUNDARY_LABEL)).toBeTruthy();
    expect(screen.queryByText(UNREADABLE)).toBeNull();
    expect(button(SAVE_ACTION).disabled).toBe(false);
  });

  // ── 2. THE DOCUMENT ACTUALLY SENT ─────────────────────────────────────────
  it('sends a closed [longitude, latitude] ring in the kind envelope', async () => {
    const onDone = vi.fn();
    render(<GeoFenceForm onDone={onDone} />);

    fireEvent.change(await screen.findByLabelText('Token'), { target: { value: 'rome-yard' } });
    draw(ROME);
    fireEvent.click(button(CREATE_ACTION));

    await waitFor(() => expect(fenceCalls()).toHaveLength(1));
    const request = requestFrom(fenceCalls()[0]);
    expect(request.token).toBe('rome-yard');

    const doc = JSON.parse(request.geometry) as {
      kind: string;
      geometry: { type: string; coordinates: number[][][] };
    };
    expect(doc.kind).toBe('POLYGON_2D');
    expect(doc.geometry.type).toBe('Polygon');
    expect(doc.geometry.coordinates).toHaveLength(1);

    const ring = doc.geometry.coordinates[0];
    // 3 drawn corners become 4 positions, and the last is the first again.
    expect(ring).toHaveLength(4);
    expect(ring[3]).toEqual(ring[0]);
    // The whole ring, in order: this is what a transposition fails.
    expect(ring).toEqual(ROME_RING);

    // The counterweight to every negative case in this file: the happy path
    // really did complete, with the token the operator typed.
    expect(onDone).toHaveBeenCalledWith('Geofence “rome-yard” created');
  });

  // ── 3. SAVE IS GATED ON A VALID RING ──────────────────────────────────────
  //
  // The token is filled FIRST so the ring is the only gate left — otherwise the
  // empty-token guard would be doing the refusing and the ring rule could be
  // absent without the test noticing. Asserting the CHANGE from disabled to
  // enabled is what makes this fail if the gate is removed entirely.
  it('enables the save only once the ring has three corners', async () => {
    render(<GeoFenceForm onDone={vi.fn()} />);

    fireEvent.change(await screen.findByLabelText('Token'), { target: { value: 'rome-yard' } });
    expect(button(CREATE_ACTION).disabled, 'nothing drawn').toBe(true);

    draw(ROME.slice(0, 1));
    expect(button(CREATE_ACTION).disabled, 'one corner').toBe(true);

    draw(ROME.slice(0, 2));
    expect(button(CREATE_ACTION).disabled, 'two corners').toBe(true);

    draw(ROME);
    expect(button(CREATE_ACTION).disabled, 'three corners closes to a ring').toBe(false);
  });

  // ── 4. METADATA SURVIVES AN EDIT ──────────────────────────────────────────
  //
  // 🔴 THE CLAIM IS UNCHANGED AND THE MECHANISM IS INVERTED, WHICH IS WHY THIS
  // ASSERTION FLIPPED. Metadata the form never displays must survive an edit. It used
  // to survive because the form RE-SENT it — updateGeoFence replaced every field it
  // named, so an omitted one was a deleted one. The update is partial now, so a field
  // the request does not name is left alone, and re-sending metadata would mean writing
  // back a copy read when this form opened over whatever it has become since.
  //
  // So the test asserts the request does NOT carry it. A test still asserting the old
  // shape would be demanding the client keep doing the risky thing, and would go green
  // on exactly the regression that reintroduced it.
  it('leaves metadata out of an edit, so the server keeps what it holds', async () => {
    const metadata = '{"site":"rome-yard","installedBy":"ops","costCentre":"CC-4417"}';
    render(<GeoFenceForm entity={fence({ metadata })} onDone={vi.fn()} />);

    fireEvent.click(await screen.findByRole('button', { name: SAVE_ACTION }));

    await waitFor(() => expect(fenceCalls()).toHaveLength(1));
    const call = fenceCalls()[0];
    // The existing token is the mutation's first argument, alongside the request.
    expect((call[2] as { token: string }).token).toBe('yard-perimeter');

    const request = requestFrom(call);
    expect('metadata' in request).toBe(false);
    // Neither is the ring the operator did not touch: someone may have reshaped the fence since.
    expect('geometry' in request).toBe(false);
  });

  it('sends a reshaped ring', async () => {
    render(<GeoFenceForm entity={fence({})} onDone={vi.fn()} />);
    draw([{ lng: 12.4, lat: 41.8 }, ...ROME.slice(1)]);
    fireEvent.click(await screen.findByRole('button', { name: SAVE_ACTION }));
    await waitFor(() => expect(fenceCalls()).toHaveLength(1));
    const { geometry } = JSON.parse(requestFrom(fenceCalls()[0]).geometry);
    expect(geometry.coordinates[0]).toEqual([[12.4, 41.8], ...ROME_RING.slice(1, 3), [12.4, 41.8]]);
  });

  // ── 5. A SERVER REFUSAL IS VISIBLE AND RECOVERABLE ────────────────────────
  it('surfaces a server error inline and leaves the form usable', async () => {
    gqlMock.mockImplementation((service: string) => {
      if (service === 'user-management/settings') return Promise.resolve({ tokenMasks: '{}' });
      return Promise.reject(new GraphQLRequestError('Request failed (503)', 503));
    });

    const onDone = vi.fn();
    render(<GeoFenceForm onDone={onDone} />);

    fireEvent.change(await screen.findByLabelText('Token'), { target: { value: 'rome-yard' } });
    draw(ROME);
    fireEvent.click(button(CREATE_ACTION));

    expect(await screen.findByText('Request failed (503)')).toBeTruthy();
    // The save did not "succeed quietly", and the form is still there to retry
    // from: the ring survived and the button is live again.
    expect(onDone).not.toHaveBeenCalled();
    expect(button(CREATE_ACTION).disabled).toBe(false);
    expect(screen.getByTestId('fake-map-emit')).toBeTruthy();
  });
});

// ── The close gesture ───────────────────────────────────────────────────────
//
// 🔴 These exist because the form ADVERTISED this gesture and did not implement
// it. The map's own aria-label tells the operator "click the first corner to
// close the shape", and FenceMap swallows that click before it can become a
// vertex — so with no onClose handler passed, the documented gesture produced no
// vertex, no state change and no feedback of any kind. Silent, and invisible to
// every other test here.
describe('closing the ring', () => {
  const closeIt = async () => {
    staged.vertices = ROME;
    fireEvent.click(await screen.findByTestId('fake-map-emit'));
    fireEvent.click(screen.getByTestId('fake-map-close'));
  };

  it('stops the map taking further corners and says so', async () => {
    render(<GeoFenceForm onDone={vi.fn()} />);
    // Before: drawing is live and nothing claims otherwise.
    expect((await screen.findByTestId('fake-map')).getAttribute('data-closed')).toBe('false');
    expect(screen.queryByText(CLOSED_HINT)).toBeNull();

    await closeIt();

    expect(screen.getByTestId('fake-map').getAttribute('data-closed')).toBe('true');
    expect(screen.getByText(CLOSED_HINT)).toBeTruthy();
    // 🔴 And it is still EDITABLE. Closing must not freeze the shape — an earlier
    // version conflated the two and made a finished ring unmodifiable.
    expect(screen.getByTestId('fake-map').getAttribute('data-disabled')).toBe('false');
  });

  it('does not discard the ring — a closed shape is still saveable', async () => {
    render(<GeoFenceForm onDone={vi.fn()} />);
    fireEvent.change(await screen.findByLabelText('Token'), { target: { value: 'rome-yard' } });
    await closeIt();
    await waitFor(() =>
      expect(
        (screen.getByRole('button', { name: CREATE_ACTION }) as HTMLButtonElement).disabled,
      ).toBe(false),
    );
  });

  it('reopens for drawing when a corner is undone', async () => {
    render(<GeoFenceForm onDone={vi.fn()} />);
    await closeIt();
    expect(screen.getByTestId('fake-map').getAttribute('data-closed')).toBe('true');

    fireEvent.click(screen.getByRole('button', { name: UNDO_ACTION }));

    expect(screen.getByTestId('fake-map').getAttribute('data-closed')).toBe('false');
    expect(screen.queryByText(CLOSED_HINT)).toBeNull();
  });

  it('opens an EXISTING fence closed, so a click cannot append to a finished ring', async () => {
    // The counterweight to the create tests above, which all start open: the
    // initial state is derived, not hardcoded to either value.
    render(<GeoFenceForm entity={fence({ geometry: polygonDoc([OUTER_RING]) })} onDone={vi.fn()} />);
    expect((await screen.findByTestId('fake-map')).getAttribute('data-closed')).toBe('true');
  });

  // 🔴 THE REGRESSION THIS SEPARATION EXISTS TO PREVENT. The form used to pass
  // `busy || closed` as `disabled`, so a saved fence — which opens closed —
  // arrived with every corner frozen. Nothing could be dragged, nothing removed;
  // the only way to change a stored shape was to clear it and start again. No
  // test noticed, because the fake ignored both props.
  it('leaves an existing fence EDITABLE even though it opens closed', async () => {
    render(<GeoFenceForm entity={fence({ geometry: polygonDoc([OUTER_RING]) })} onDone={vi.fn()} />);
    const fake = await screen.findByTestId('fake-map');
    expect(fake.getAttribute('data-closed')).toBe('true');
    expect(fake.getAttribute('data-disabled')).toBe('false');
  });

  it('freezes the map only while a save is in flight', async () => {
    let release: (v: unknown) => void = () => {};
    gqlMock.mockImplementation((service: string) => {
      if (service === 'user-management/settings') return Promise.resolve({ tokenMasks: '{}' });
      return new Promise((res) => {
        release = res;
      });
    });
    render(<GeoFenceForm entity={fence({ geometry: polygonDoc([OUTER_RING]) })} onDone={vi.fn()} />);
    const save = await screen.findByRole('button', { name: SAVE_ACTION });
    expect(screen.getByTestId('fake-map').getAttribute('data-disabled')).toBe('false');

    fireEvent.click(save);
    await waitFor(() =>
      expect(screen.getByTestId('fake-map').getAttribute('data-disabled')).toBe('true'),
    );
    release({ updateGeoFence: {} });
  });
});

// ── The corner counter and the basemap fields ───────────────────────────────
describe('the corner counter', () => {
  it('counts the corners the operator placed, not the positions sent', () => {
    // 🔴 The wire carries a CLOSING position too, so a 3-corner ring is 4
    // positions. An earlier draft showed that 4, which disagreed with the list
    // column's "Corners: 3" for the same fence with nothing to bridge them.
    // The limit shown is correspondingly the corner limit, one below the
    // server's position limit — otherwise the UI offers a corner the server
    // refuses.
    render(<GeoFenceForm onDone={vi.fn()} />);
    staged.vertices = ROME;
    fireEvent.click(screen.getByTestId('fake-map-emit'));

    expect(screen.getByTestId('fence-vertex-count').textContent).toBe(
      `${ROME.length} of ${MAX_FENCE_VERTICES} corners`,
    );
    expect(MAX_FENCE_VERTICES).toBe(511);
  });

  it('uses the singular form for a single corner', () => {
    // The _one plural was unreachable while the counter reported positions
    // (which are 0 or >= 2, never 1). Counting corners makes it reachable, so it
    // is a string that can actually render rather than dead weight.
    render(<GeoFenceForm onDone={vi.fn()} />);
    staged.vertices = [ROME[0]];
    fireEvent.click(screen.getByTestId('fake-map-emit'));

    expect(screen.getByTestId('fence-vertex-count').textContent).toBe(
      `1 of ${MAX_FENCE_VERTICES} corners`,
    );
  });
});

describe('the basemap fields', () => {
  it('does not apply a tile URL until the field is left', async () => {
    // 🔴 The map is torn down and rebuilt whenever its style changes, so applying
    // per keystroke rebuilt it ~40 times while typing a template — each rebuild
    // firing real tile requests at a truncated URL and resetting the camera.
    // The credit line is seeded first so this test measures the BLUR and nothing else.
    // Without it the tile URL would be discarded as uncredited on commit, and the
    // assertion below would be reading the licence rule while claiming to read the
    // debounce — passing or failing for a reason it never mentions.
    window.localStorage.setItem('dc.geofence.tileAttribution', '© Mine');
    render(<GeoFenceForm onDone={vi.fn()} />);
    const input = (await screen.findByLabelText('Tile URL')) as HTMLInputElement;

    fireEvent.change(input, { target: { value: 'https://tiles.example.com/{z}/' } });
    expect(input.value).toBe('https://tiles.example.com/{z}/'); // the draft follows the keyboard
    expect(screen.getByTestId('fake-map').getAttribute('data-tile-url')).toBe('');

    fireEvent.blur(input);
    expect(screen.getByTestId('fake-map').getAttribute('data-tile-url')).toBe(
      'https://tiles.example.com/{z}/',
    );
  });

  it('remembers the applied tile URL in this browser only', () => {
    render(<GeoFenceForm onDone={vi.fn()} />);
    const input = screen.getByLabelText('Tile URL');
    fireEvent.change(screen.getByLabelText('Attribution'), { target: { value: '© Mine' } });
    fireEvent.change(input, { target: { value: 'https://tiles.example.com/a.png' } });
    expect(window.localStorage.getItem('dc.geofence.tileUrl')).toBeNull(); // not yet
    fireEvent.blur(input);
    expect(window.localStorage.getItem('dc.geofence.tileUrl')).toBe(
      'https://tiles.example.com/a.png',
    );
    expect(window.localStorage.getItem('dc.geofence.tileAttribution')).toBe('© Mine');
  });
});

// ── Escapability ────────────────────────────────────────────────────────────
describe('a closed ring that loses corners', () => {
  // 🔴 THE DEAD-EDITOR TRAP. While closed, a map click does not add a corner.
  // Alt-remove the corners of a saved fence one by one and, without the reset,
  // the operator reaches an empty map with clicks inert, Undo and Clear both
  // disabled (nothing to undo), and no control anywhere that reopens drawing.
  // The form has to be abandoned. Removal happens on the MAP, so no button test
  // would have found this.
  it('reopens for drawing when it falls below three corners', async () => {
    render(<GeoFenceForm entity={fence({ geometry: polygonDoc([OUTER_RING]) })} onDone={vi.fn()} />);
    expect((await screen.findByTestId('fake-map')).getAttribute('data-closed')).toBe('true');

    staged.vertices = ROME.slice(0, 2); // what a removal leaves behind
    fireEvent.click(screen.getByTestId('fake-map-emit'));

    expect(screen.getByTestId('fake-map').getAttribute('data-closed')).toBe('false');
  });

  it('stays closed while it still encloses something', async () => {
    // The counterweight: without it, the test above would also pass against a
    // form that had simply stopped closing rings at all.
    render(<GeoFenceForm entity={fence({ geometry: polygonDoc([OUTER_RING]) })} onDone={vi.fn()} />);
    expect((await screen.findByTestId('fake-map')).getAttribute('data-closed')).toBe('true');

    staged.vertices = ROME; // still three corners
    fireEvent.click(screen.getByTestId('fake-map-emit'));

    expect(screen.getByTestId('fake-map').getAttribute('data-closed')).toBe('true');
  });

  it('leaves an emptied ring drawable rather than inert', async () => {
    render(<GeoFenceForm entity={fence({ geometry: polygonDoc([OUTER_RING]) })} onDone={vi.fn()} />);
    await screen.findByTestId('fake-map');
    staged.vertices = [];
    fireEvent.click(screen.getByTestId('fake-map-emit'));

    const fake = screen.getByTestId('fake-map');
    expect(fake.getAttribute('data-closed')).toBe('false');
    expect(fake.getAttribute('data-disabled')).toBe('false');
  });
});

describe('the edit hint', () => {
  it('is absent on an untouched map, where its gestures have no target', async () => {
    render(<GeoFenceForm onDone={vi.fn()} />);
    await screen.findByTestId('fake-map');
    expect(screen.queryByTestId('fence-edit-hint')).toBeNull();
  });

  it('appears once there is a corner to edit', async () => {
    render(<GeoFenceForm onDone={vi.fn()} />);
    staged.vertices = ROME;
    fireEvent.click(await screen.findByTestId('fake-map-emit'));
    expect(screen.getByTestId('fence-edit-hint')).toBeTruthy();
  });
});

// ── The basemap cascade (ADR-079) ───────────────────────────────────────────
//
// The editor's own two fields are a PERSONAL override, kept in localStorage, sitting
// on top of the tenant's basemap. What these assert is what the form hands the map —
// the real resolveBasemap/fallbackView run underneath, so the precedence rules are
// exercised rather than restated.

const TENANT_TILES = 'https://tenant.example.invalid/{z}/{x}/{y}.png';
const PERSONAL_TILES = 'https://personal.example.invalid/{z}/{x}/{y}.png';

describe('the personal basemap pair', () => {
  const missingCredit = "This tile URL has no credit line, so it is being ignored and the map is showing your tenant's basemap instead. Showing a provider's tiles without the attribution their licence requires is a licence violation, so the two are used together or not at all.";
  const orphanCredit = 'An attribution with no tile URL would be shown against a map this tenant did not choose. Set both, or clear both.';

  it.each([
    ['URL-only', PERSONAL_TILES, '   ', missingCredit],
    ['attribution-only', '', '© Mine', orphanCredit],
  ])('keeps preferences and applied tiles unchanged on %s draft blur', async (_, tileUrl, attribution, message) => {
    tenantBasemap.value = { tileUrl: TENANT_TILES, attribution: '© Tenant Tiles' };
    render(<GeoFenceForm entity={fence()} onDone={vi.fn()} />);
    const url = await screen.findByLabelText('Tile URL');
    const credit = screen.getByLabelText('Attribution');
    fireEvent.change(url, { target: { value: tileUrl } });
    fireEvent.change(credit, { target: { value: attribution } });
    fireEvent.blur(url);
    fireEvent.blur(credit);

    expect(window.localStorage.getItem('dc.geofence.tileUrl')).toBeNull();
    expect(window.localStorage.getItem('dc.geofence.tileAttribution')).toBeNull();
    const map = screen.getByTestId('fake-map');
    expect(map.getAttribute('data-tile-url')).toBe(TENANT_TILES);
    expect(map.getAttribute('data-attribution')).toBe('© Tenant Tiles');
    expect(screen.getByText(message)).toBeTruthy();
  });

  for (const editing of [false, true]) {
    it.each([
      ['URL-only', PERSONAL_TILES, '   '],
      ['attribution-only', '', '© Mine'],
    ])(`saves a fence with a %s basemap draft on ${editing ? 'edit' : 'create'}`, async (_, tileUrl, attribution) => {
      const onDone = vi.fn();
      render(<GeoFenceForm entity={editing ? fence() : undefined} onDone={onDone} />);
      if (!editing) {
        fireEvent.change(await screen.findByLabelText('Token'), { target: { value: 'rome-yard' } });
        draw(ROME);
      }
      fireEvent.change(screen.getByLabelText('Tile URL'), { target: { value: tileUrl } });
      fireEvent.change(screen.getByLabelText('Attribution'), { target: { value: attribution } });
      // Exercise submit directly, without a blur changing the applied preference.
      fireEvent.click(button(editing ? SAVE_ACTION : CREATE_ACTION));

      await waitFor(() => expect(onDone).toHaveBeenCalled());
      expect(fenceCalls()).toHaveLength(1);
      expect(requestFrom(fenceCalls()[0]).geometry).toBe(editing ? undefined : polygonDoc([ROME_RING]));
      expect(window.localStorage.getItem('dc.geofence.tileUrl')).toBeNull();
      expect(window.localStorage.getItem('dc.geofence.tileAttribution')).toBeNull();
    });
  }

  it('keeps the previous pair on partial blur and clears both together', async () => {
    window.localStorage.setItem('dc.geofence.tileUrl', PERSONAL_TILES);
    window.localStorage.setItem('dc.geofence.tileAttribution', '© Mine');
    tenantBasemap.value = { tileUrl: TENANT_TILES, attribution: '© Tenant Tiles' };
    render(<GeoFenceForm entity={fence()} onDone={vi.fn()} />);
    const url = await screen.findByLabelText('Tile URL');
    const credit = screen.getByLabelText('Attribution');

    fireEvent.change(url, { target: { value: '   ' } });
    fireEvent.blur(url);
    expect(window.localStorage.getItem('dc.geofence.tileUrl')).toBe(PERSONAL_TILES);
    expect(window.localStorage.getItem('dc.geofence.tileAttribution')).toBe('© Mine');
    expect(screen.getByTestId('fake-map').getAttribute('data-tile-url')).toBe(PERSONAL_TILES);
    expect(screen.getByTestId('fake-map').getAttribute('data-attribution')).toBe('© Mine');

    fireEvent.change(credit, { target: { value: '   ' } });
    fireEvent.blur(credit);
    expect(window.localStorage.getItem('dc.geofence.tileUrl')).toBeNull();
    expect(window.localStorage.getItem('dc.geofence.tileAttribution')).toBeNull();
    expect(screen.getByTestId('fake-map').getAttribute('data-tile-url')).toBe(TENANT_TILES);
    expect(screen.getByTestId('fake-map').getAttribute('data-attribution')).toBe('© Tenant Tiles');
    fireEvent.click(button(SAVE_ACTION));
    await waitFor(() => expect(fenceCalls()).toHaveLength(1));
  });

  it.each(['Tile URL', 'Attribution'])('persists and applies a complete pair together on %s blur', async (field) => {
    render(<GeoFenceForm entity={fence()} onDone={vi.fn()} />);
    fireEvent.change(await screen.findByLabelText('Tile URL'), { target: { value: PERSONAL_TILES } });
    fireEvent.change(screen.getByLabelText('Attribution'), { target: { value: '© Mine' } });
    expect(window.localStorage.getItem('dc.geofence.tileUrl')).toBeNull();
    expect(window.localStorage.getItem('dc.geofence.tileAttribution')).toBeNull();
    fireEvent.blur(screen.getByLabelText(field));

    expect(window.localStorage.getItem('dc.geofence.tileUrl')).toBe(PERSONAL_TILES);
    expect(window.localStorage.getItem('dc.geofence.tileAttribution')).toBe('© Mine');
    const map = screen.getByTestId('fake-map');
    expect(map.getAttribute('data-tile-url')).toBe(PERSONAL_TILES);
    expect(map.getAttribute('data-attribution')).toBe('© Mine');
    expect(screen.queryByTestId('geofence-tile-uncredited')).toBeNull();
    expect(screen.queryByTestId('geofence-tile-orphan-attribution')).toBeNull();
  });
});

describe('the tenant basemap', () => {
  it('is used when this browser has no personal override', async () => {
    tenantBasemap.value = { tileUrl: TENANT_TILES, attribution: '© Tenant Tiles' };
    render(<GeoFenceForm onDone={vi.fn()} />);

    const fake = await screen.findByTestId('fake-map');
    expect(fake.getAttribute('data-tile-url')).toBe(TENANT_TILES);
    expect(fake.getAttribute('data-attribution')).toBe('© Tenant Tiles');
    // The form owns the tile-URL field the no-tiles hint points at.
    expect(fake.getAttribute('data-tile-url-field')).toBe('true');
  });

  it('is overridden by this browser’s own tile URL', async () => {
    tenantBasemap.value = { tileUrl: TENANT_TILES, attribution: '© Tenant Tiles' };
    window.localStorage.setItem('dc.geofence.tileUrl', PERSONAL_TILES);
    window.localStorage.setItem('dc.geofence.tileAttribution', '© Mine');
    render(<GeoFenceForm onDone={vi.fn()} />);

    const fake = await screen.findByTestId('fake-map');
    expect(fake.getAttribute('data-tile-url')).toBe(PERSONAL_TILES);
    expect(fake.getAttribute('data-attribution')).toBe('© Mine');
  });

  // 🔴 The licence rule, at the surface an author actually types into, and it has TWO
  // halves. Pasting a tile URL into the personal field must not leave the TENANT's
  // credit line under it — and must not draw those tiles with no credit line either.
  // The second half is why the override is discarded whole rather than half-applied:
  // this tier is entered in the browser and never reaches the server's validation, so
  // there is nowhere else the pair can be enforced.
  it('ignores a personal tile URL that arrives with no credit line', async () => {
    tenantBasemap.value = { tileUrl: TENANT_TILES, attribution: '© Tenant Tiles' };
    window.localStorage.setItem('dc.geofence.tileUrl', PERSONAL_TILES);
    render(<GeoFenceForm onDone={vi.fn()} />);

    const fake = await screen.findByTestId('fake-map');
    expect(fake.getAttribute('data-tile-url')).toBe(TENANT_TILES);
    expect(fake.getAttribute('data-attribution')).toBe('© Tenant Tiles');
    // 🔴 And SAYS so. A rule this silent is indistinguishable from the field being
    // broken — which is the complaint that started this whole line of work.
    expect(screen.getByTestId('geofence-tile-uncredited')).toBeTruthy();
  });

  // 🔴 A SURVIVING MUTATION, found in review, and the more instructive of the two
  // controls. Dropping the `tileUrl` half of the condition — warning whenever the
  // ATTRIBUTION is blank, regardless of whether a URL was ever entered — passed the
  // whole suite, because no test rendered the form in the state nearly every user is
  // actually in: both fields empty, inheriting the tenant basemap.
  //
  // The lesson generalises past this test. A negative control proves a warning CAN be
  // absent; it does not prove it is absent on the input that will OCCUR. The case
  // below was picked because it exercises the feature; this one is picked because it
  // is the default.
  it('says nothing at all when no personal basemap has been entered', async () => {
    tenantBasemap.value = { tileUrl: TENANT_TILES, attribution: '© Tenant Tiles' };
    render(<GeoFenceForm onDone={vi.fn()} />);

    await screen.findByTestId('fake-map');
    expect(screen.queryByTestId('geofence-tile-uncredited')).toBeNull();
  });

  // The other control: the message must be capable of being absent WITH a URL set,
  // and the override must still work when it is complete. Without this, "always
  // ignore the personal URL" and "always show the warning" both pass.
  it('applies a personal tile source that brings its own credit line, with no warning', async () => {
    tenantBasemap.value = { tileUrl: TENANT_TILES, attribution: '© Tenant Tiles' };
    window.localStorage.setItem('dc.geofence.tileUrl', PERSONAL_TILES);
    window.localStorage.setItem('dc.geofence.tileAttribution', '© Mine');
    render(<GeoFenceForm onDone={vi.fn()} />);

    const fake = await screen.findByTestId('fake-map');
    expect(fake.getAttribute('data-tile-url')).toBe(PERSONAL_TILES);
    expect(fake.getAttribute('data-attribution')).toBe('© Mine');
    expect(screen.queryByTestId('geofence-tile-uncredited')).toBeNull();
  });

  it('opens a NEW fence at the tenant centre, in [longitude, latitude] order', async () => {
    tenantBasemap.value = { tileUrl: TENANT_TILES, attribution: '© T', centerLat: 33.7468, centerLon: -84.3903, zoom: 12 };
    render(<GeoFenceForm onDone={vi.fn()} />);

    const fake = await screen.findByTestId('fake-map');
    expect(fake.getAttribute('data-initial-center')).toBe('-84.3903,33.7468');
    expect(fake.getAttribute('data-initial-zoom')).toBe('12');
  });

  // 🔴 A fallback, never an override. Editing a fence in Rome from a tenant centred on
  // Atlanta must not open on Atlanta — the existing ring's bounds win.
  it('does NOT apply the tenant centre to a fence that already has a ring', async () => {
    tenantBasemap.value = { tileUrl: TENANT_TILES, attribution: '© T', centerLat: 33.7468, centerLon: -84.3903, zoom: 12 };
    render(<GeoFenceForm entity={fence({ geometry: polygonDoc([OUTER_RING]) })} onDone={vi.fn()} />);

    const fake = await screen.findByTestId('fake-map');
    expect(fake.getAttribute('data-initial-center')).toBe('');
  });

  // The counterweight: with nothing configured anywhere, the editor behaves exactly as
  // it did before this feature existed.
  it('passes no basemap at all when neither tier has one', async () => {
    render(<GeoFenceForm onDone={vi.fn()} />);

    const fake = await screen.findByTestId('fake-map');
    expect(fake.getAttribute('data-tile-url')).toBe('');
    expect(fake.getAttribute('data-initial-center')).toBe('');
  });
});
