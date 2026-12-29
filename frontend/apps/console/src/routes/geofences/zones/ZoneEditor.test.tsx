// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A stored prism or corridor in the geofence form, which shows it and does not edit it.
import '@/i18n/config';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { GeoFence } from '@/lib/api/geofences';

vi.mock('@devicechain/client', async (original) => ({
  ...(await original<object>()),
  gql: () => Promise.resolve({ geoFenceKinds: ['POLYGON_2D'], tokenMasks: '{}' }),
}));
vi.mock('@/auth/TenantProvider', () => ({ useTenantBasemap: () => null }));
vi.mock('../FenceMap', () => ({ FenceMap: () => <div data-testid="fake-map" /> }));
const { GeoFenceForm } = await import('../GeoFenceForm');
// Loaded here, so that no test waits for the first load of a lazy part.
await import('./ZoneView');

const placement = { token: 'dock', revision: 4, latitude: 40.1, longitude: -74.2, elevationMeters: 3, yawDegrees: 12.5 };
const outline = { type: 'Polygon', coordinates: [[[0, 0], [1, 0], [1, 1], [0, 0]]] };
const stored = JSON.stringify({
  kind: 'CORRIDOR_3D', geometry: outline, zone: { frame: { ...placement, revision: 2 }, points: [[0, 0, 2], [20, 5, 6.5], [40, 5, 11]], radius: 1.5 },
});
const fence = (geometry = stored) => ({
  id: '1', token: 'crane-way', name: 'Crane way', description: null, geometry, kind: 'CORRIDOR_3D', metadata: null, createdAt: '2026-12-01T12:00:00Z',
}) as GeoFence;

afterEach(cleanup);

describe('a stored zone in the geofence form', () => {
  it('is shown and cannot be edited', async () => {
    render(<GeoFenceForm entity={fence()} onDone={vi.fn()} />);
    expect(await screen.findByText(/cannot be edited while this instance does not accept zones of its kind/)).toBeTruthy();
    expect((await screen.findByTestId('zone-plan')).getAttribute('aria-label')).toBe('Plan of the corridor with 3 waypoints');
    expect(document.body.textContent).toContain('dock, revision 2');
    expect(screen.queryByRole('button')).toBeNull();
  });

  it('is refused whole when its document is not one the console knows', async () => {
    render(<GeoFenceForm entity={fence(stored.replace('"radius"', '"width":2,"radius"'))} onDone={vi.fn()} />);
    expect(await screen.findByText(/a shape this editor cannot draw/)).toBeTruthy();
    expect(screen.queryByTestId('zone-plan')).toBeNull();
  });
});
