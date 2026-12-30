// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The heat map of a geofence's page. The page, its tabs and the panel are the real ones.
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { ToastProvider } from '@/components/ui/toast';
import { TooltipProvider } from '@/components/ui/tooltip';

const h = vi.hoisted(() => ({ gql: vi.fn(), claims: {} as object }));
vi.mock('@devicechain/client', async (original) => ({ ...(await original<object>()), gql: h.gql }));
vi.mock('@/auth/TenantProvider', () => ({ useTenantBasemap: () => null }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ isAuthenticated: true, isIdentityAuthenticated: false, claims: h.claims }) }));
vi.mock('@/lib/api/pickers', () => ({
  searchDevices: async () => ({ options: [{ value: 'fork-1', label: 'Forklift 1' }, { value: 'fork-2', label: 'Forklift 2' }], total: 2 }),
}));
vi.mock('../FenceMap', () => ({ FenceMap: () => <div /> }));
const { ResourceDetailPage } = await import('@/components/registry/ResourceDetailPage');
const { geofenceResource } = await import('../resource');
// The tab loads on demand; loaded here so that a busy machine does not time the first render.
await import('./HeatPanel');

const kept = { token: 'dock', revision: 2, latitude: 40.1, longitude: -74.2, elevationMeters: 3, yawDegrees: 12.5 };
const geometry = JSON.stringify({
  kind: 'PRISM_3D', geometry: { type: 'Polygon', coordinates: [[[0, 0], [1, 0], [1, 1], [0, 0]]] },
  zone: { frame: kept, points: [[0, 0], [20, 0], [20, 10]], minZ: 0, maxZ: 6 },
});
const fence = { id: '1', token: 'bay', name: 'Bay', description: null, geometry, kind: 'PRISM_3D', metadata: null, createdAt: '2026-12-01T12:00:00Z' };
const GRID = {
  cells: [{ x: 1, y: 0, deviceSeconds: 90 }, { x: 2, y: 3, deviceSeconds: 1500 }, { x: 0, y: 0, deviceSeconds: 0.3 }],
  creditedSeconds: 1590.3, coverage: 0.4418,
  excluded: { unsupported: 600, longGap: 900, invalidFix: 0, outsideXY: 480, outsideZ: 30 },
};
let grid: () => Promise<unknown>;
let kinds: string[];
const asked = () => h.gql.mock.calls.filter((c) => String(c[1]).includes('query LocalDwellGrid')).map((c) => c[2]);

beforeEach(() => {
  vi.clearAllMocks();
  h.claims = { tenant: 'acme', authorities: ['device:read', 'location:read'] };
  kinds = ['POLYGON_2D', 'PRISM_3D', 'CORRIDOR_3D'];
  grid = () => Promise.resolve({ localDwellGrid: GRID });
  h.gql.mockImplementation((service: string, document: unknown) => {
    if (String(document).includes('query LocalDwellGrid')) return grid();
    if (service === 'user-management/settings') return Promise.resolve({ tokenMasks: '{}' });
    // The live frame has been turned since the fence was saved.
    const frame = { ...kept, id: '7', name: 'Loading dock', description: null, revision: 3, yawDegrees: 50, createdAt: '2026-12-01T12:00:00Z' };
    return Promise.resolve({ geoFenceKinds: kinds, geoFencesByToken: [fence], localFrames: { results: [frame], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } } });
  });
});
afterEach(cleanup);

const page = () => render(
  <TooltipProvider><ToastProvider><ConfirmProvider>
    <MemoryRouter initialEntries={['/geofences/bay?tab=heat']}>
      <Routes><Route path="/geofences/:token" element={<ResourceDetailPage resource={geofenceResource} />} /></Routes>
    </MemoryRouter>
  </ConfirmProvider></ToastProvider></TooltipProvider>,
);
const SHOW = 'Show heat map';
async function show() {
  page();
  fireEvent.click(await screen.findByLabelText('Devices', { selector: '#heat-device' }));
  fireEvent.click(await screen.findByRole('button', { name: /Forklift 1/ }));
  fireEvent.click(screen.getByRole('button', { name: SHOW }));
}
const text = (id: string) => screen.getByTestId(id).textContent;

