// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Rooms in alarm rules, over a faked service: the editor's list, publishing over a changed room, and
// the page of a room's geofence.
import { readFileSync } from 'node:fs';
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { setAuthTokenGetter } from '@devicechain/client';

const h = vi.hoisted(() => ({ claims: { username: 'ann', tenant: 'acme', authorities: ['*'] as string[], scopeAnchors: [] as string[] } }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims, isAuthenticated: true }) }));

import { stopTenantWork } from '@/auth/tenantSession';
import { ResourceDetailPage } from '@/components/registry';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { ToastProvider } from '@/components/ui/toast';
import { geofenceResource } from '@/routes/geofences/resource';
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
    RoomOwner: ({ tokens: [token] }) => ({ geoFencesByToken: [{ token, roomOwner: token === COLD ? { buildingToken: 'hq', buildingName: 'Juniper House', roomKey: 'cold', roomName: 'Cold store', floorName: 'Ground floor' } : null }] }),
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
    <Route path="/geofences/:token" element={<ResourceDetailPage resource={geofenceResource} />} />
  </Routes></ConfirmProvider></ToastProvider></MemoryRouter>,
);
const calls = (op: string) => sent.filter((s) => s.op === op);
const button = (name: string | RegExp) => screen.findByRole<HTMLButtonElement>('button', { name });
const inDialog = async (name: string) => {
  const found = within(await screen.findByRole('dialog')).getByRole<HTMLButtonElement>('button', { name });
  await waitFor(() => expect(found.disabled).toBe(false));
  fireEvent.click(found);
};
/** A room can be agreed to once where its geofence stands now was read. */
const ticked = async (box: HTMLElement) => {
  await waitFor(() => expect((box as HTMLButtonElement).disabled).toBe(false));
  fireEvent.click(box);
};
const tickAll = async (dialog: ReturnType<typeof within>) => { for (const box of dialog.getAllByRole('checkbox')) await ticked(box); };
/** Moves a wall of both rooms in the draft, both of them used in rules. */
const reshape = () => {
  fences = [...fences, { roomKey: 'plant', roomName: 'Plant room', fenceToken: PLANT }];
  draftNow.floors[0].rooms[0].polygon = [[0, 0], [9, 0], [9, 8], [0, 8]];
  draftNow.floors[0].rooms[1].polygon = [[9, 0], [18, 0], [18, 8], [9, 8]];
};
async function look() {
  await screen.findByRole('list', { name: 'Rooms in alarm rules' });
  fireEvent.click(await button('Publish'));
  return within(await screen.findByRole('dialog'));
}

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
  expect((await button('Create rule for Cold store')).disabled).toBe(true);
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

it.each(['a clean draft', 'unsaved changes'])('a room refused because the frame moved offers the new place, and then the plan has to go live first: %s', async (which) => {
  const answer = { read: on.BuildingByToken, draft: on.BuildingDraft, review: on.ReviewZone };
  on.ReviewZone = (v) => (JSON.parse(v.geometry).zone.frame.revision === 2 ? refusal({ code: 'INVALID_VALUE', reason: 'FRAME_MOVED' }) : answer.review(v));
  on.BindRoomFence = () => refusal({ code: 'INVALID_VALUE', reason: 'FRAME_NOT_PUBLISHED' });
  on.RefreshBuildingFrame = () => {
    const updatedAt = '2026-12-30T10:00:00Z';
    draftNow.frame.revision = 3;
    on.BuildingByToken = (v) => ({ buildingsByToken: (answer.read(v) as Vars).buildingsByToken.map((b: Vars) => ({ ...b, updatedAt })) });
    on.BuildingDraft = (v) => ({ buildingDraft: { ...(answer.draft(v) as Vars).buildingDraft, updatedAt } });
    return { refreshBuildingFrame: { updatedAt } };
  };
  show();
  const use = await button('Use Plant room in rules');
  if (which !== 'a clean draft') {
    fireEvent.click(await button(/^Cold store/));
    fireEvent.change(await screen.findByLabelText('Name of the room'), { target: { value: 'Cold room' } });
  }
  fireEvent.click(use);
  expect(await screen.findByText(/^The local frame of this building was moved after this plan was made/)).toBeTruthy();
  await inDialog('Take the new place');
  if (which !== 'a clean draft') {
    expect(await screen.findByText(/^Nothing was changed\. The plan has unsaved changes/)).toBeTruthy();
    expect(calls('RefreshBuildingFrame')).toEqual([]);
    return;
  }
  expect(await screen.findByText('The new place is only in the draft so far. Publish the plan, then you can use the room in rules.')).toBeTruthy();
  expect(calls('RefreshBuildingFrame')).toHaveLength(1);
  expect(calls('PublishBuilding')).toEqual([]);
  fireEvent.click(await button('Use Plant room in rules'));
  await inDialog('Use in rules');
  expect(within(await screen.findByRole('dialog')).getByText(/^The new place is only in the draft so far/)).toBeTruthy();
});

