// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { GraphQLRequestError } from '@devicechain/client';
import { cleanup, render } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ answers: {} as Record<string, () => unknown>, asked: [] as string[] }));
vi.mock('@devicechain/client', async (original) => ({
  ...(await original<typeof import('@devicechain/client')>()),
  gql: async (_area: string, doc: unknown, _variables: unknown, session?: { ownsSession?: () => boolean }) => {
    if (session?.ownsSession?.() === false) throw new Error('another session');
    const operation = /(?:query|mutation) (\w+)/.exec(String(doc))![1];
    h.asked.push(operation);
    return h.answers[operation]();
  },
}));

import { invalidateTenantSession } from '@/auth/tenantSession';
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

describe('the owner of a geofence', () => {
  const token = 'room-0123456789abcdef';
  const refuse = (message: string, code?: string) => () => { throw new GraphQLRequestError(message, 200, [{ message, extensions: code ? { code } : undefined }] as never); };
  const load = (of: string) => geofenceResource.load(of);
  beforeEach(() => {
    invalidateTenantSession();
    h.asked = [];
    h.answers = {
      GeoFenceByToken: () => ({ geoFencesByToken: [{ id: '1', token }] }),
      BuildingsOn: () => ({ buildingsByToken: [] }),
      RoomOwner: () => ({ geoFencesByToken: [{ roomOwner: { buildingToken: 'hq', buildingName: 'HQ', roomName: 'Store', floorName: 'Ground floor' } }] }),
    };
  });

  it('is the room of a building where there are buildings', async () => {
    expect(await load(token)).toMatchObject({ id: '1', owner: { buildingToken: 'hq', roomName: 'Store', floorName: 'Ground floor' } });
    expect(h.asked.sort()).toEqual(['BuildingsOn', 'GeoFenceByToken', 'RoomOwner']);
  });

  it.each([
    ['switched off', refuse('off', 'FEATURE_SWITCHED_OFF')],
    ['unknown to an older server', refuse('Cannot query field "buildingsByToken" on type "Query".')],
    ['not answered for', () => { throw new GraphQLRequestError('unreachable', 0); }],
  ])('is not looked up when buildings are %s', async (_why, answer) => {
    h.answers.BuildingsOn = answer;
    expect(await load(token)).toMatchObject({ id: '1', owner: null });
    expect(h.asked.sort()).toEqual(['BuildingsOn', 'GeoFenceByToken']);
  });

  it.each(['room-yard', 'room-0123456789abcdef0', 'room-0123456789ABCDEF', 'yard-0123456789abcdef'])('is not asked for %s, which a person named', async (named) => {
    expect(await load(named)).toMatchObject({ id: '1', owner: null });
    expect(h.asked).toEqual(['GeoFenceByToken']);
  });

  it.each([
    ['is refused by an older server', refuse('Cannot query field "roomOwner" on type "GeoFence".')],
    ['fails', refuse('internal')],
    ['names nobody', () => ({ geoFencesByToken: [{ roomOwner: null }] })],
    ['finds no geofence any more', () => ({ geoFencesByToken: [] })],
  ])('leaves the geofence on its page, as an ordinary one, when the question %s', async (_why, answer) => {
    h.answers.RoomOwner = answer;
    expect(await load(token)).toMatchObject({ id: '1', owner: null });
    expect(h.asked).toContain('RoomOwner');
  });

  it('is not asked for under the tenant that was switched to meanwhile', async () => {
    let answer = (_: unknown) => {};
    h.answers.BuildingsOn = () => new Promise((resolve) => { answer = resolve; });
    const loading = load(token).catch(() => null);
    await vi.waitFor(() => expect(h.asked).toContain('BuildingsOn'));
    // As the wait for the module does: the switch comes after the page opened and before the question.
    answer({ buildingsByToken: [] });
    invalidateTenantSession();
    await loading;
    expect(h.asked).not.toContain('RoomOwner');
  });

  it('does not hide that the geofence itself could not be read', async () => {
    h.answers.GeoFenceByToken = refuse('internal');
    await expect(load(token)).rejects.toThrow('internal');
  });
});
