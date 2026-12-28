// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { GeoFence } from '@/lib/api/geofences';

const { gqlMock } = vi.hoisted(() => ({ gqlMock: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: (...args: unknown[]) => gqlMock(...args),
}));

import { CrossingsPanel } from './CrossingsPanel';
import { formatLap, sincePrevious } from './crossings';

afterEach(cleanup);
beforeEach(() => gqlMock.mockReset());

const pass = (deviceToken: string, crossedAt: string, direction: 'FORWARD' | 'REVERSE' = 'FORWARD') => ({
  deviceToken, crossedAt, direction, speed: 33.96,
});
const fence = (kind: string) => ({ id: 'f-1', token: 'start', name: 'Start', kind, geometry: '{}' }) as unknown as GeoFence;
const show = (kind: string) => render(<MemoryRouter><CrossingsPanel entity={fence(kind)} /></MemoryRouter>);

describe('the crossings of a gate', () => {
  it('gives each lap from the same device going the same way', () => {
    const rows = [
      pass('drone-1', '2026-12-25T12:01:05.250Z'),
      pass('drone-1', '2026-12-25T12:00:40.000Z', 'REVERSE'),
      pass('drone-2', '2026-12-25T12:00:01.000Z'),
      pass('drone-1', '2026-12-25T12:00:00.000Z'),
    ];
    expect(sincePrevious(rows)).toEqual([65250, null, null, null]);
    expect([formatLap(65250), formatLap(9004), formatLap(3661001)]).toEqual(['1:05.250', '0:09.004', '1:01:01.001']);
  });

  it('lists passages and completes a lap when the older page arrives', async () => {
    gqlMock
      .mockResolvedValueOnce({ gateCrossings: { crossings: [pass('drone-1', '2026-12-25T12:01:05.250Z')], hasMore: true, endCursor: 'c1' } })
      .mockResolvedValueOnce({ gateCrossings: { crossings: [pass('drone-1', '2026-12-25T12:00:00.000Z')], hasMore: false, endCursor: 'c2' } });
    show('BOX_3D');
    await screen.findByText('drone-1');
    expect(screen.queryByText('1:05.250')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Show older' }));
    await screen.findByText('1:05.250');
    const [first, second] = gqlMock.mock.calls.map((c) => c[2]);
    expect(second).toMatchObject({ gateToken: 'start', after: 'c1', startTime: first.startTime, endTime: first.endTime });
    expect(screen.queryByRole('button', { name: 'Show older' })).toBeNull();
  });

  it('says why a fence of another shape has none, and does not ask', () => {
    show('POLYGON_2D');
    expect(screen.getByText(/Only a box geofence is a gate/)).toBeTruthy();
    expect(gqlMock).not.toHaveBeenCalled();
  });

  it('shows a failure and not an empty list', async () => {
    gqlMock.mockRejectedValueOnce(new Error('down'));
    show('BOX_3D');
    await waitFor(() => expect(screen.getByRole('alert')).toBeTruthy());
    expect(screen.queryByText(/No device has passed/)).toBeNull();
  });
});
