// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Prisms and corridors in the geofence form, from the plan and the numbers to the confirmed write.
// Only the transport, the session and the map are doubles; the documents are the real ones.
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';
import type { GeoFence } from '@/lib/api/geofences';

const h = vi.hoisted(() => ({ gql: vi.fn(), stepUp: vi.fn() }));
vi.mock('@devicechain/client', async (original) => ({ ...(await original<object>()), gql: h.gql }));
vi.mock('@/auth/TenantProvider', () => ({ useTenantBasemap: () => null }));
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ isAuthenticated: true, isIdentityAuthenticated: false, logout: vi.fn(), stepUp: h.stepUp }),
}));
vi.mock('../FenceMap', () => ({ FenceMap: () => <div data-testid="fake-map" /> }));
const { GeoFenceForm } = await import('../GeoFenceForm');
// Loaded here, so that no test waits for the first load of a lazy part.
await Promise.all([import('./ZoneEditor'), import('./ZoneView')]);

const FRAME = {
  id: '7', token: 'dock', name: 'Loading dock', description: null, revision: 4,
  latitude: 40.1, longitude: -74.2, elevationMeters: 3, yawDegrees: 12.5, createdAt: '2026-12-01T12:00:00Z',
};
const ALL = ['POLYGON_2D', 'POLYGON_2_5D', 'BOX_3D', 'PRISM_3D', 'CORRIDOR_3D'];
const placement = { token: 'dock', revision: 4, latitude: 40.1, longitude: -74.2, elevationMeters: 3, yawDegrees: 12.5 };
const outline = { type: 'Polygon', coordinates: [[[0, 0], [1, 0], [1, 1], [0, 0]]] };
const stored = JSON.stringify({
  kind: 'CORRIDOR_3D', geometry: outline, zone: { frame: { ...placement, revision: 2 }, points: [[0, 0, 2], [20, 5, 6.5], [40, 5, 11]], radius: 1.5 },
});
const fence = (geometry = stored) => ({
  id: '1', token: 'crane-way', name: 'Crane way', description: null, geometry, kind: 'CORRIDOR_3D', metadata: null, createdAt: '2026-12-01T12:00:00Z',
}) as GeoFence;

type Vars = Record<string, never> & { geometry?: string; request: { geometry?: string } };
let answer: (geometry?: string) => string;
let write: () => Promise<unknown>;
const calls = (operation: string) => h.gql.mock.calls.filter((c) => new RegExp(`(query|mutation) ${operation}\\b`).test(String(c[1]))).map((c) => c[2] as Vars);

beforeEach(() => {
  vi.clearAllMocks();
  // The server's part of the document: the frame's placement and the outline on the map.
  answer = (geometry) => {
    if (!geometry) return stored;
    const doc = JSON.parse(geometry);
    return JSON.stringify({ kind: doc.kind, geometry: outline, zone: { ...doc.zone, frame: placement } });
  };
  write = () => Promise.resolve({ createGeoFence: { token: 'x' }, updateGeoFence: { token: 'x' } });
  serve(ALL);
});
afterEach(cleanup);

function serve(geoFenceKinds: string[]) {
  h.gql.mockImplementation((service: string, document: unknown, vars: Vars) => {
    const text = String(document);
    if (service === 'user-management/settings') return Promise.resolve({ tokenMasks: '{}' });
    if (text.includes('reviewZone(')) {
      return Promise.resolve({ reviewZone: { geometry: answer(vars.geometry), geometryDigest: 'd1e5', frameToken: 'dock', frameId: vars.geometry ? '7' : null, frameRevision: vars.geometry ? 4 : 2, fenceSetVersion: 12 } });
    }
    if (text.includes('zoneConfirmation')) return write();
    return Promise.resolve({
      geoFenceKinds, localFramesByToken: [FRAME], localFrames: { results: [FRAME], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } },
    });
  });
}

const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const press = (name: string | RegExp) => fireEvent.click(screen.getByRole('button', { name }));
const button = (name: string) => screen.getByRole('button', { name }) as HTMLButtonElement;
const PRISM = 'Prism in a local frame (Preview)';
const CORRIDOR = 'Corridor in a local frame (Preview)';