it('where it is switched off nothing of it shows, and publishing asks nothing about rooms', async () => {
  on.RuleRooms = off;
  show();
  await waitFor(() => expect(calls('RuleRooms')).toHaveLength(1));
  await screen.findByRole('button', { name: /^Cold store/ });
  fireEvent.click(await button('Publish'));
  await inDialog('Publish');
  expect(await screen.findByText('Version 4 is live.')).toBeTruthy();
  expect(screen.queryByText(/alarm rules|used in rules/)).toBeNull();
  expect(calls('PreviewBuildingPublication')).toEqual([]);
});

it.each(['no room in rules', 'rooms in rules that keep their shape'])('a plan with %s is published as ever, without an extra question', async (which) => {
  if (which === 'no room in rules') fences = [];
  show();
  const dialog = await look();
  expect(dialog.queryAllByRole('checkbox')).toEqual([]);
  await inDialog('Publish');
  expect(await screen.findByText('Version 4 is live.')).toBeTruthy();
  expect(calls('PublishBuildingRooms')).toEqual([]);
  expect(calls('PublishBuilding')[0].variables).toEqual({ token: 'hq', expectedUpdatedAt: '2026-12-20T10:00:00Z', expectedEpoch: '4' });
  expect(calls('PreviewBuildingPublication')).toHaveLength(which === 'no room in rules' ? 0 : 1);
});

it('every changed room is confirmed by itself, and all are sent in the order of the server', async () => {
  reshape();
  show();
  const dialog = await look();
  const publish = dialog.getByRole<HTMLButtonElement>('button', { name: 'Publish' });
  // The other way round than the server lists them.
  await ticked(dialog.getByRole('checkbox', { name: /Plant room/ }));
  expect(publish.disabled).toBe(true);
  await ticked(dialog.getByRole('checkbox', { name: /Cold store/ }));
  fireEvent.click(publish);
  expect(await screen.findByText('Version 4 is live.')).toBeTruthy();
  expect(calls('PublishBuildingRooms')[0].variables.roomConfirmations.map((c: Vars) => c.fenceToken)).toEqual([COLD, PLANT]);
});

it('a confirmation that is out of date is never sent again: it says so, and looking again asks anew', async () => {
  reshape();
  show();
  const dialog = await look();
  await tickAll(dialog);
  setVersion = 6; // Someone else changed another geofence.
  await inDialog('Publish');
  expect(await screen.findByText(/^Nothing was published\. A geofence, a device/)).toBeTruthy();
  expect(calls('PublishBuildingRooms')).toHaveLength(1);
  fireEvent.click(await button('Look again'));
  const again = within(await screen.findByRole('dialog'));
  expect(again.getAllByRole('checkbox').map((box) => box.getAttribute('aria-checked'))).toEqual(['false', 'false']);
  expect(calls('PublishBuildingRooms')).toHaveLength(1);
  await tickAll(again);
  await inDialog('Publish');
  expect(await screen.findByText('Version 4 is live.')).toBeTruthy();
});

