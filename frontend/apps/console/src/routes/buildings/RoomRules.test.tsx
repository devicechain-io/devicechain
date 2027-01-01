// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Rooms in alarm rules, over a faked service: the editor's list, publishing over a changed room, and
// the page of a room's geofence.
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { setAuthTokenGetter } from '@devicechain/client';

const h = vi.hoisted(() => ({ claims: { username: 'ann', tenant: 'acme', authorities: ['*'] as string[], scopeAnchors: [] as string[] } }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims, isAuthenticated: true }) }));

import { stopTenantWork } from '@/auth/tenantSession';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { ToastProvider } from '@/components/ui/toast';
import BuildingEditorPage from './BuildingEditorPage';
import { roomLabel } from './RoomRules';
import { draft, plan } from './fixtures.testutil';

type Vars = Record<string, any>;
let on: Record<string, (variables: Vars) => object>;
let sent: { op: string; variables: Vars }[];
let live: ReturnType<typeof draft>;
let fences: { roomKey: string; roomName: string; fenceToken: string }[];
let setVersion: number;
let roomRules: boolean;
const PLANT = 'room-00000000000000aa';
const COLD = 'room-00000000000000bb';
const refusal = (extensions: object = {}, message = 'building change failed') => ({ errors: [{ message, extensions }] });
const off = () => refusal({ code: 'FEATURE_SWITCHED_OFF' });

/** The zone the server would store for a room of a plan. */
const zone = (of: typeof live, key: string) => {
  const floor = of.floors.find(({ rooms }) => rooms.some((room) => room.key === key))!;
  const { id: _, ...frame } = of.frame;
  return JSON.stringify({ kind: 'PRISM_3D', geometry: {}, zone: { frame, points: floor.rooms.find((room) => room.key === key)!.polygon, minZ: floor.z, maxZ: floor.z + floor.height } });
};
const approval = (fenceToken: string, geometry: string) => ({ fenceToken, geometryDigest: `digest of ${geometry}`, frameToken: 'site', frameId: '7', frameRevision: 2, fenceSetVersion: setVersion });
/** The rooms in rules whose shape the draft changes, in the order their geofences were made: the cold store first. */
const changes = () => fences.filter(({ roomKey }) => zone(draftNow, roomKey) !== zone(live, roomKey)).map(({ roomKey, fenceToken }) => {
  const geometry = zone(draftNow, roomKey);
  return { roomKey, geometry, ...approval(fenceToken, geometry) };
});
let draftNow: typeof live;

beforeEach(() => {
  h.claims = { username: 'ann', tenant: 'acme', authorities: ['*'], scopeAnchors: [] };
  sent = []; live = draft(); draftNow = draft(); setVersion = 5; roomRules = true;
  fences = [{ roomKey: 'cold', roomName: 'Cold store', fenceToken: COLD }];
  let { building } = plan();
  on = {
    BuildingsOn: () => ({ buildingsByToken: [] }),
    BuildingByToken: () => ({ buildingsByToken: [building] }),
    BuildingDraft: () => ({ buildingDraft: { document: JSON.stringify(draftNow), updatedAt: building.updatedAt, severalFloors: false, equipmentWrites: true } }),
    PublishedBuilding: () => ({ publishedBuilding: { ...plan(), building } }),
    RuleRooms: () => ({ publishedBuilding: {
      building, roomFences: fences,
      floors: live.floors.map((floor) => ({ ...floor, rooms: floor.rooms.map((room) => ({ ...room, polygon: room.polygon.map(([x, y]) => ({ x, y })) })) })),
    } }),
    RoomRules: () => ({ buildingDraft: { roomRules } }),
    ReviewZone: ({ fenceToken, geometry }) => {
      const stored = zone(live, fences.find((fence) => fence.fenceToken === fenceToken)?.roomKey ?? 'cold');
      const canonical = geometry ? JSON.stringify({ geometry: {}, ...JSON.parse(geometry), zone: { ...JSON.parse(geometry).zone, frame: JSON.parse(stored).zone.frame } }) : stored;
      const { fenceToken: _, ...values } = approval(fenceToken, canonical);
      return { reviewZone: { geometry: canonical, ...values, frameId: geometry ? '7' : null } };
    },
    BindRoomFence: ({ request }) => {
      fences = [...fences, { roomKey: request.roomKey, roomName: 'Plant room', fenceToken: PLANT }];
      return { bindRoomFence: { token: PLANT } };
    },
    RetireRoomFence: () => { fences = []; return { retireRoomFence: true }; },
    PreviewBuildingPublication: () => ({ previewBuildingPublication: changes() }),
    PublishBuildingRooms: ({ roomConfirmations }) => {
      const want = changes().map(({ roomKey: _, geometry: __, ...confirmation }) => confirmation);
      if (JSON.stringify(roomConfirmations) !== JSON.stringify(want)) return refusal();
      building = { ...building, publishedVersion: 4 };
      return { publishBuilding: { version: 4 } };
    },
    PublishBuilding: () => { building = { ...building, publishedVersion: 4 }; return { publishBuilding: { version: 4 } }; },
    GeoFenceKinds: () => ({ geoFenceKinds: ['PRISM_3D'] }),
    GeoFenceByToken: ({ tokens }) => ({ geoFencesByToken: [{ id: '1', token: tokens[0], name: null, description: null, kind: 'PRISM_3D', geometry: zone(live, 'cold') }] }),
    RoomOwner: ({ token }) => ({ geoFencesByToken: [{ roomOwner: token === COLD ? { buildingToken: 'hq', buildingName: 'Juniper House', roomName: 'Cold store', floorName: 'Ground floor' } : null }] }),
    LocalFrames: () => ({ localFrames: { results: [], pagination: { pageStart: 0, pageEnd: 0, totalRecords: 0 } } }),
  };
  setAuthTokenGetter(async () => 'ann');
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    if (url.includes('/pictures/')) return new Response(new Blob(['png'], { type: 'image/png' }), { headers: { 'Content-Type': 'image/png' } });
    const { query, variables } = JSON.parse(init.body as string);
    const op = /(?:query|mutation) (\w+)/.exec(query)![1];
    sent.push({ op, variables });
    const answer = on[op](variables);
    return Response.json('errors' in answer ? answer : { data: answer });
  }));
  URL.createObjectURL = vi.fn(() => 'blob:floor');
  URL.revokeObjectURL = vi.fn();
});
afterEach(() => { cleanup(); stopTenantWork(); setAuthTokenGetter(null); vi.unstubAllGlobals(); });

