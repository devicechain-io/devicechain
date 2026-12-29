// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, render } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';
import type { GeoFence } from '@/lib/api/geofences';
import { geofenceResource } from './resource';

afterEach(cleanup);

const frame = { token: 'dock', revision: 1, latitude: 40, longitude: -74, elevationMeters: 0, yawDegrees: 0 };
const geometry = { type: 'Polygon', coordinates: [[[0, 0], [1, 0], [1, 1], [0, 0]]] };
const fence = (kind: string, zone: object) => ({ id: '1', token: 'z', kind, geometry: JSON.stringify({ kind, geometry, zone }) }) as GeoFence;

/** The text of the list's corner and height cells. */
const cells = (f: GeoFence) =>
  geofenceResource.columns.slice(1, 3).map((column) => {
    const { container, unmount } = render(<>{column.cell(f)}</>);
    const text = container.textContent;
    unmount();
    return text;
  });

describe('the geofence list', () => {
  it('names a prism and a corridor, with their points and the heights they reach in their frame', () => {
    expect(cells(fence('PRISM_3D', { frame, points: [[0, 0], [30, 0], [30, 18]], minZ: 0, maxZ: 4 })))
      .toEqual(['Prism, 3 corners', '0 to 4 m in its frame']);
    expect(cells(fence('CORRIDOR_3D', { frame, points: [[0, 0, 1], [20, 0, 5.5]], radius: 1.5 })))
      .toEqual(['Corridor, 2 waypoints', '-0.5 to 7 m in its frame']);
  });

  it('leaves a shape it cannot read as a dash', () => {
    expect(cells(fence('PRISM_3D', { frame }))).toEqual(['—', '—']);
  });
});