async function open(shape: string) {
  const done = vi.fn();
  render(<GeoFenceForm onDone={done} />);
  fireEvent.change(await screen.findByLabelText('ID'), { target: { value: 'bay-3' } });
  fireEvent.click(await screen.findByText(shape));
  fireEvent.click(await screen.findByLabelText('Local frame'));
  fireEvent.click(await screen.findByRole('button', { name: /Loading dock/ }));
  return done;
}
/** Fills the rows from the keyboard side alone. */
function points(add: string, rows: number[][]) {
  rows.forEach((row, i) => {
    press(add);
    row.forEach((v, axis) => type(`Point ${i + 1}, ${'xyz'[axis]} in metres`, String(v)));
  });
}
const confirmed = () => within(screen.getByTestId('zone-confirm-points')).getAllByRole('row').slice(1).map((r) => r.textContent);

describe('the zone editors', () => {
  it('are not offered while the instance does not list them, and a stored zone stays read-only', async () => {
    serve(['POLYGON_2D', 'POLYGON_2_5D', 'BOX_3D']);
    render(<GeoFenceForm onDone={vi.fn()} />);
    await screen.findByText('Box in a local frame (Preview)');
    expect(screen.queryByText(PRISM)).toBeNull();
    expect(screen.queryByText(CORRIDOR)).toBeNull();
    cleanup();
    render(<GeoFenceForm entity={fence()} onDone={vi.fn()} />);
    expect(await screen.findByText(/cannot be edited while this instance does not accept zones of its kind/)).toBeTruthy();
    // Switched off, it is still enforced, so it is still shown.
    expect((await screen.findByTestId('zone-plan')).getAttribute('aria-label')).toBe('Plan of the corridor with 3 waypoints');
    expect(document.body.textContent).toContain('dock, revision 2');
    expect(screen.queryByRole('button')).toBeNull();
  });

  it('wrap their shapes, whose names are wider than the panel they are chosen in', async () => {
    render(<GeoFenceForm onDone={vi.fn()} />);
    await screen.findByText(CORRIDOR);
    const shapes = screen.getByRole('radiogroup', { name: 'How to describe the fence' });
    expect(shapes.className.split(' ')).toContain('flex-wrap');
    expect(shapes.className.split(' ')).toContain('max-w-full');
  });

  it('keep a zone they cannot write back read-only', async () => {
    render(<GeoFenceForm entity={fence(stored.replace('"radius"', '"width":2,"radius"'))} onDone={vi.fn()} />);
    expect(await screen.findByText(/a shape this editor cannot draw/)).toBeTruthy();
    expect(screen.queryByRole('button')).toBeNull();
  });

  it('make a prism from numbers alone, and confirm what the server answered', async () => {
    const done = await open(PRISM);
    expect(screen.getByText(/to raise an alarm, and for nothing else/)).toBeTruthy();
    points('Add corner', [[0, 0], [30.25, 0], [30, 18]]);
    expect(document.activeElement).toBe(screen.getByLabelText('Point 3, x in metres'));
    expect(button('Review and confirm').disabled, 'no heights yet').toBe(true);
    type('Lowest height z (m)', '-1.5');
    type('Highest height z (m)', '9');
    press('Review and confirm');
    const dialog = await screen.findByRole('dialog');
    await screen.findByTestId('zone-confirm-points');
    for (const shown of ['bay-3', 'dock, revision 4', '-1.5 m to 9 m', '12', 'd1e5', '40.1, -74.2, 3\u00a0m, turned 12.5°']) expect(dialog.textContent).toContain(shown);
    expect(confirmed()).toEqual(['100', '230.250', '33018']);
    expect(calls('CreateZone')).toHaveLength(0);
    press('Confirm and create');
    await waitFor(() => expect(done).toHaveBeenCalled());
    const [{ request, zoneConfirmation }] = calls('CreateZone') as unknown as { request: { geometry: string; token: string }; zoneConfirmation: object }[];
    expect(zoneConfirmation).toEqual({ fenceToken: 'bay-3', geometryDigest: 'd1e5', frameToken: 'dock', frameId: '7', frameRevision: 4, fenceSetVersion: 12 });
    expect(request.geometry, 'the reviewed document is the one that is written').toBe(calls('ReviewZone')[0].geometry);
    expect(JSON.parse(request.geometry)).toEqual({ kind: 'PRISM_3D', zone: { frame: { token: 'dock', revision: 4 }, points: [[0, 0], [30.25, 0], [30, 18]], minZ: -1.5, maxZ: 9 } });
  });

  it('keep the height of every waypoint while the plan is used', async () => {
    await open(CORRIDOR);
    points('Add waypoint', [[0, 0, 2], [10, 5, 6.5]]);
    type('Radius around the line (m)', '1.5');
    const plan = screen.getByTestId('zone-plan');
    plan.getBoundingClientRect = () => ({ left: 0, top: 0, width: 400, height: 400 }) as DOMRect;
    // A new waypoint takes the height before it; a dragged one keeps its own.
    fireEvent.click(plan, { clientX: 300, clientY: 100 });
    const second = screen.getByTestId('zone-point-2');
    fireEvent.pointerDown(second, { pointerId: 1 });
    fireEvent.pointerMove(second, { pointerId: 1, clientX: 100, clientY: 300 });
    fireEvent.pointerUp(second, { pointerId: 1 });
    // One above the other: the plan names both.
    type('Point 3, x in metres', '0');
    type('Point 3, y in metres', '0');
    expect(screen.getByTestId('zone-point-3').textContent).toBe('1, 3');
    press('Review and confirm');
    await screen.findByTestId('zone-confirm-points');
    const { points: sent } = JSON.parse(calls('ReviewZone')[0].geometry!).zone;
    expect(sent.map((p: number[]) => p[2])).toEqual([2, 6.5, 6.5]);
    expect(sent[1].slice(0, 2)).not.toEqual([10, 5]);
    expect(confirmed()[0]).toBe('1002');
    expect(confirmed()[2]?.endsWith('6.5')).toBe(true);
  });

  it('say that a radius reaches below zero', async () => {
    render(<GeoFenceForm entity={fence(stored.replace('"radius":1.5', '"radius":2.5'))} onDone={vi.fn()} />);
    expect(await screen.findByText(/It reaches from -0.5 m to 13.5 m/)).toBeTruthy();
  });

  it('insert and remove a point in the middle', async () => {
    await open(CORRIDOR);
    points('Add waypoint', [[0, 0, 1], [10, 0, 3]]);
    press('Add a point after 1');
    type('Point 2, x in metres', '5');
    expect((screen.getByLabelText('Point 3, z in metres') as HTMLInputElement).value).toBe('3');
    press('Remove point 1');
    expect((screen.getByLabelText('Point 1, x in metres') as HTMLInputElement).value).toBe('5');
  });

  it('refuse to confirm an answer that is not the shape typed', async () => {
    answer = (geometry) => {
      const doc = JSON.parse(geometry!);
      doc.zone.points = doc.zone.points.map(([x, y]: number[]) => [x, y, 0]);
      return JSON.stringify({ ...doc, geometry: outline, zone: { ...doc.zone, frame: placement } });
    };
    await open(CORRIDOR);
    points('Add waypoint', [[0, 0, 2], [10, 5, 6.5]]);
    type('Radius around the line (m)', '1.5');
    press('Review and confirm');
    expect(await screen.findByText(/is not the shape in this form/)).toBeTruthy();
    expect(button('Confirm and create').disabled).toBe(true);
  });

  it('rename a stored zone without sending its shape, and ask for the second factor when the server does', async () => {
    const done = vi.fn();
    render(<GeoFenceForm entity={fence()} onDone={done} />);
    expect((await screen.findByRole('button', { name: 'Review and confirm' }) as HTMLButtonElement).disabled, 'nothing changed').toBe(true);
    type('Name', 'Crane way north');
    press('Review and confirm');
    await screen.findByTestId('zone-confirm-points');
    const refusal = { message: 'verify again', extensions: { code: 'STEP_UP_REQUIRED' } };
    write = () => Promise.reject(new GraphQLRequestError(refusal.message, 200, [refusal]));
    press('Confirm and save');
    // Saving a zone is no approval, so the request for a code does not call it one.
    expect(await screen.findByText('This action needs a fresh second factor')).toBeTruthy();
    expect(screen.queryByText(/Approving/)).toBeNull();
    press((await screen.findByRole('button', { name: /verify/i })).textContent!);
    h.stepUp.mockResolvedValue(undefined);
    fireEvent.change(await screen.findByLabelText(/code/i), { target: { value: '123456' } });
    fireEvent.submit(document.getElementById('step-up-code')!.closest('form')!);
    await waitFor(() => expect(document.getElementById('step-up-code')).toBeNull());
    expect(done).not.toHaveBeenCalled();
    write = () => Promise.resolve({ updateGeoFence: { token: 'crane-way' } });
    press('Confirm and save');
    await waitFor(() => expect(done).toHaveBeenCalled());
    expect(calls('ReviewZone')).toEqual([{ fenceToken: 'crane-way', geometry: undefined }]);
    expect(calls('UpdateZone')[1]).toEqual({
      token: 'crane-way', request: { name: 'Crane way north' },
      zoneConfirmation: { fenceToken: 'crane-way', geometryDigest: 'd1e5', frameToken: 'dock', frameId: '', frameRevision: 2, fenceSetVersion: 12 },
    });
  });

  it('show the reason of a refused write and read the zone again', async () => {
    render(<GeoFenceForm entity={fence()} onDone={vi.fn()} />);
    await screen.findByRole('button', { name: 'Review and confirm' });
    type('Point 2, z in metres', '7');
    press('Review and confirm');
    await screen.findByTestId('zone-confirm-points');
    write = () => Promise.reject(new Error('the fence set has changed since it was confirmed'));
    press('Confirm and save');
    expect(await screen.findByText(/fence set has changed/)).toBeTruthy();
    const before = calls('ReviewZone').length;
    press('Read it again');
    await waitFor(() => expect(calls('ReviewZone').length).toBeGreaterThan(before));
    await waitFor(() => expect(screen.queryByText(/fence set has changed/)).toBeNull());
    expect(JSON.parse(calls('UpdateZone')[0].request.geometry!).zone.points).toEqual([[0, 0, 2], [20, 5, 7], [40, 5, 11]]);
  });

  it.each([
    ['shape', stored.replace('[20,5,6.5]', '[21,5,6.5]')],
    ['frame revision', stored.replace('"revision":2', '"revision":3')],
  ])('does not replace a zone whose %s someone else has saved since', async (_, theirs) => {
    render(<GeoFenceForm entity={fence()} onDone={vi.fn()} />);
    await screen.findByRole('button', { name: 'Review and confirm' });
    type('Point 3, z in metres', '12');
    press('Review and confirm');
    await screen.findByTestId('zone-confirm-points');
    write = () => Promise.reject(new Error('the fence set has changed since it was confirmed'));
    const proposed = answer;
    answer = (geometry) => (geometry ? proposed(geometry) : theirs);
    press('Confirm and save');
    await screen.findByText(/fence set has changed/);
    press('Read it again');
    expect(await screen.findByText(/Reload the page before you go on/)).toBeTruthy();
    expect(button('Confirm and save').disabled).toBe(true);
    expect(calls('UpdateZone')).toHaveLength(1);
  });

  it('starts again from the saved record, so that a name changed back is sent', async () => {
    const page = render(<GeoFenceForm entity={fence()} onDone={vi.fn()} />);
    await screen.findByRole('button', { name: 'Review and confirm' });
    type('Name', 'Crane way north');
    press('Review and confirm');
    await screen.findByTestId('zone-confirm-points');
    press('Confirm and save');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    page.rerender(<GeoFenceForm entity={{ ...fence(), name: 'Crane way north' }} onDone={vi.fn()} />);
    expect((await screen.findByRole('button', { name: 'Review and confirm' }) as HTMLButtonElement).disabled).toBe(true);
    type('Name', 'Crane way');
    // A refresh that follows no save keeps what is typed.
    page.rerender(<GeoFenceForm entity={{ ...fence(), name: 'Crane way north' }} onDone={vi.fn()} />);
    press('Review and confirm');
    await screen.findByTestId('zone-confirm-points');
    press('Confirm and save');
    await waitFor(() => expect(calls('UpdateZone')).toHaveLength(2));
    expect(calls('UpdateZone')[1].request).toEqual({ name: 'Crane way' });
  });
});