const show = (at = '/buildings/hq/edit') => render(
  <MemoryRouter initialEntries={[at]}><ToastProvider><ConfirmProvider><Routes>
    <Route path="/buildings/:token/edit" element={<BuildingEditorPage />} />
  </Routes></ConfirmProvider></ToastProvider></MemoryRouter>,
);
const calls = (op: string) => sent.filter((s) => s.op === op);
const button = (name: string | RegExp) => screen.findByRole<HTMLButtonElement>('button', { name });
const inDialog = async (name: string) => {
  const found = within(await screen.findByRole('dialog')).getByRole<HTMLButtonElement>('button', { name });
  await waitFor(() => expect(found.disabled).toBe(false));
  fireEvent.click(found);
};
it('a room is made usable with what the server said it would keep, and then leads to its geofence', async () => {
  show();
  fireEvent.click(await button('Use Plant room in rules'));
  await inDialog('Use in rules');
  expect(await screen.findByText(/^“Plant room” can be used in alarm rules now\. Nothing watches the room yet/)).toBeTruthy();
  const [{ variables: { request } }] = calls('BindRoomFence');
  expect(request).toMatchObject({ building: 'hq', version: 3, roomKey: 'plant', zoneConfirmation: { fenceToken: '', frameId: '7', frameRevision: 2, fenceSetVersion: 5 } });
  expect(JSON.parse(calls('ReviewZone')[0].variables.geometry).zone).toEqual({ frame: { token: 'site', revision: 2 }, points: [[0, 0], [10, 0], [10, 8], [0, 8]], minZ: 0, maxZ: 3 });
  expect((await screen.findByRole('link', { name: 'Geofence of Plant room' })).getAttribute('href')).toBe(`/geofences/${PLANT}`);
  const copied = vi.fn(async () => {});
  vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText: copied } });
  fireEvent.click(await button(new RegExp(PLANT)));
  await waitFor(() => expect(copied).toHaveBeenCalledWith(PLANT));
});

it('a room stops being used with the review of the stored geofence, and a refusal says that a rule may still use it', async () => {
  const retire = on.RetireRoomFence;
  on.RetireRoomFence = () => refusal();
  show();
  fireEvent.click(await button('Stop using Cold store in rules'));
  await inDialog('Stop using');
  expect(await screen.findByText(/A rule may still use this geofence/)).toBeTruthy();
  on.RetireRoomFence = retire;
  await inDialog('Look again');
  await inDialog('Stop using');
  expect(await screen.findByText('“Cold store” is no longer used in alarm rules.')).toBeTruthy();
  expect(calls('RetireRoomFence')[0].variables.request.zoneConfirmation).toMatchObject({ fenceToken: COLD, frameId: '' });
});

it('without the right to read positions the actions are off and say why', async () => {
  h.claims.authorities = ['device:read', 'device:write', 'location:installed:read'];
  show();
  expect((await button('Use Plant room in rules')).disabled).toBe(true);
  expect((await button('Stop using Cold store in rules')).disabled).toBe(true);
  expect(screen.getByText(/It needs the right to read all positions/)).toBeTruthy();
});