it.each([['was busy', '4', /was busy for a moment/], ['was moved', '5', /^Nothing was published\. A geofence, a device/]])('a device that %s while the rooms were looked at is told as that', async (_, placementEpoch, says) => {
  reshape();
  show();
  const dialog = await look();
  await tickAll(dialog);
  on.PublishBuildingRooms = () => refusal({ code: 'STALE_WRITE' });
  on.BuildingByToken = () => ({ buildingsByToken: [{ ...plan().building, placementEpoch }] });
  await inDialog('Publish');
  expect(await screen.findByText(says)).toBeTruthy();
  expect((await button('Look again')).disabled).toBe(false);
});

it('a draft whose frame moved takes the new place after a yes, and then every room is confirmed anew', async () => {
  const [{ fenceToken }] = fences;
  const preview = on.PreviewBuildingPublication;
  const read = on.BuildingByToken;
  const readDraft = on.BuildingDraft;
  on.PreviewBuildingPublication = () => refusal({ code: 'INVALID_VALUE', reason: 'FRAME_MOVED' }, 'the local frame moved. Run refreshBuildingFrame and previewBuildingPublication again');
  on.RefreshBuildingFrame = () => {
    const updatedAt = '2026-12-30T10:00:00Z';
    draftNow.frame.revision = 3;
    const at = (answer: any) => ({ ...answer, updatedAt });
    on.BuildingByToken = (v) => ({ buildingsByToken: (read(v) as any).buildingsByToken.map(at) });
    on.BuildingDraft = (v) => ({ buildingDraft: at((readDraft(v) as any).buildingDraft) });
    on.PreviewBuildingPublication = preview;
    return { refreshBuildingFrame: { updatedAt } };
  };
  show();
  const asked = await look();
  expect(asked.getByText('The local frame has moved')).toBeTruthy();
  fireEvent.click(asked.getByRole('button', { name: 'Cancel' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  expect(calls('RefreshBuildingFrame')).toEqual([]);
  await look();
  await inDialog('Take the new place');
  const box = await screen.findByRole('checkbox', { name: /Cold store/ });
  expect(calls('RefreshBuildingFrame').map(({ variables }) => variables)).toEqual([{ token: 'hq', expectedUpdatedAt: '2026-12-20T10:00:00Z' }]);
  expect([...calls('PublishBuilding'), ...calls('PublishBuildingRooms')]).toEqual([]);
  await ticked(box);
  await inDialog('Publish');
  await waitFor(() => expect(calls('PublishBuildingRooms')).toHaveLength(1));
  expect(calls('PublishBuildingRooms')[0].variables).toMatchObject({ expectedUpdatedAt: '2026-12-30T10:00:00Z', roomConfirmations: [{ fenceToken }] });
  expect(calls('PublishBuilding')).toEqual([]);
});

it('a draft someone else saved while it took the new place is not published', async () => {
  on.PreviewBuildingPublication = () => refusal({ code: 'INVALID_VALUE', reason: 'FRAME_MOVED' });
  on.RefreshBuildingFrame = () => refusal({ code: 'STALE_WRITE' });
  show();
  await look();
  await inDialog('Take the new place');
  // Nobody changed anything: something was busy.
  expect(await screen.findByText(/was busy for a moment/)).toBeTruthy();
  const updatedAt = '2026-12-30T10:00:00Z';
  await look();
  on.BuildingByToken = () => ({ buildingsByToken: [{ ...plan().building, updatedAt }] });
  on.BuildingDraft = () => ({ buildingDraft: { document: JSON.stringify(draftNow), updatedAt, severalFloors: false, equipmentWrites: true } });
  await inDialog('Take the new place');
  expect(await screen.findByText('Someone else changed this plan')).toBeTruthy();
  expect(calls('PreviewBuildingPublication')).toHaveLength(2);
  expect([...calls('PublishBuilding'), ...calls('PublishBuildingRooms')]).toEqual([]);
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

it('a draft in another frame than the building is not published, in the words of the server', async () => {
  on.PreviewBuildingPublication = () => refusal({ code: 'STALE_WRITE' }, 'building was modified by another writer; reload and try again');
  show();
  await screen.findByRole('list', { name: 'Rooms in alarm rules' });
  fireEvent.click(await button('Publish'));
  expect(await screen.findByText(/It says: building was modified by another writer/)).toBeTruthy();
  expect(screen.queryByRole('dialog')).toBeNull();
});

it('a pod of the last release, met on the way, publishes nothing and says that the upgrade goes on', async () => {
  on.PreviewBuildingPublication = () => refusal({}, 'Cannot query field "previewBuildingPublication" on type "Query".');
  show();
  await screen.findByRole('list', { name: 'Rooms in alarm rules' });
  fireEvent.click(await button('Publish'));
  expect(await screen.findByText(/still being upgraded/)).toBeTruthy();
  expect(screen.queryByRole('dialog')).toBeNull();
});

it('a room in rules that the draft no longer has keeps the plan from going live, and can still be given up', async () => {
  draftNow.floors[0].rooms = draftNow.floors[0].rooms.slice(0, 1);
  show();
  await screen.findByText('No longer in the draft');
  fireEvent.click(await button('Publish'));
  expect(await screen.findByText(/“Cold store” is used in alarm rules and is no longer in the draft/)).toBeTruthy();
  expect((await button('Stop using Cold store in rules')).disabled).toBe(false);
});

it('a failed question about rooms does not hold up an ordinary plan, and a refusal then says what is not known', async () => {
  const answer = on.RuleRooms;
  const publish = on.PublishBuilding;
  on.PublishBuilding = () => refusal();
  show();
  await screen.findByRole('list', { name: 'Rooms in alarm rules' });
  on.RuleRooms = () => refusal({}, 'internal error');
  fireEvent.click(await button('Publish'));
  await inDialog('Publish');
  expect(await screen.findByText('The server did not accept this change. Could not find out which rooms are used in rules.')).toBeTruthy();
  on.PublishBuilding = publish;
  fireEvent.click(await button('Publish'));
  await inDialog('Publish');
  expect(await screen.findByText('Version 4 is live.')).toBeTruthy();
  on.RuleRooms = answer;
});

it('a room put to use elsewhere, which publishing finds, is in the list to be given up', async () => {
  const [cold] = fences;
  fences = [];
  draftNow.floors[0].rooms = draftNow.floors[0].rooms.slice(0, 1);
  show();
  await button('Use Plant room in rules');
  expect(screen.queryByRole('button', { name: /Cold store in rules/ })).toBeNull();
  fences = [cold];
  fireEvent.click(await button('Publish'));
  expect(await button('Stop using Cold store in rules')).toBeTruthy();
  expect(screen.getByText(/is no longer in the draft/)).toBeTruthy();
  expect(calls('RuleRooms')).toHaveLength(2);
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

it('the corners before and after are there as numbers', async () => {
  reshape();
  show();
  const dialog = await look();
  const cells = (name: RegExp) => within(within(dialog.getByRole('listitem', { name: 'Plant room' })).getByRole('table', { name })).getAllByRole('row').slice(1).map((row) => row.textContent);
  expect(cells(/^Now/)).toEqual(['100', '2100', '3108', '408']);
  expect(cells(/^After publishing/)).toEqual(['100', '290', '398', '408']);
});

it('a room that only moved with its local frame is shown where it stands now and will stand, and is not said to change its shape', async () => {
  draftNow.frame = { ...draftNow.frame, revision: 3, latitude: 48.2 };
  show();
  const dialog = await look();
  const room = within(dialog.getByRole('listitem', { name: 'Cold store' }));
  await waitFor(() => expect(room.getAllByText('Frame placement')).toHaveLength(2));
  expect(room.getByText(/^48\.1, 11\.5, /)).toBeTruthy();
  expect(room.getByText(/^48\.2, 11\.5, /)).toBeTruthy();
  expect(dialog.getByText('1 room used in alarm rules changes its place. Look at it and confirm it:')).toBeTruthy();
  expect(dialog.getByRole('checkbox', { name: 'Rules may use “Cold store” in its new place' })).toBeTruthy();
});

it('a room whose walls moved is said to change its shape, and one whose place cannot be read cannot be agreed to', async () => {
  reshape();
  const read = on.ReviewZone;
  on.ReviewZone = () => refusal({}, 'internal error');
  show();
  const dialog = await look();
  const box = () => dialog.getByRole<HTMLButtonElement>('checkbox', { name: /Cold store/ });
  const again = await dialog.findByRole('button', { name: 'Retry' });
  expect(box().disabled).toBe(true);
  on.ReviewZone = read;
  fireEvent.click(again);
  await waitFor(() => expect(box().disabled).toBe(false));
  expect(dialog.getByText(/^2 rooms used in alarm rules change their shape/)).toBeTruthy();
});

/** A second floor with a room of the same name, live and in the draft. */
const twoFloors = () => {
  for (const of of [live, draftNow]) of.floors.push({ ...of.floors[0], key: 'up', name: 'First floor', short: '1', order: 1, z: 4, rooms: [{ ...of.floors[0].rooms[1], key: 'cold-up' }] });
  draftNow.schemaVersion = 2;
  const answer = on.BuildingDraft({}) as Vars;
  on.BuildingDraft = () => ({ buildingDraft: { ...answer.buildingDraft, document: JSON.stringify(draftNow), severalFloors: true } });
};
it('rooms of the same name on two floors are told apart by the floor, in the list and in what is agreed to', async () => {
  twoFloors();
  fences = [...fences, { roomKey: 'cold-up', roomName: 'Cold store', fenceToken: PLANT }];
  on.PreviewBuildingPublication = () => ({ previewBuildingPublication: ['cold', 'cold-up'].map((roomKey) => ({ roomKey, geometry: zone(live, 'cold'), ...approval(COLD, '') })) });
  show();
  expect(await button('Stop using Cold store, Ground floor in rules')).toBeTruthy();
  const dialog = await look();
  expect(dialog.getAllByRole('checkbox', { name: /Cold store/ }).map((box) => box.getAttribute('aria-label') ?? (box as HTMLButtonElement).labels![0].textContent)).toEqual([
    'Rules may use “Cold store, Ground floor” in its new shape', 'Rules may use “Cold store, First floor” in its new shape',
  ]);
});
it('two rooms of one name on one floor are told apart by their keys', () => {
  const [floor] = live.floors;
  const rooms = ['a', 'b'].map((key) => ({ key, name: 'Store', polygon: [] }));
  const at = (floors: number) => ({ version: 1, fences: [], floors: [{ ...floor, rooms }, { ...floor, key: 'up', name: 'First floor', rooms: [] }].slice(0, floors) });
  expect(roomLabel(at(1), 'a')).toBe('Store (a)');
  expect(roomLabel(at(2), 'b')).toBe('Store, Ground floor (b)');
});

it('a dialog that Look again opened gives the focus to Publish, for the button that opened it is gone', async () => {
  reshape();
  show();
  const dialog = await look();
  await tickAll(dialog);
  setVersion = 6;
  await inDialog('Publish');
  const again = await button('Look again');
  again.focus();
  fireEvent.click(again);
  await inDialog('Cancel');
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Publish' })));
});

it.each(['the next room', 'the tab'])('a room given up that the draft no longer has leaves the focus on %s', async (where) => {
  draftNow.floors[0].rooms = where === 'the tab' ? [{ ...draftNow.floors[0].rooms[0], key: 'new' }] : draftNow.floors[0].rooms.slice(0, 1);
  show();
  const stop = await button('Stop using Cold store in rules');
  stop.focus();
  fireEvent.click(stop);
  await inDialog('Stop using');
  await waitFor(() => expect(screen.queryByText('No longer in the draft')).toBeNull());
  await waitFor(() => expect(document.activeElement).toBe(where === 'the tab' ? screen.getByRole('tab', { name: 'Rooms' }) : screen.getByRole('button', { name: 'Use Plant room in rules' })));
});

it('the way out of a missing room is the earlier version, and the source is the published plan, in every language', () => {
  const [en, de, es, zh] = ['en', 'de', 'es', 'zh-CN'].map((language) => JSON.parse(readFileSync(`src/i18n/locales/${language}/buildings.json`, 'utf8')));
  expect(en.roomStillUsed).toContain('restore the earlier version');
  expect(de.roomStillUsed).toContain('stellen Sie die frühere Version wieder her');
  expect(es.roomStillUsed).toContain('recupera la versión anterior');
  expect(zh.roomStillUsed).toContain('恢复仍包含该房间的较早版本');
  for (const key of ['rulesHelp', 'ruleUseText', 'ruleUseRefused']) expect(de[key]).toMatch(/veröffentlicht/);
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

it.each(['3D zones', 'rooms in rules'])('with %s off a plan that changes a room in rules is not published, and the way out is named', async (which) => {
  switchedOff(which);
  reshape();
  show();
  if (which === '3D zones') {
    await screen.findByRole('list', { name: 'Rooms in alarm rules' });
    fireEvent.click(await button('Publish'));
  } else {
    const dialog = await look();
    await tickAll(dialog);
    await inDialog('Publish');
  }
  expect(await screen.findByText(/^Nothing was published\. The draft changes a room used in alarm rules, and that is switched off/)).toBeTruthy();
  expect(calls('PublishBuildingRooms')).toHaveLength(which === '3D zones' ? 0 : 1);
  expect(screen.queryByText(/Buildings are not switched on/)).toBeNull();
  expect(await button('Stop using Cold store in rules')).toBeTruthy();
});

it('a plan whose rooms could not be asked about, and which the server refuses for one of them, says so too', async () => {
  show();
  await screen.findByRole('list', { name: 'Rooms in alarm rules' });
  on.RuleRooms = () => refusal({}, 'internal error');
  on.PublishBuilding = off;
  fireEvent.click(await button('Publish'));
  await inDialog('Publish');
  expect(await screen.findByText(/^Nothing was published\. The draft changes a room/)).toBeTruthy();
});

it('opens a new rule by keyboard with the live fence in both condition and alarm key', async () => {
  on.DeviceProfiles = () => ({ deviceProfiles: {
    results: [{ token: 'tags', name: 'Badges' }], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 },
  } });
  show();
  const create = await button('Create rule for Cold store');
  await waitFor(() => expect(create.disabled).toBe(false));
  create.focus();
  fireEvent.click(create);
  const picker = await screen.findByRole('button', { name: /Choose a profile/ });
  fireEvent.click(picker);
  await screen.findByText(/Badges/);
  const search = within(await screen.findByRole('dialog', { name: 'Choose a profile' })).getByRole('textbox');
  fireEvent.keyDown(search, { key: 'Enter' });
  const next = await button('Create rule');
  fireEvent.click(next);
  expect((await screen.findByLabelText<HTMLTextAreaElement>(/^CEL expression/)).value).toBe('geo.inFence("' + COLD + '")');
  expect(screen.getByLabelText<HTMLInputElement>(/^Alarm key/).value).toBe(COLD);
  expect(calls('CreateDetectionRule')).toHaveLength(0);
  fireEvent.keyDown(document.activeElement!, { key: 'Escape' });
  await waitFor(() => expect(document.activeElement).toBe(create));
});

it('the geofence of a room names its building and offers no change', async () => {
  show(`/geofences/${COLD}`);
  expect(await screen.findByText('This geofence belongs to “Cold store, Ground floor” in Juniper House')).toBeTruthy();
  expect(screen.getByRole('link', { name: 'Open the building' }).getAttribute('href')).toBe('/buildings/hq?room=cold');
  expect(screen.queryByRole('button', { name: /Delete|Save|Review/ })).toBeNull();
  expect(screen.queryByRole('textbox')).toBeNull();
});

it.each([['room-00000000000000cc', 'an ID someone gave by hand'], [COLD, 'the switch being off']])('%s stays editable with %s', async (token) => {
  if (token === COLD) on.BuildingsOn = off;
  show(`/geofences/${token}`);
  expect(await button('Delete')).toBeTruthy();
  expect(await screen.findByRole('textbox', { name: 'Name' })).toBeTruthy();
});
