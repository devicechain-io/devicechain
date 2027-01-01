// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The tenant alarm list names an alarm and its device the way the dashboard widget does: the
// authored alarm name and the device's name, and the key and token only when there is no name.
// Only the transport and the live feed are faked.
import '@/i18n/config';
import { act, cleanup, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const access = vi.hoisted(() => ({ scope: [] as string[], owners: vi.fn(), rooms: false }));
vi.mock('@/lib/api/room-fences', () => ({ roomOwnersOf: access.owners }));
vi.mock('@/lib/api/buildings-on', () => ({ readBuildingsOn: async () => true }));

vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ isAuthenticated: true, claims: { username: 'ann', authorities: ['*'], scopeAnchors: access.scope } }),
}));
vi.mock('@/lib/hooks/use-alarm-stream', () => ({ useAlarmStream: () => ({ status: 'live' }) }));

const names = vi.hoisted(() => ({ mode: 'named' as 'named' | 'unnamed' | 'failing' | 'old-service' }));

vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  const alarm = (token: string) => ({
    id: token, token, originatorType: 'DEVICE', originatorId: '1', originatorToken: `sensor-${token}`,
    alarmKey: access.rooms ? FENCE : `key-${token}`, metricKey: 'temperature', state: 'ACTIVE', acknowledged: false, severity: 'MAJOR',
    raisedTime: '2026-10-01T00:00:00Z', clearedTime: null, acknowledgedTime: null, acknowledgedBy: null, lastValue: 9,
  });
  return {
    ...actual,
    gql: (_service: string, doc: unknown) => {
      if (String(doc).includes('query AlarmNames')) {
        if (names.mode === 'failing') return Promise.reject(new Error('network down'));
        if (names.mode === 'old-service') {
          return Promise.reject(new actual.GraphQLRequestError('refused', 400, [{ message: 'Cannot query field "alarmName" on type "Alarm"' }]));
        }
        return Promise.resolve({
          alarmsByToken: ['a', 'b'].map((token) => ({
            token,
            alarmName: names.mode === 'named' && token === 'a' ? 'Stuck door above 8 °C' : null,
            originatorName: names.mode === 'named' && token === 'a' ? 'Cold room 1' : null,
          })),
        });
      }
      return Promise.resolve({
        alarms: { results: [alarm('a'), alarm('b')], pagination: { pageStart: 1, pageEnd: 2, totalRecords: 2 } },
      });
    },
  };
});

import AlarmsPage from './AlarmsPage';
import { resetAlarmNamesSupport } from '@/lib/api/alarms';

const FENCE = 'room-1234567890abcdef';
const owner = { buildingName: 'Depot', buildingToken: 'hq', floorName: 'Upper', roomName: 'Library', roomKey: 'office' };
beforeEach(() => {
  access.rooms = false;
  access.scope = [];
  access.owners.mockReset();
  resetAlarmNamesSupport();
});
afterEach(cleanup);

const open = () =>
  render(
    <MemoryRouter>
      <AlarmsPage />
    </MemoryRouter>,
  );

it('links a renamed room by its stable key from an alarm with an authored name', async () => {
  names.mode = 'named';
  access.rooms = true;
  access.owners.mockResolvedValue(new Map([[FENCE, owner]]));
  open();
  const links = await screen.findAllByRole('link', { name: 'Depot · Upper · Library' });
  expect(links).toHaveLength(2);
  expect(links[0].getAttribute('href')).toBe('/buildings/hq?room=office');
  expect(access.owners).toHaveBeenCalledExactlyOnceWith([FENCE]);
  expect(screen.getByRole('link', { name: 'Cold room 1' })).toBeTruthy();
});

it('a retired or hidden binding has the same display as a missing fence', async () => {
  names.mode = 'unnamed';
  access.rooms = true;
  access.owners.mockResolvedValue(new Map());
  open();
  expect(await screen.findAllByText(FENCE)).toHaveLength(2);
  await vi.waitFor(() => expect(access.owners).toHaveBeenCalledWith([FENCE]));
  expect(screen.queryByText(/Depot|Library/)).toBeNull();
  expect(document.querySelector('a[href*="buildings"]')).toBeNull();
});

it('a service that refuses the room lookup leaves the alarms as they were, and other keys never ask for it', async () => {
  names.mode = 'named';
  access.rooms = true;
  access.owners.mockRejectedValue(new Error('Cannot query field "roomOwner" on type "GeoFence"'));
  const page = open();
  expect(await screen.findByText('Stuck door above 8 °C')).toBeTruthy();
  await vi.waitFor(() => expect(access.owners).toHaveBeenCalledTimes(1));
  expect(screen.getByRole('link', { name: 'Cold room 1' })).toBeTruthy();
  expect(screen.getByText(FENCE)).toBeTruthy();
  expect(document.querySelector('a[href*="buildings"]')).toBeNull();
  page.unmount();
  access.rooms = false;
  open();
  expect(await screen.findByText('key-b')).toBeTruthy();
  expect(access.owners).toHaveBeenCalledTimes(1);
});

it('the room stays while the list is read again, and goes when that read is refused', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
  try {
    names.mode = 'unnamed';
    access.rooms = true;
    access.owners.mockResolvedValueOnce(new Map([[FENCE, owner]]));
    open();
    await screen.findAllByRole('link', { name: /Depot/ });
    let refuse = (_: Error) => {};
    access.owners.mockImplementationOnce(() => new Promise((_resolve, reject) => { refuse = reject; }));
    await act(async () => { await vi.advanceTimersByTimeAsync(31_000); });
    expect(access.owners).toHaveBeenCalledTimes(2);
    expect(screen.getAllByRole('link', { name: /Depot/ })).toHaveLength(2);
    await act(async () => { refuse(new Error('FORBIDDEN')); });
    expect(screen.queryByText(/Depot|Library/)).toBeNull();
  } finally {
    vi.useRealTimers();
  }
});

it('a limited reader sees no building name or owner even after an unrestricted read', async () => {
  names.mode = 'unnamed';
  access.rooms = true;
  access.owners.mockResolvedValue(new Map([[FENCE, owner]]));
  const page = open();
  await screen.findAllByRole('link', { name: /Depot/ });
  access.scope = ['customer:west'];
  page.rerender(<MemoryRouter><AlarmsPage /></MemoryRouter>);
  expect(screen.queryByText(/Depot|Library/)).toBeNull();
  expect(document.querySelector('a[href*="buildings"]')).toBeNull();
  expect(access.owners).toHaveBeenCalledTimes(1);
});

describe('AlarmsPage names', () => {
  it('shows the alarm name and the device name, keeping the device link on its token', async () => {
    names.mode = 'named';
    open();
    expect(await screen.findByText('Stuck door above 8 °C')).toBeTruthy();
    const link = screen.getByRole('link', { name: 'Cold room 1' });
    expect(link.getAttribute('href')).toBe('/devices/sensor-a');
    // The row with no names keeps its key and token.
    expect(screen.getByText('key-b')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'sensor-b' })).toBeTruthy();
    expect(screen.queryByText('key-a')).toBeNull();
  });

  it.each(['unnamed', 'failing', 'old-service'] as const)('falls back to the key and the token (%s)', async (mode) => {
    names.mode = mode;
    open();
    expect(await screen.findByText('key-a')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'sensor-a' })).toBeTruthy();
    expect(screen.queryByText('Cold room 1')).toBeNull();
  });
});