it('a missing second factor is asked for in the dialog', async () => {
  on.BindRoomFence = () => refusal({ code: 'STEP_UP_REQUIRED' });
  show();
  fireEvent.click(await button('Use Plant room in rules'));
  await inDialog('Use in rules');
  expect(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Verify code' })).toBeTruthy();
});

it('a frame that moved, without its reason, is told in the words of the server', async () => {
  on.ReviewZone = () => refusal({}, 'the zone names a different frame or revision');
  show();
  fireEvent.click(await button('Use Plant room in rules'));
  expect(await screen.findByText(/the zone names a different frame or revision/)).toBeTruthy();
});

it('no room is offered where the server takes none now, whatever kinds of zones it serves', async () => {
  roomRules = false;
  show();
  expect((await button('Stop using Cold store in rules')).disabled).toBe(false);
  expect(screen.getByText(/Using more rooms in alarm rules is switched off/)).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Use Plant room in rules' })).toBeNull();
  expect(calls('GeoFenceKinds')).toEqual([]);
});

it('on a plan that cannot be changed now a room can still be given up', async () => {
  roomRules = false;
  draftNow = { ...draftNow, schemaVersion: 3, equipment: [], pipes: [] };
  on.BuildingDraft = () => ({ buildingDraft: { document: JSON.stringify(draftNow), updatedAt: '2026-12-20T10:00:00Z', severalFloors: true, equipmentWrites: false } });
  show();
  fireEvent.click(await button('Stop using Cold store in rules'));
  await inDialog('Stop using');
  expect(await screen.findByText('“Cold store” is no longer used in alarm rules.')).toBeTruthy();
});

it('a list that could not be read again after a change says so and can be asked for again', async () => {
  const answer = on.RuleRooms;
  show();
  fireEvent.click(await button('Stop using Cold store in rules'));
  on.RuleRooms = () => refusal({}, 'internal error');
  await inDialog('Stop using');
  expect(await screen.findByText('Could not find out which rooms are used in rules.')).toBeTruthy();
  on.RuleRooms = answer;
  fireEvent.click(await button('Retry'));
  expect(await button('Use Cold store in rules')).toBeTruthy();
  expect(screen.queryByText('Could not find out which rooms are used in rules.')).toBeNull();
});

it('two rooms of one name on one floor are told apart by their keys', () => {
  const [floor] = live.floors;
  const rooms = ['a', 'b'].map((key) => ({ key, name: 'Store', polygon: [] }));
  const at = (floors: number) => ({ version: 1, fences: [], floors: [{ ...floor, rooms }, { ...floor, key: 'up', name: 'First floor', rooms: [] }].slice(0, floors) });
  expect(roomLabel(at(1), 'a')).toBe('Store (a)');
  expect(roomLabel(at(2), 'b')).toBe('Store, Ground floor (b)');
});

/** Buildings are on, and rooms in rules or 3D zones are not. The server lists, reviews and gives up what there is. */
const switchedOff = (which: string) => {
  // An older server, of which only the kinds of zones tell.
  on.RoomRules = () => refusal({}, 'Cannot query field "roomRules" on type "BuildingDraft".');
  if (which === '3D zones') on.GeoFenceKinds = () => ({ geoFenceKinds: ['POLYGON_2D'] });
  on.BindRoomFence = off;
  on.PublishBuildingRooms = off;
};

it('with 3D zones off a room can still be given up, and none can be taken', async () => {
  switchedOff('3D zones');
  show();
  const stop = await button('Stop using Cold store in rules');
  expect(screen.getByText(/Using more rooms in alarm rules is switched off/)).toBeTruthy();
  expect(screen.queryByRole('button', { name: /^Use .* in rules/ })).toBeNull();
  expect(screen.getAllByRole('listitem').filter((row) => row.closest('[aria-label="Rooms in alarm rules"]'))).toHaveLength(1);
  on.RetireRoomFence = () => { fences = []; on.RuleRooms = off; return { retireRoomFence: true }; };
  fireEvent.click(stop);
  await inDialog('Stop using');
  expect(await screen.findByText('“Cold store” is no longer used in alarm rules.')).toBeTruthy();
  await waitFor(() => expect(screen.queryByRole('list', { name: 'Rooms in alarm rules' })).toBeNull());
});

it('with rooms in rules off, which the server only says to who tries, that is said in plain words and not offered again', async () => {
  switchedOff('rooms in rules');
  show();
  fireEvent.click(await button('Use Plant room in rules'));
  await inDialog('Use in rules');
  const dialog = within(await screen.findByRole('dialog'));
  expect(await dialog.findByText('Nothing was changed. Using rooms in alarm rules is switched off on this installation.')).toBeTruthy();
  fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }));
  expect((await button('Stop using Cold store in rules')).disabled).toBe(false);
  expect(screen.queryByRole('button', { name: /^Use .* in rules/ })).toBeNull();
});