describe('the heat map tab', () => {
  it.each([
    ['the instance lists no prisms', () => { kinds = ['POLYGON_2D', 'BOX_3D']; }],
    ['the member is limited to part of the tenant', () => { h.claims = { ...h.claims, scopeAnchors: ['customer:a'] }; }],
    ['the member may not read positions', () => { h.claims = { tenant: 'acme', authorities: ['device:read'] }; }],
  ])('is not there when %s', async (_, arrange) => {
    arrange();
    page();
    await screen.findByRole('tab', { name: 'History' });
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(screen.queryByRole('tab', { name: /Heat map/ })).toBeNull();
  });

  it('asks in the placement the fence keeps, and shows time, legend, what was left out and every square', async () => {
    await show();
    await screen.findByTestId('heat-result');
    expect(asked()[0]).toMatchObject({
      deviceTokens: ['fork-1'], minX: 0, maxX: 20, minY: 0, maxY: 10, cellSize: 1, band: { minZ: 0, maxZ: 6 },
      frame: { latitude: 40.1, longitude: -74.2, elevationMeters: 3, yawDegrees: 12.5 },
    });
    expect(screen.getByText(/uses the placement the geofence keeps/)).toBeTruthy();
    expect(text('heat-totals')).toContain('44.2%');
    for (const left of ['More than 30 s between positions', 'Outside the area', 'two positions at one momentnone', 'Outside the heights']) expect(text('heat-excluded')).toContain(left);
    expect(screen.getByTestId('heat-legend').children).toHaveLength(5);
    const rows = within(screen.getByRole('table')).getAllByRole('row').slice(1).map((r) => r.textContent);
    expect(rows).toHaveLength(3);
    expect(rows[0]).toMatch(/^2 to 33 to 4/);
    expect(rows[2]).toContain('under 1 s');
  });

  it('gives every colour its own words when the longest time is one second', async () => {
    grid = () => Promise.resolve({ localDwellGrid: { ...GRID, cells: [{ x: 1, y: 0, deviceSeconds: 1 }, { x: 2, y: 0, deviceSeconds: 0.3 }] } });
    await show();
    const words = [...(await screen.findByTestId('heat-legend')).children].map((step) => step.textContent);
    expect(words).toEqual(['up to 0.0625 seconds', 'up to 0.125 seconds', 'up to 0.25 seconds', 'up to 0.5 seconds', 'up to 1 second, the longest']);
  });

  it('never leaves totals beside a failed question, and shows its reason', async () => {
    await show();
    await screen.findByTestId('heat-result');
    const message = 'the window holds more than 20000 location rows';
    grid = () => Promise.reject(new GraphQLRequestError(message, 200, [{ message }]));
    fireEvent.click(screen.getByRole('button', { name: SHOW }));
    expect(await screen.findByText(message)).toBeTruthy();
    expect(screen.queryByTestId('heat-result')).toBeNull();
    expect(screen.queryByText('Time counted')).toBeNull();
  });

  it('drops the answer as soon as the question changes, a late one included', async () => {
    let settle = (_: unknown) => {};
    grid = () => new Promise((resolve) => { settle = resolve; });
    await show();
    await waitFor(() => expect(asked()).toHaveLength(1));
    fireEvent.change(screen.getByLabelText('Highest height (m)'), { target: { value: '3' } });
    settle({ localDwellGrid: GRID });
    await waitFor(() => expect((screen.getByRole('button', { name: SHOW }) as HTMLButtonElement).disabled).toBe(false));
    expect(screen.queryByTestId('heat-result')).toBeNull();
  });
});
