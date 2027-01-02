// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The editor over a faked service, with the real client, API and document modules under it.
import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { Link, MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { setAuthTokenGetter } from '@devicechain/client';

const h = vi.hoisted(() => ({ claims: { username: 'ann', authorities: ['*'] as string[], scopeAnchors: [] as string[] } }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims, isAuthenticated: true }) }));

const ifc = vi.hoisted(() => ({ answer: undefined as unknown }));
vi.mock('./ifc/read-file', () => ({ readFile: async () => ifc.answer }));

import { stopTenantWork } from '@/auth/tenantSession';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { uploadPicture, thisSession } from '@/lib/api/buildings';
import { mayLeave } from '@/lib/leave-guard';
import BuildingEditorPage from './BuildingEditorPage';
import { CreateBuilding } from './CreateBuilding';
import { PictureImport } from './PictureImport';
import type { BuildingPlan } from '@/lib/api/buildings';
import type { WorkerAnswer } from './picture.worker';
import { draft, plan, towerPlan } from './fixtures.testutil';
import { floorProblem, keepWork, keptWork, type PlanDocument } from './plan-document';

type Answer = (variables: Record<string, any>) => unknown;
let on: Record<string, Answer>;
let sent: { op: string; variables: Record<string, any> }[];
let puts: string[];
let put: () => Promise<Response>;
let workers: { onmessage?: (event: { data: WorkerAnswer }) => void; terminate: ReturnType<typeof vi.fn>; postMessage: ReturnType<typeof vi.fn> }[];
const stored = { token: 'pic-2', sha256: 'x', widthPx: 500, heightPx: 400 };
const cleaned = { png: new Blob(['png']), sha256: 'a'.repeat(64), widthPx: 500, heightPx: 400 };

beforeEach(() => {
  h.claims = { username: 'ann', authorities: ['*'], scopeAnchors: [] };
  sent = []; puts = []; workers = [];
  put = async () => Response.json(stored);
  on = {
    BuildingByToken: () => ({ buildingsByToken: [plan().building] }),
    BuildingDraft: () => ({ buildingDraft: { document: JSON.stringify(draft()), updatedAt: plan().building.updatedAt, severalFloors: false } }),
    RuleRooms: () => ({ errors: [{ message: 'feature off', extensions: { code: 'FEATURE_SWITCHED_OFF' } }] }),
  };
  setAuthTokenGetter(async () => 'ann');
  vi.stubGlobal('Worker', class {
    terminate = vi.fn();
    postMessage = vi.fn();
    constructor() { workers.push(this as never); }
  });
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    if (init.method === 'PUT') { puts.push(url); return put(); }
    if (url.includes('/pictures/')) return new Response(new Blob(['png'], { type: 'image/png' }), { headers: { 'Content-Type': 'image/png' } });
    const { query, variables } = JSON.parse(init.body as string) as { query: string; variables: Record<string, unknown> };
    const op = /(?:query|mutation) (\w+)/.exec(query)![1];
    sent.push({ op, variables });
    const answer = (await on[op](variables)) as object;
    if (!answer) throw new TypeError('no answer');
    return Response.json('errors' in answer ? answer : { data: answer });
  }));
  URL.createObjectURL = vi.fn(() => 'blob:floor');
  URL.revokeObjectURL = vi.fn();
});
afterEach(() => { cleanup(); stopTenantWork(); setAuthTokenGetter(null); vi.unstubAllGlobals(); vi.useRealTimers(); });

const show = () => render(
  <MemoryRouter initialEntries={['/buildings/hq/edit']}><ConfirmProvider><Link to="/devices">All devices</Link><Routes>
    <Route path="/buildings/:token/edit" element={<BuildingEditorPage />} /><Route path="/devices" element={<p>The devices</p>} /><Route path="/buildings" element={<p>The buildings</p>} />
  </Routes></ConfirmProvider></MemoryRouter>,
);
const tab = async (name: string) => { const to = await screen.findByRole('tab', { name }); fireEvent.mouseDown(to, { button: 0 }); };
const pick = () => fireEvent.change(document.querySelector('input[type=file]')!, { target: { files: [new File(['x'], 'floor.jpg')] } });
const answer = (data: WorkerAnswer) => act(async () => workers[workers.length - 1].onmessage!({ data }));

it('a chosen picture is cleaned in a worker, stored under its content, and waits for its scale', async () => {
  show();
  await tab('Picture and scale');
  pick();
  expect(screen.getByText('Preparing the picture…')).toBeTruthy();
  await answer({ picture: cleaned });
  expect(puts).toEqual([`/api/device-management/buildings/hq/pictures/${'a'.repeat(64)}`]);
  expect(workers[0].terminate).toHaveBeenCalled();
  expect(await screen.findByText('You have changes that are not saved.')).toBeTruthy();
});

it('a refused file says why and sends nothing', async () => {
  show();
  await tab('Picture and scale');
  pick();
  await answer({ problem: 'pixels' });
  expect(screen.getByText(/more than 20 million pixels/)).toBeTruthy();
  expect(puts).toEqual([]);
});

it('a picture stored after a tenant switch does not reach the next session', async () => {
  let release!: (response: Response) => void;
  put = () => new Promise((resolve) => { release = resolve; });
  const onStored = vi.fn();
  render(<PictureImport building="hq" session={thisSession()} replaces={false} onStored={onStored} />);
  pick();
  await answer({ picture: cleaned });
  await waitFor(() => expect(puts).toHaveLength(1));
  await act(async () => { stopTenantWork(); release(Response.json(stored)); });
  expect(onStored).not.toHaveBeenCalled();
});

it.each([
  ['a lost answer', [() => Promise.reject(new TypeError('network')), async () => Response.json(stored)], stored.token, 2],
  ['a busy server', [async () => new Response('', { status: 409 }), async () => new Response('', { status: 503 }), async () => Response.json(stored)], stored.token, 3],
  ['a refused picture', [async () => new Response('', { status: 422 })], 'refused', 1],
  ['no space left', [async () => new Response('', { status: 507 })], 'full', 1],
  ['no right', [async () => new Response('', { status: 403 })], 'forbidden', 1],
  ['no server at all', [() => Promise.reject(new TypeError('network'))], 'unreachable', 4],
] as [string, (() => Promise<Response>)[], string, number][])('sends the same picture again after %s', async (_, answers, want, times) => {
  put = () => (answers.length > 1 ? answers.shift()! : answers[0])();
  const got = await uploadPicture('hq', cleaned, thisSession(), new AbortController().signal, 1);
  expect(typeof got === 'string' ? got : got.token).toBe(want);
  expect(puts).toHaveLength(times);
  expect(new Set(puts).size).toBe(1);
});

it('says that there is no space left for a picture, and what helps', async () => {
  put = async () => new Response('limit', { status: 507 });
  show();
  await tab('Picture and scale');
  pick();
  await answer({ picture: cleaned });
  expect(await screen.findByText(/no space left for floor pictures.*256 MiB/)).toBeTruthy();
});

it('without the right to change devices nothing is asked', async () => {
  h.claims = { username: 'ann', authorities: ['device:read'], scopeAnchors: [] };
  show();
  expect(screen.getByText(/You cannot change buildings/)).toBeTruthy();
  expect(sent).toEqual([]);
});

it('without the right to read positions the picture is not asked for, and corners can still be typed', async () => {
  h.claims = { username: 'ann', authorities: ['device:read', 'device:write'], scopeAnchors: [] };
  show();
  expect(await screen.findByText(/You cannot see the floor picture/)).toBeTruthy();
  fireEvent.click(await screen.findByRole('button', { name: /^Cold store/ }));
  expect(screen.getByRole('spinbutton', { name: 'Corner 1, metres to the right' })).toBeTruthy();
  expect(vi.mocked(fetch).mock.calls.filter(([url]) => String(url).includes('/pictures/'))).toEqual([]);
});

// ---- Saving, leaving and publishing, against a server that keeps one draft and checks what a change expects.

const refusal = (extensions: object, message = 'building change failed') => ({ errors: [{ message, extensions }] });
let server: { text: string; stamp: number; version: number | null; epoch: string };
let placements: BuildingPlan['placements'];
let severalFloors: boolean;
let areas: { id: string; token: string; name: string | null }[];
const building = () => ({ ...plan().building, updatedAt: `2026-12-20T10:00:0${server.stamp}Z`, publishedVersion: server.version, placementEpoch: server.epoch });
/** The store keeps a document's fields in its own order: the shorter name first, then by letter. */
const asStored = (text: string) => JSON.stringify(JSON.parse(text, (_, v) => (v && typeof v === 'object' && !Array.isArray(v)
  ? Object.fromEntries(Object.entries(v).sort(([a], [b]) => a.length - b.length || (a < b ? -1 : 1))) : v)));
const theDraft = () => JSON.parse(server.text) as PlanDocument;
const someoneElse = (name: string) => {
  const other = draft();
  other.floors[0].rooms[1].name = name;
  server = { ...server, text: JSON.stringify(other), stamp: server.stamp + 1 };
};
beforeEach(() => {
  server = { text: JSON.stringify(draft()), stamp: 0, version: 3, epoch: '4' };
  placements = plan().placements;
  severalFloors = false;
  const current = (v: Record<string, any>) => v.expectedUpdatedAt === building().updatedAt;
  on.BuildingByToken = () => ({ buildingsByToken: [building()] });
  on.BuildingDraft = () => ({ buildingDraft: { document: asStored(server.text), updatedAt: building().updatedAt, severalFloors } });
  on.SaveBuildingDraft = (v) => {
    if (!current(v)) return refusal({ code: 'STALE_WRITE' });
    server = { ...server, text: v.document, stamp: server.stamp + 1 };
    return { saveBuildingDraft: building() };
  };
  on.PublishBuilding = (v) => {
    if (!current(v) || v.expectedEpoch !== server.epoch) return refusal({ code: 'STALE_WRITE' });
    server = { ...server, stamp: server.stamp + 1, version: server.version! + 1 };
    return { publishBuilding: { version: server.version } };
  };
  on.RollbackBuilding = (v) => {
    if (!current(v)) return refusal({ code: 'STALE_WRITE' });
    someoneElse(`As in version ${v.version}`);
    return { rollbackBuilding: building() };
  };
  on.BuildingVersions = () => ({ buildingVersions: [{ version: 3, publishedAt: '2026-12-20T10:00:00Z', publishedBy: 'ann' }, { version: 2, publishedAt: '2026-12-01T10:00:00Z', publishedBy: 'bo' }] });
  on.PublishedBuilding = () => ({ publishedBuilding: { ...plan(), building: building(), placements } });
  areas = [{ id: '3', token: 'plant-area', name: 'Plant' }, { id: '12', token: 'north', name: null }];
  on.Areas = () => ({ areas: { results: areas, pagination: { pageStart: 1, pageEnd: areas.length, totalRecords: areas.length } } });
  on.Devices = () => ({ devices: { results: [], pagination: { pageStart: 0, pageEnd: 0, totalRecords: 0 } } });
});

/** Like a person's click it moves the focus too, which is where a closed dialog returns it. */
const press = (on: HTMLElement) => { on.focus(); fireEvent.click(on); };
const click = (name: string | RegExp) => press(screen.getByRole('button', { name }));
const button = (name: string) => screen.getByRole<HTMLButtonElement>('button', { name });
const type = (name: string, value: string) => fireEvent.change(screen.getByRole(name === 'Name of the room' ? 'textbox' : 'spinbutton', { name }), { target: { value } });
const calls = (op: string) => sent.filter((s) => s.op === op);
/** Opens the editor and gives the cold store another name. */
async function rename(name: string) {
  show();
  fireEvent.click(await screen.findByRole('button', { name: /^Cold store/ }));
  type('Name of the room', name);
}
/** Someone else moves a device on the live plan. The draft does not notice. */
const moves = (deviceToken: string, roomKey: string, x: number, y: number, z = 1) => {
  placements = placements.map((p) => (p.deviceToken === deviceToken ? { deviceToken, floorKey: 'g', roomKey, point: { x, y, z } } : p));
  server.epoch = String(Number(server.epoch) + 1);
};
const inDialog = async (name: string) => press(within(await screen.findByRole('dialog')).getByRole('button', { name }));
const saved = () => screen.findByText(/^The draft is saved/);

it('a saved room is in the draft, in metres, and everything else in the plan is as it was', async () => {
  await rename('  Freezer ');
  type('Corner 2, metres to the right', '17.5');
  click('Save');
  await saved();
  const want = draft();
  want.floors[0].rooms[1] = { ...want.floors[0].rooms[1], name: 'Freezer', polygon: [[10, 0], [17.5, 0], [18, 8], [10, 8]] };
  expect(theDraft()).toEqual(want);
  expect(screen.getByText('All changes are saved.')).toBeTruthy();
});

it('a save over a plan someone else changed writes nothing and keeps the drawing until the person decides', async () => {
  await rename('Freezer');
  someoneElse('Their store');
  click('Save');
  expect(await screen.findByText('Someone else changed this plan')).toBeTruthy();
  expect(theDraft().floors[0].rooms[1].name).toBe('Their store');
  expect(screen.getByRole<HTMLInputElement>('textbox', { name: 'Name of the room' }).value).toBe('Freezer');
  expect(button('Save').disabled).toBe(true);
  expect(button('Publish').disabled).toBe(true);
  expect(calls('SaveBuildingDraft')).toHaveLength(1);
  // Keeping the own drawing still sends nothing by itself.
  click('Keep my drawing');
  expect(calls('SaveBuildingDraft')).toHaveLength(1);
  click('Save');
  await saved();
  expect(theDraft().floors[0].rooms[1].name).toBe('Freezer');
});

it('a refused save says that nothing was saved, not that nothing was published', async () => {
  await rename('Freezer');
  someoneElse('Their store');
  click('Save');
  expect(await screen.findByText(/^Nothing was saved\. Your drawing is still here/)).toBeTruthy();
  expect(screen.queryByText(/Nothing was published/)).toBeNull();
});

it('a third change after the decision is a conflict again', async () => {
  await rename('Freezer');
  someoneElse('Their store');
  click('Save');
  await screen.findByText('Someone else changed this plan');
  click('Keep my drawing');
  someoneElse('Changed again');
  click('Save');
  expect(await screen.findByText('Someone else changed this plan')).toBeTruthy();
  expect(theDraft().floors[0].rooms[1].name).toBe('Changed again');
});

it('loading the other plan asks first', async () => {
  await rename('Freezer');
  someoneElse('Their store');
  click('Save');
  await screen.findByText('Someone else changed this plan');
  click('Load their plan');
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Load their plan' }));
  await waitFor(() => expect(screen.getByRole<HTMLInputElement>('textbox', { name: 'Name of the room' }).value).toBe('Their store'));
  expect(screen.getByText('All changes are saved.')).toBeTruthy();
});

it('a save whose answer was lost is recognised as our own, not as someone else’s', async () => {
  const save = on.SaveBuildingDraft;
  on.SaveBuildingDraft = (v) => { save(v); return null; };
  await rename('Freezer');
  click('Save');
  await saved();
  expect(screen.queryByText('Someone else changed this plan')).toBeNull();
});

it('a failed save keeps the drawing, and saving again works', async () => {
  const save = on.SaveBuildingDraft;
  on.SaveBuildingDraft = () => null;
  await rename('Freezer');
  click('Save');
  expect(await screen.findByText(/Your changes are still here/)).toBeTruthy();
  expect(screen.getByText('You have changes that are not saved.')).toBeTruthy();
  on.SaveBuildingDraft = save;
  click('Save');
  await saved();
  expect(theDraft().floors[0].rooms[1].name).toBe('Freezer');
});

it('what is drawn while a save is under way stays, and is not called saved', async () => {
  let release!: () => void;
  const save = on.SaveBuildingDraft;
  on.SaveBuildingDraft = async (v) => { await new Promise<void>((go) => { release = go; }); return save(v); };
  await rename('Freezer');
  click('Save');
  await waitFor(() => expect(calls('SaveBuildingDraft')).toHaveLength(1));
  type('Name of the room', 'Freezer 2');
  await act(async () => release());
  await waitFor(() => expect(button('Save').disabled).toBe(false));
  expect(screen.getByRole<HTMLInputElement>('textbox', { name: 'Name of the room' }).value).toBe('Freezer 2');
  expect(screen.getByText('You have changes that are not saved.')).toBeTruthy();
});

it('a link away from unsaved rooms asks with our own dialog, and staying keeps them', async () => {
  await rename('Freezer');
  fireEvent.click(screen.getByRole('link', { name: 'All devices' }));
  const dialog = await screen.findByRole('dialog', { name: 'Leave without saving?' });
  fireEvent.click(within(dialog).getByRole('button', { name: 'Stay here' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  expect(screen.queryByText('The devices')).toBeNull();
  expect(screen.getByRole<HTMLInputElement>('textbox', { name: 'Name of the room' }).value).toBe('Freezer');
  fireEvent.click(screen.getByRole('link', { name: 'All devices' }));
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Leave and lose changes' }));
  expect(await screen.findByText('The devices')).toBeTruthy();
  expect(keptWork('hq')).toBeNull();
});

it('signing out or switching tenant asks too; with nothing unsaved neither does', async () => {
  show();
  fireEvent.click(await screen.findByRole('button', { name: /^Cold store/ }));
  expect(await mayLeave()).toBe(true);
  type('Name of the room', 'Freezer');
  let left: boolean | undefined;
  act(() => void mayLeave().then((leave) => { left = leave; }));
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Stay here' }));
  await waitFor(() => expect(left).toBe(false));
});

it('unsaved rooms are there again after a trip away, but not in the next session', async () => {
  await rename('Freezer');
  cleanup();
  show();
  expect(await screen.findByRole('button', { name: /^Freezer/ })).toBeTruthy();
  cleanup();
  stopTenantWork();
  show();
  expect(await screen.findByRole('button', { name: /^Cold store/ })).toBeTruthy();
  expect(screen.queryByRole('button', { name: /^Freezer/ })).toBeNull();
});

it('a save answered after a tenant switch changes nothing in the next session', async () => {
  let release!: () => void;
  on.SaveBuildingDraft = async () => { await new Promise<void>((go) => { release = go; }); return refusal({ code: 'STALE_WRITE' }); };
  await rename('Freezer');
  click('Save');
  await waitFor(() => expect(calls('SaveBuildingDraft')).toHaveLength(1));
  await act(async () => { stopTenantWork(); });
  await screen.findByRole('button', { name: /^Cold store/ });
  const before = sent.length;
  await act(async () => release());
  expect(sent).toHaveLength(before);
  expect(screen.queryByText('Someone else changed this plan')).toBeNull();
  expect(keptWork('hq')).toBeNull();
});

it('work kept by a session that is over does not reach the next one', () => {
  const over = thisSession();
  stopTenantWork();
  keepWork(over, 'hq', { building: building(), plan: draft(), saved: draft() });
  expect(keptWork('hq')).toBeNull();
  keepWork(thisSession(), 'hq', { building: building(), plan: draft(), saved: draft() });
  keepWork(over, 'hq', null);
  expect(keptWork('hq')).not.toBeNull();
});

it.each([
  ['overlaps', ['Corner 1, metres to the right', '8'], /partly over another one/],
  ['has crossing walls', ['Corner 1, metres to the right', '30'], /cross or run over each other/],
])('a room that %s can be neither saved nor published', async (_, [corner, value], says) => {
  show();
  fireEvent.click(await screen.findByRole('button', { name: /^Cold store/ }));
  expect(button('Publish').disabled).toBe(false);
  type(corner, value);
  expect(screen.getByText(says)).toBeTruthy();
  expect(screen.getByText(/“Cold store” needs work/)).toBeTruthy();
  expect(button('Save').disabled).toBe(true);
  expect(button('Publish').disabled).toBe(true);
});

it.each([
  ['OVERLAPS', /partly over another one/],
  ['OUTSIDE', /reaches beyond the picture/],
  ['SOMETHING_NEW', /The server did not accept this room/],
])('a room the server refuses with %s says so at that room, until it is changed', async (reason, says) => {
  on.PublishBuilding = () => refusal({ code: 'INVALID_ARGUMENT', room: 'cold', reason });
  show();
  await tab('Versions');
  click('Publish');
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Publish' }));
  expect(await screen.findByText(says)).toBeTruthy();
  expect((await screen.findByRole<HTMLInputElement>('textbox', { name: 'Name of the room' })).value).toBe('Cold store');
  type('Corner 2, metres to the right', '17');
  expect(screen.queryByText(says)).toBeNull();
});

it('another scale leaves the traced rooms as they are in metres, and says so first', async () => {
  show();
  await tab('Picture and scale');
  expect(await screen.findByText(/^The 2 rooms you traced keep their size and place in metres/)).toBeTruthy();
  expect(button('Use this scale').disabled).toBe(true);
  type('Second point, pixels from the left', '540');
  type('Second point, pixels from the bottom', '60');
  type('True distance between them (m)', '20');
  click('Use this scale');
  click('Save');
  await saved();
  const [floor] = theDraft().floors;
  expect(floor.rooms).toEqual(draft().floors[0].rooms);
  expect(floor.backdrop).toEqual({ pictureToken: 'pic', widthPx: 1000, heightPx: 700, origin: [40, 640], metresPerPixel: 0.04, turnDegrees: 0 });
});

it('another picture says what happens to the rooms and joins the plan only with its scale', async () => {
  show();
  await tab('Picture and scale');
  pick();
  await answer({ picture: cleaned });
  expect(await screen.findAllByText(/^The new picture is not part of the plan yet/)).toHaveLength(2);
  expect(screen.getByText(/^The 2 rooms you traced keep their size and place in metres/)).toBeTruthy();
  expect(button('Save').disabled).toBe(true);
  expect(button('Publish').disabled).toBe(true);
});

it('the picture of the floor stored again is loaded again, and its scale and the draft stay', async () => {
  const get = vi.mocked(fetch).getMockImplementation()!;
  let broken = true;
  vi.mocked(fetch).mockImplementation(async (url, init) => (broken && init?.method !== 'PUT' && String(url).includes('/pictures/') ? new Response(null, { status: 404 }) : get(url, init)));
  put = async () => { broken = false; return Response.json({ ...stored, token: 'pic', widthPx: 1000, heightPx: 700 }); };
  show();
  await tab('Picture and scale');
  expect(await screen.findByText(/The floor picture could not be loaded/)).toBeTruthy();
  pick();
  await answer({ picture: cleaned });
  await waitFor(() => expect(screen.queryByText(/The floor picture could not be loaded/)).toBeNull());
  await waitFor(() => expect(URL.createObjectURL).toHaveBeenCalledTimes(1));
  expect(screen.queryByText(/The new picture is not part of the plan yet/)).toBeNull();
  expect(screen.getByText('All changes are saved.')).toBeTruthy();
});

it('publishing sends what was read, and says which version is live', async () => {
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  click('Publish');
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Publish' }));
  expect(await screen.findByText('Version 4 is live.')).toBeTruthy();
  expect(calls('PublishBuilding')[0].variables).toEqual({ token: 'hq', expectedUpdatedAt: '2026-12-20T10:00:00Z', expectedEpoch: '4' });
});

it.each(['arrives', 'is lost'])('a room that was just drawn is saved and published as our own work when the answer to the save %s', async (answer) => {
  const empty = draft();
  empty.floors[0].rooms = [];
  server.text = JSON.stringify(empty);
  const save = on.SaveBuildingDraft;
  if (answer === 'is lost') on.SaveBuildingDraft = (v) => { save(v); return null; };
  show();
  press(await screen.findByRole('button', { name: 'Draw a room' }));
  for (const [key, shiftKey] of [['Enter', false], ['ArrowRight', true], ['Enter', false], ['ArrowUp', true], ['Enter', false]] as const) fireEvent.keyDown(screen.getByTestId('canvas'), { key, shiftKey });
  click('Close room');
  click('Save');
  await saved();
  click('Publish');
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Publish' }));
  expect(await screen.findByText('Version 4 is live.')).toBeTruthy();
  expect(screen.queryByText('Someone else changed this plan')).toBeNull();
});

it('publishing over a draft someone else changed publishes nothing', async () => {
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  someoneElse('Their store');
  click('Publish');
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Publish' }));
  expect(await screen.findByText('Someone else changed this plan')).toBeTruthy();
  expect(screen.getByText(/^Nothing was published\. The draft you saved is still here/)).toBeTruthy();
  expect(screen.queryByText(/Nothing was saved/)).toBeNull();
  expect(server.version).toBe(3);
});

it('a plan that went live just before someone saved another draft is told as live', async () => {
  const live = on.PublishBuilding;
  on.PublishBuilding = (v) => { const done = live(v); someoneElse('Their store'); return done; };
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  click('Publish');
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Publish' }));
  expect(await screen.findByText('Someone else changed this plan')).toBeTruthy();
  expect(screen.getByText('Version 4 is live.')).toBeTruthy();
  expect(screen.queryByText(/Nothing was published/)).toBeNull();
});

it('without the right to read positions publishing is off and says why, and saving still works', async () => {
  h.claims = { username: 'ann', authorities: ['device:read', 'device:write'], scopeAnchors: [] };
  await rename('Freezer');
  expect(button('Publish').disabled).toBe(true);
  expect(screen.getByText(/You cannot publish this plan.*installed positions/)).toBeTruthy();
  click('Save');
  await saved();
  expect(button('Publish').disabled).toBe(true);
});

it('an earlier version goes into the draft, not live', async () => {
  show();
  await tab('Versions');
  press((await screen.findAllByRole('button', { name: 'Copy to draft' }))[1]);
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Copy to draft' }));
  expect(await screen.findByText(/^Version 2 is in the draft now/)).toBeTruthy();
  expect(await screen.findByRole('button', { name: /^As in version 2/ })).toBeTruthy();
  expect(server.version).toBe(3);
});

it('a device is moved on the live plan with the counter that was read, and a conflict reads it again', async () => {
  on.PlaceDevice = (v) => {
    if (v.request.expectedEpoch !== server.epoch) return refusal({ code: 'STALE_WRITE' });
    server.epoch = String(Number(server.epoch) + 1);
    return { placeDevice: { deviceToken: 'pump-1' } };
  };
  show();
  await tab('Devices');
  fireEvent.click(await screen.findByRole('button', { name: /^Pump 1/ }));
  type('Pump 1, metres to the right', '30');
  expect(screen.getByText(/This place is in no room/)).toBeTruthy();
  expect(button('Move here').disabled).toBe(true);
  type('Pump 1, metres to the right', '12');
  server.epoch = '8';
  click('Move here');
  expect(await screen.findByText(/changed a moment ago/)).toBeTruthy();
  click('Move here');
  expect(await screen.findByText('Pump 1 is in Cold store now.')).toBeTruthy();
  expect(calls('PlaceDevice')[1].variables.request).toEqual({ building: 'hq', version: 3, expectedEpoch: '8', deviceToken: 'pump-1', roomKey: 'cold', point: { x: 12, y: 6, z: 1 } });
  // Publishing next expects the counter as it is after the move.
  await waitFor(() => expect(button('Publish').disabled).toBe(false));
  click('Publish');
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Publish' }));
  expect(await screen.findByText('Version 4 is live.')).toBeTruthy();
});

it('a device that was in no room is called by its name when it is placed', async () => {
  on.DeviceNames = ({ tokens }) => ({ devicesByToken: tokens.map((token: string) => ({ token, name: 'Visitor tag' })) });
  on.PlaceDevice = () => ({ placeDevice: { deviceToken: 'tag-12' } });
  show();
  await tab('Devices');
  fireEvent.click(await screen.findByRole('button', { name: /^Visitor tag/ }));
  type('Visitor tag, metres to the right', '12');
  type('Visitor tag, metres ahead', '6');
  click('Place here');
  expect(await screen.findByText('Visitor tag is in Cold store now.')).toBeTruthy();
});

it('without a local frame it leads to the page that makes one', async () => {
  on.LocalFrames = () => ({ localFrames: { results: [], pagination: { pageStart: 0, pageEnd: 0, totalRecords: 0 } } });
  render(<MemoryRouter><CreateBuilding /></MemoryRouter>);
  expect((await screen.findByRole('link', { name: 'Open Local frames' })).getAttribute('href')).toBe('/local-frames');
});

it('a new building starts with one empty floor in the frame that was chosen', async () => {
  const frame = { id: '7', token: 'site', name: 'Campus', revision: 2, latitude: 48.1, longitude: 11.5, elevationMeters: 520, yawDegrees: 15 };
  on.LocalFrames = () => ({ localFrames: { results: [frame], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } } });
  on.CreateBuilding = () => ({ createBuilding: building() });
  render(<MemoryRouter initialEntries={['/buildings']}><Routes><Route path="/buildings" element={<CreateBuilding />} /><Route path="/buildings/:token/edit" element={<p>The editor</p>} /></Routes></MemoryRouter>);
  fireEvent.change(screen.getByRole('textbox', { name: 'Name' }), { target: { value: 'Annex' } });
  fireEvent.change(document.getElementById('building-token')!, { target: { value: 'annex' } });
  await waitFor(() => expect(calls('LocalFrames')).toHaveLength(1));
  fireEvent.click(await screen.findByRole('button', { name: /^Local frame/ }));
  fireEvent.click(await screen.findByRole('button', { name: /Campus/ }));
  click('Create building');
  expect(await screen.findByText('The editor')).toBeTruthy();
  const { request } = calls('CreateBuilding')[0].variables;
  expect({ token: request.token, name: request.name }).toEqual({ token: 'annex', name: 'Annex' });
  expect(JSON.parse(request.document)).toEqual({
    schemaVersion: 1, frame: { id: '7', token: 'site', revision: 2, latitude: 48.1, longitude: 11.5, elevationMeters: 520, yawDegrees: 15 },
    floors: [{ key: 'ground', name: 'Ground floor', short: '0', order: 0, z: 0, height: 3, rooms: [],
      backdrop: { pictureToken: 'no-picture', widthPx: 1, heightPx: 1, origin: [0, 0], metresPerPixel: 1, turnDegrees: 0 } }],
  });
});

// ---- What an outside review found: each of these was wrong once.

it('a save expects the edit time that came with the draft, not an older one of the building', async () => {
  let read = 0;
  on.BuildingByToken = () => {
    const now = building();
    if (read++ === 0) someoneElse('Cold store');
    return { buildingsByToken: [now] };
  };
  await rename('Freezer');
  click('Save');
  await saved();
  expect(calls('SaveBuildingDraft')[0].variables.expectedUpdatedAt).toBe('2026-12-20T10:00:01Z');
});

it('publishing first names every device that loses its place, also one moved after the draft was opened and saved', async () => {
  show();
  fireEvent.click(await screen.findByRole('button', { name: /^Cold store/ }));
  click('Remove room');
  moves('pump-1', 'cold', 12, 6);
  click('Save');
  await saved();
  click('Publish');
  const dialog = await screen.findByRole('dialog');
  expect(dialog.textContent).toContain('2 devices lose their place:Pump 1Cold store temperature');
  await inDialog('Cancel');
  expect(calls('PublishBuilding')).toEqual([]);
  click('Publish');
  await inDialog('Publish');
  expect(await screen.findByText('Version 4 is live.')).toBeTruthy();
  expect(calls('PublishBuilding')[0].variables.expectedEpoch).toBe('5');
});

it('a device moved while the question is open stops the publishing, and the next question shows it', async () => {
  show();
  fireEvent.click(await screen.findByRole('button', { name: /^Cold store/ }));
  type('Corner 1, metres to the right', '13');
  type('Corner 4, metres to the right', '13');
  click('Save');
  await saved();
  click('Publish');
  expect((await screen.findByRole('dialog')).textContent).not.toContain('place:');
  moves('pump-1', 'cold', 11, 6);
  await inDialog('Publish');
  expect(await screen.findByText(/Devices were moved while you were publishing/)).toBeTruthy();
  expect(server.version).toBe(3);
  click('Publish');
  expect((await screen.findByRole('dialog')).textContent).toContain('1 device loses its place:Pump 1');
});

// The server refuses at once when a device is held by another change. Draft, version and devices are as they were.
it('publishing that met a busy device says so, and not that devices were moved', async () => {
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  on.PublishBuilding = () => refusal({ code: 'STALE_WRITE' });
  click('Publish');
  await inDialog('Publish');
  expect(await screen.findByText(/was busy for a moment.*try again/)).toBeTruthy();
  expect(screen.queryByText(/Devices were moved/)).toBeNull();
});

it('saving that met a busy device says so, and not that the server did not answer', async () => {
  await rename('Freezer');
  on.SaveBuildingDraft = () => refusal({ code: 'STALE_WRITE' });
  click('Save');
  expect(await screen.findByText(/was busy for a moment.*try again/)).toBeTruthy();
  expect(screen.queryByText(/did not answer/)).toBeNull();
  expect(button('Save').disabled).toBe(false);
});

it('copying a version that met a busy device says so, and not that someone changed the plan', async () => {
  show();
  await tab('Versions');
  on.RollbackBuilding = () => refusal({ code: 'STALE_WRITE' });
  press((await screen.findAllByRole('button', { name: /Copy to draft/ }))[0]);
  await inDialog('Copy to draft');
  expect(await screen.findByText(/was busy for a moment.*try again/)).toBeTruthy();
  expect(screen.queryByText(/Someone else changed this plan/)).toBeNull();
});

it('nothing is published when the live plan cannot be read first', async () => {
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  on.PublishedBuilding = () => null;
  click('Publish');
  expect(await screen.findByText(/^The server did not answer/)).toBeTruthy();
  expect(screen.queryByRole('dialog')).toBeNull();
});

const field = (name: string) => screen.getByRole<HTMLInputElement>('spinbutton', { name });
async function pickPump() {
  on.PlaceDevice = (v) => {
    if (v.request.expectedEpoch !== server.epoch) return refusal({ code: 'STALE_WRITE' });
    moves('pump-1', v.request.roomKey, v.request.point.x, v.request.point.y, v.request.point.z);
    return { placeDevice: server.epoch };
  };
  on.UnplaceDevice = () => {
    placements = placements.filter((p) => p.deviceToken !== 'pump-1');
    server.epoch = String(Number(server.epoch) + 1);
    return { unplaceDevice: server.epoch };
  };
  show();
  await tab('Devices');
  fireEvent.click(await screen.findByRole('button', { name: /^Pump 1/ }));
}

it('a device someone else moved shows its new place and waits for a new choice', async () => {
  await pickPump();
  type('Pump 1, metres to the right', '12');
  moves('pump-1', 'plant', 3, 7, 2);
  click('Move here');
  expect(await screen.findByText(/changed a moment ago/)).toBeTruthy();
  expect([field('Pump 1, metres to the right').value, field('Pump 1, metres ahead').value, field('Pump 1, metres above the floor').value]).toEqual(['3', '7', '2']);
  expect(button('Move here').disabled).toBe(true);
  type('Pump 1, metres to the right', '4');
  click('Move here');
  expect(await screen.findByText('Pump 1 is in Plant room now.')).toBeTruthy();
  expect(calls('PlaceDevice')[1].variables.request.point).toEqual({ x: 4, y: 7, z: 2 });
});

it('a device on the plan of another building is said to be there, not to have changed a moment ago', async () => {
  await pickPump();
  // Someone took it over to another building after this plan was read.
  on.PlaceDevice = () => {
    placements = placements.filter((p) => p.deviceToken !== 'pump-1');
    return refusal({ code: 'DEVICE_PLACED_ELSEWHERE' });
  };
  type('Pump 1, metres to the right', '3');
  click('Move here');
  expect(await screen.findByText(/on the plan of another building\. Take it off that plan first/)).toBeTruthy();
  expect(screen.queryByText(/changed a moment ago/)).toBeNull();
});

it.each([['a change that was made', false], ['a conflict', true]])('after %s a plan that cannot be read again is called old, and nothing is moved on it', async (_, conflict) => {
  await pickPump();
  const read = on.BuildingByToken;
  on.BuildingByToken = () => null;
  type('Pump 1, metres to the right', '3');
  if (conflict) { moves('temp-1', 'cold', 12, 6); click('Move here'); } else click('Take off the plan');
  expect((await screen.findByRole('alert')).textContent).toContain('What you see may be out of date');
  expect(screen.queryByText(/You see them as they are now/)).toBeNull();
  expect(button('Move here').disabled).toBe(true);
  expect(button('Take off the plan').disabled).toBe(true);
  on.BuildingByToken = read;
  click('Retry');
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull());
  expect(screen.queryAllByRole('button', { name: /^Pump 1/ })).toHaveLength(conflict ? 1 : 0);
});

it('a height that is empty or no number does not move a device to its old one', async () => {
  await pickPump();
  type('Pump 1, metres to the right', '3');
  expect(button('Move here').disabled).toBe(false);
  type('Pump 1, metres above the floor', '2x');
  expect(button('Move here').disabled).toBe(true);
});

/** Asks for version 2, and holds the answer back until it is released. */
async function takeTwo() {
  let release!: () => void;
  const roll = on.RollbackBuilding;
  on.RollbackBuilding = async (v) => { await new Promise<void>((go) => { release = go; }); return roll(v); };
  show();
  await tab('Versions');
  press((await screen.findAllByRole('button', { name: 'Copy to draft' }))[1]);
  await inDialog('Copy to draft');
  await waitFor(() => expect(calls('RollbackBuilding')).toHaveLength(1));
  return () => act(async () => release());
}

it('while a version replaces the draft nothing can be typed into it', async () => {
  const release = await takeTwo();
  await tab('Picture and scale');
  expect(screen.queryByRole('textbox', { name: 'Name of the floor' })).toBeNull();
  await release();
  expect(await screen.findByText(/^Version 2 is in the draft now/)).toBeTruthy();
  await tab('Picture and scale');
  expect(screen.getByRole('textbox', { name: 'Name of the floor' })).toBeTruthy();
});

it('a draft someone saved over the copied version is not called that version', async () => {
  const roll = on.RollbackBuilding;
  on.RollbackBuilding = (v) => { const done = roll(v); someoneElse('Their store'); return done; };
  const release = await takeTwo();
  await release();
  expect(await screen.findByText('Someone else changed this plan')).toBeTruthy();
  expect(screen.queryByText(/^Version 2 is in the draft now/)).toBeNull();
});

it('a room that is half drawn stays through a look at another tab, is unsaved, and is not published around', async () => {
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  click('Draw a room');
  for (const key of ['Enter', 'ArrowRight', 'Enter']) fireEvent.keyDown(screen.getByTestId('canvas'), { key });
  expect(screen.getByText('You have changes that are not saved.')).toBeTruthy();
  expect(button('Publish').disabled).toBe(true);
  expect(screen.getByText(/still drawing a room/)).toBeTruthy();
  await tab('Devices');
  await tab('Rooms');
  expect(field('Corner 2, metres ahead')).toBeTruthy();
  click('Stop drawing');
  expect(screen.getByText('All changes are saved.')).toBeTruthy();
  expect(button('Publish').disabled).toBe(false);
});

it.each(['', '3x'])('a floor height of “%s” is not saved as the old one, also after a look at another tab', async (text) => {
  show();
  await tab('Picture and scale');
  fireEvent.change(screen.getByRole('textbox', { name: 'Name of the floor' }), { target: { value: 'Hall' } });
  type('Height (m)', text);
  expect(field('Height (m)').value).toBe(text);
  expect(button('Save').disabled).toBe(true);
  expect(screen.getByText(/^The floor needs a name and a height/)).toBeTruthy();
  await tab('Rooms');
  expect(button('Save').disabled).toBe(true);
  await tab('Picture and scale');
  expect(field('Height (m)').value).toBe('');
  type('Height (m)', '4');
  click('Save');
  await saved();
  expect(theDraft().floors[0]).toMatchObject({ name: 'Hall', height: 4 });
});

it.each(['', '1-'])('a corner number of “%s” is not saved as the old one', async (text) => {
  await rename('Freezer');
  type('Corner 2, metres to the right', text);
  expect(field('Corner 2, metres to the right').value).toBe(text);
  expect(button('Save').disabled).toBe(true);
  expect(screen.getByText(/missing a number/)).toBeTruthy();
  expect(document.querySelector('svg')!.innerHTML).not.toContain('NaN');
  type('Corner 2, metres to the right', '17');
  click('Save');
  await saved();
  expect(theDraft().floors[0].rooms[1].polygon[1]).toEqual([17, 0]);
});

it('a direction that is no number does not give the picture its scale', async () => {
  show();
  await tab('Picture and scale');
  type('Second point, pixels from the left', '540');
  type('Second point, pixels from the bottom', '60');
  type('True distance between them (m)', '20');
  expect(button('Use this scale').disabled).toBe(false);
  type('Direction to the second point (°)', '9o');
  expect(button('Use this scale').disabled).toBe(true);
});

it('the versions mark the newest as live, also when someone else published it since', async () => {
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  const older = (on.BuildingVersions({}) as { buildingVersions: object[] }).buildingVersions;
  on.BuildingVersions = () => ({ buildingVersions: [{ version: 4, publishedAt: '2026-12-21T10:00:00Z', publishedBy: 'bo' }, ...older] });
  await tab('Versions');
  expect((await screen.findByText('Live')).closest('tr')!.textContent).toMatch(/^4 /);
});

it('a building that was never published can be deleted, after a question', async () => {
  server.version = null;
  on.DeleteBuilding = () => ({ deleteBuilding: true });
  await rename('Freezer');
  click('Delete');
  expect((await screen.findByRole('dialog')).textContent).toContain('Delete “Juniper House” (hq)?');
  await inDialog('Delete');
  expect(await screen.findByText('The buildings')).toBeTruthy();
  expect(calls('DeleteBuilding')[0].variables).toEqual({ token: 'hq', expectedUpdatedAt: '2026-12-20T10:00:00Z' });
  expect(keptWork('hq')).toBeNull();
});

it('a building someone else changed is not deleted, and a published one has no Delete', async () => {
  server.version = null;
  on.DeleteBuilding = () => refusal({ code: 'STALE_WRITE' });
  show();
  await screen.findByRole('button', { name: 'Delete' });
  someoneElse('Their store');
  server.version = 1;
  click('Delete');
  await inDialog('Delete');
  expect(await screen.findByText('Someone else changed this plan')).toBeTruthy();
  click('Keep my drawing');
  expect(screen.queryByRole('button', { name: 'Delete' })).toBeNull();
});

it('a building made anew under the same ID between two reads is shown under its own name before it can be deleted', async () => {
  server.version = null;
  on.DeleteBuilding = () => ({ deleteBuilding: true });
  let name = 'Old annex';
  on.BuildingByToken = () => ({ buildingsByToken: [{ ...building(), name }] });
  const read = on.BuildingDraft;
  on.BuildingDraft = (v) => {
    if (name === 'Old annex') { name = 'New hall'; server.stamp += 1; }
    return read(v);
  };
  show();
  press(await screen.findByRole('button', { name: 'Delete' }));
  expect((await screen.findByRole('dialog')).textContent).toContain('Delete “New hall” (hq)?');
  await inDialog('Delete');
  await screen.findByText('The buildings');
  expect(calls('DeleteBuilding')[0].variables.expectedUpdatedAt).toBe('2026-12-20T10:00:01Z');
});

/** Asks to publish, and holds the live plan back until it is released. */
async function publishSlowly() {
  let release!: () => void;
  const live = on.PublishedBuilding;
  on.PublishedBuilding = async (v) => { await new Promise<void>((go) => { release = go; }); return live(v); };
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  click('Publish');
  await waitFor(() => expect(calls('PublishedBuilding')).toHaveLength(1));
  return () => act(async () => { release(); await new Promise((later) => setTimeout(later, 50)); });
}

it('publishing is not asked over another page', async () => {
  const release = await publishSlowly();
  fireEvent.click(screen.getByRole('link', { name: 'All devices' }));
  await screen.findByText('The devices');
  await release();
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(calls('PublishBuilding')).toEqual([]);
});

it.each([['another name', () => { fireEvent.click(screen.getByRole('button', { name: /^Cold store/ })); type('Name of the room', 'Freezer'); }],
  ['a half-drawn room', () => { click('Draw a room'); fireEvent.keyDown(screen.getByTestId('canvas'), { key: 'Enter' }); }],
])('publishing asks nothing after %s while the live plan was read', async (_, draw) => {
  const release = await publishSlowly();
  draw();
  await release();
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(screen.getByText(/You changed the plan while the live one was being read/)).toBeTruthy();
  expect(calls('PublishBuilding')).toEqual([]);
});

it('a question about publishing goes away with its page', async () => {
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  click('Publish');
  await screen.findByRole('dialog');
  fireEvent.click(screen.getByText('All devices'));
  await screen.findByText('The devices');
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  expect(calls('PublishBuilding')).toEqual([]);
});

it('reading the plan again takes back what was said before it', async () => {
  await pickPump();
  const read = on.BuildingByToken;
  on.BuildingByToken = () => null;
  click('Take off the plan');
  expect(await screen.findByText('Pump 1 is no longer on the plan.')).toBeTruthy();
  placements = [...placements, plan().placements[0]];
  on.BuildingByToken = read;
  click('Retry');
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull());
  expect(screen.queryByText('Pump 1 is no longer on the plan.')).toBeNull();
  expect(screen.getByRole('button', { name: /^Pump 1/ }).textContent).toContain('Plant room');
});

// ---- Several floors.

/** The ground floor with one upstairs. Its picture lies differently, its room is right above the plant room. */
const twoFloors = (): PlanDocument => {
  const one = draft();
  return { ...one, schemaVersion: 2, floors: [
    { ...one.floors[0], key: 'up', name: 'First floor', short: '1', order: 1, z: 3,
      backdrop: { pictureToken: 'pic-up', widthPx: 800, heightPx: 600, origin: [100, 500], metresPerPixel: 0.05, turnDegrees: 0 },
      rooms: [{ key: 'office', name: 'Office', kind: 'ROOM', polygon: [[0, 0], [10, 0], [10, 8], [0, 8]] }] },
    one.floors[0],
  ] };
};
const startWith = (document: PlanDocument) => { severalFloors = true; server.text = JSON.stringify(document); };
const toFloor = (name: string | RegExp) => fireEvent.click(screen.getByRole('radio', { name }));
const text = (name: string) => screen.getByRole<HTMLInputElement>('textbox', { name });
const write = (name: string, value: string) => fireEvent.change(text(name), { target: { value } });
const theNames = () => screen.getAllByRole('radio').map((radio) => [radio.getAttribute('aria-label'), radio.textContent]);
const keyed = (document: PlanDocument, key: string) => document.floors.find((floor) => floor.key === key)!;

it('offers no other floor while the server takes only one, and says why a plan with several cannot be changed', async () => {
  const { unmount } = show();
  await tab('Picture and scale');
  expect(screen.queryByRole('button', { name: /^Add floor/ })).toBeNull();
  expect(screen.queryByRole('spinbutton', { name: 'Elevation (m)' })).toBeNull();
  unmount();
  server.text = JSON.stringify(twoFloors());
  show();
  expect(await screen.findByText(/^Plans with several floors are switched off on this instance/)).toBeTruthy();
  expect(screen.queryByText(/made with a newer version/)).toBeNull();
  for (const name of ['Picture and scale', 'Rooms']) expect(screen.getByRole<HTMLButtonElement>('tab', { name }).disabled).toBe(true);
  expect(button('Save').disabled && button('Publish').disabled).toBe(true);
  // Placing a device and copying an earlier version do not need the draft.
  expect(await screen.findByRole('button', { name: /^Pump 1/ })).toBeTruthy();
  await tab('Versions');
  expect((await screen.findAllByRole<HTMLButtonElement>('button', { name: 'Copy to draft' }))[1].disabled).toBe(false);
});

it('a plan of a really newer version is still called that', async () => {
  startWith({ ...twoFloors(), schemaVersion: 9 as never });
  show();
  expect(await screen.findByText(/made with a newer version/)).toBeTruthy();
  expect(screen.queryByText(/switched off/)).toBeNull();
});

it('a server from before several floors reads as an upgrade in progress', async () => {
  on.BuildingDraft = () => ({ errors: [{ message: 'Cannot query field "severalFloors" on type "BuildingDraft".' }] });
  show();
  expect(await screen.findByText(/still being upgraded/)).toBeTruthy();
});

it('a floor added above and one below start where the others end, and the ground floor stays as it is', async () => {
  startWith(draft());
  show();
  await tab('Picture and scale');
  click('Add floor above');
  expect(text('Name of the floor').value).toBe('Floor 1');
  expect(field('Elevation (m)').value).toBe('3');
  toFloor(/Ground floor/);
  expect(field('Elevation (m)').disabled).toBe(true);
  expect(screen.queryByRole('button', { name: 'Remove floor' })).toBeNull();
  click('Add floor below');
  expect(text('Name of the floor').value).toBe('Basement 1');
  expect(screen.getAllByRole('radio').map((radio) => radio.textContent)).toEqual(['-1', 'G', '1']);
  click('Save');
  await saved();
  const sent = theDraft();
  expect(sent.schemaVersion).toBe(2);
  expect(sent.floors.map(({ order, z, height }) => [order, z, height])).toEqual([[0, 0, 3], [1, 3, 3], [-1, -3, 3]]);
  expect(sent.floors[0]).toEqual(draft().floors[0]);
  expect(screen.getByText('“Floor 1” needs a floor picture with its scale before you publish.')).toBeTruthy();
});

it('saving a change to one floor keeps its siblings exactly as they were', async () => {
  startWith(twoFloors());
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  toFloor(/First floor/);
  fireEvent.click(screen.getByRole('button', { name: /^Office/ }));
  type('Name of the room', 'Studio');
  await tab('Picture and scale');
  write('Name of the floor', ' Upper floor ');
  click('Save');
  await saved();
  const sent = theDraft();
  expect(sent.floors.map(({ key }) => key)).toEqual(['up', 'g']);
  expect(keyed(sent, 'g')).toEqual(keyed(twoFloors(), 'g'));
  expect(keyed(sent, 'up')).toEqual({ ...keyed(twoFloors(), 'up'), name: 'Upper floor', rooms: [{ ...keyed(twoFloors(), 'up').rooms[0], name: 'Studio' }] });
});

it('a landmark has the same metres on every floor, each picture lying in its own way', async () => {
  startWith(twoFloors());
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  const centre = async () => {
    click('Draw a room');
    fireEvent.keyDown(screen.getByTestId('canvas'), { key: 'Enter' });
    return [field('Corner 1, metres to the right').value, field('Corner 1, metres ahead').value];
  };
  toFloor(/First floor/);
  // The middle of the picture upstairs, by its own zero point and scale.
  expect(await centre()).toEqual(['15', '10']);
  // The plant room below is dashed exactly under the office, which has the same corners.
  const outline = (selector: string) => document.querySelector(selector)!.getAttribute('points')!.split(' ').map((point) => point.split(',').map((n) => Math.round(Number(n))));
  expect(outline('[data-under]')).toEqual(outline('polygon[data-room="Office"]'));
  toFloor(/Ground floor/);
  expect(await centre()).toEqual(['9.2', '5.8']);
});

it('a room and a picture that were begun belong to their floor', async () => {
  startWith(twoFloors());
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  click('Draw a room');
  fireEvent.keyDown(screen.getByTestId('canvas'), { key: 'Enter' });
  toFloor(/First floor/);
  expect(screen.getByRole('button', { name: 'Draw a room' })).toBeTruthy();
  expect(screen.getByText(/You are still drawing a room/)).toBeTruthy();
  await tab('Picture and scale');
  pick();
  await answer({ picture: cleaned });
  expect(await screen.findByText(/The new picture is not part of the plan yet/)).toBeTruthy();
  toFloor(/Ground floor/);
  expect(screen.queryByText(/The new picture is not part of the plan yet/)).toBeNull();
  await tab('Rooms');
  expect(field('Corner 1, metres to the right')).toBeTruthy();
});

it('a picture that is still being prepared does not land on the floor shown next', async () => {
  startWith(twoFloors());
  show();
  await tab('Picture and scale');
  pick();
  toFloor(/First floor/);
  await answer({ picture: cleaned });
  await act(async () => { await new Promise((later) => setTimeout(later, 20)); });
  expect(screen.queryByText(/The new picture is not part of the plan yet/)).toBeNull();
  expect(screen.getByText('All changes are saved.')).toBeTruthy();
});

it.each(['', '3x'])('an elevation of “%s” is not saved as the old one', async (typed) => {
  startWith(twoFloors());
  show();
  await tab('Picture and scale');
  toFloor(/First floor/);
  type('Elevation (m)', typed);
  expect(screen.getByText(/“First floor” needs a name, a short name, an elevation/)).toBeTruthy();
  expect(button('Save').disabled).toBe(true);
  await tab('Rooms');
  await tab('Picture and scale');
  expect(field('Elevation (m)').value).toBe('');
  type('Elevation (m)', '4.5');
  click('Save');
  await saved();
  expect(keyed(theDraft(), 'up').z).toBe(4.5);
});

it('floors may leave a gap but not run into each other, and one moved below the ground floor is counted from there', async () => {
  startWith(twoFloors());
  show();
  await tab('Picture and scale');
  toFloor(/First floor/);
  type('Elevation (m)', '2.9');
  expect(screen.getByText(/“First floor” starts below the ceiling of “Ground floor”/)).toBeTruthy();
  expect(button('Save').disabled).toBe(true);
  type('Elevation (m)', '-4');
  click('Save');
  await saved();
  expect(theDraft().floors.map(({ key, order, z }) => [key, order, z])).toEqual([['up', -1, -4], ['g', 0, 0]]);
});

it('without its second floor the plan is one of a single floor again, after a question', async () => {
  startWith(twoFloors());
  show();
  await tab('Picture and scale');
  toFloor(/First floor/);
  click('Remove floor');
  expect((await screen.findByRole('dialog')).textContent).toContain('“First floor” and its 1 room');
  await inDialog('Remove floor');
  await waitFor(() => expect(screen.queryByRole('radiogroup')).toBeNull());
  expect(text('Name of the floor').value).toBe('Ground floor');
  click('Save');
  await saved();
  expect(theDraft()).toEqual(draft());
});

it('two floors go live together, and an earlier version with one floor comes back into the draft', async () => {
  const versions: Record<number, string> = { 3: server.text };
  const publish = on.PublishBuilding;
  on.PublishBuilding = (v) => { const answer = publish(v); versions[server.version!] = server.text; return answer; };
  on.RollbackBuilding = (v) => { server = { ...server, text: versions[v.version], stamp: server.stamp + 1 }; return { rollbackBuilding: building() }; };
  on.BuildingVersions = () => ({ buildingVersions: Object.keys(versions).map(Number).reverse().map((version) => ({ version, publishedAt: '2026-12-20T10:00:00Z', publishedBy: 'ann' })) });
  startWith(twoFloors());
  // It stands upstairs while the ground floor is shown, and loses its place only with its floor.
  placements = [...placements, { deviceToken: 'fan-9', floorKey: 'up', roomKey: 'office', point: { x: 1, y: 1, z: 1 } }];
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  click('Publish');
  expect((await screen.findByRole('dialog')).textContent).not.toContain('place:');
  await inDialog('Publish');
  expect(await screen.findByText('Version 4 is live.')).toBeTruthy();
  expect((JSON.parse(versions[4]) as PlanDocument).floors).toHaveLength(2);
  toFloor(/First floor/);
  await tab('Versions');
  press((await screen.findAllByRole('button', { name: 'Copy to draft' }))[1]);
  await inDialog('Copy to draft');
  expect(await screen.findByText(/Version 3 is in the draft now/)).toBeTruthy();
  expect(screen.queryByRole('radiogroup')).toBeNull();
  expect(await screen.findByRole('button', { name: /^Cold store/ })).toBeTruthy();
  click('Publish');
  expect((await screen.findByRole('dialog')).textContent).toContain('1 device loses its place:fan-9');
});

it('a room the server refuses is shown on its floor', async () => {
  startWith(twoFloors());
  on.PublishBuilding = () => refusal({ code: 'INVALID_ARGUMENT', floor: 'up', room: 'office', reason: 'OVERLAPS' });
  show();
  await screen.findByRole('button', { name: /^Cold store/ });
  click('Publish');
  await inDialog('Publish');
  expect(await screen.findByText(/“Office, First floor” needs work/)).toBeTruthy();
  expect(text('Name of the room').value).toBe('Office');
});

it('a device is placed in the room of the floor that is shown, not in the one below it', async () => {
  startWith(twoFloors());
  const live = towerPlan();
  const [up, ground] = live.floors;
  placements = plan().placements;
  on.PublishedBuilding = () => ({ publishedBuilding: { ...live, floors: [ground, up], building: building(), placements } });
  on.PlaceDevice = (v) => {
    placements = placements.map((p) => (p.deviceToken === 'pump-1' ? { ...p, floorKey: 'up', roomKey: v.request.roomKey, point: v.request.point } : p));
    return { placeDevice: '5' };
  };
  show();
  await tab('Devices');
  fireEvent.click(await screen.findByRole('button', { name: /^Pump 1/ }));
  expect(field('Pump 1, metres to the right').value).toBe('2');
  toFloor(/First floor/);
  // Its place below is not taken over.
  expect(field('Pump 1, metres to the right').value).toBe('');
  expect(button('Move here').disabled).toBe(true);
  expect(document.querySelectorAll('[data-mark]')).toHaveLength(0);
  type('Pump 1, metres to the right', '2');
  type('Pump 1, metres ahead', '5');
  expect(screen.getByText('In Office')).toBeTruthy();
  click('Move here');
  expect(await screen.findByText('Pump 1 is in Office now.')).toBeTruthy();
  expect(calls('PlaceDevice')[0].variables.request).toMatchObject({ roomKey: 'office', point: { x: 2, y: 5, z: 1 } });
  expect(screen.getByRole('button', { name: /^Pump 1/ }).textContent).toContain('Office, First floor');
  fireEvent.click(screen.getByRole('button', { name: /^Cold store temperature/ }));
  expect(screen.getByRole('radio', { name: /Ground floor/ }).getAttribute('aria-checked')).toBe('true');
});

// The server looks for the floor by its key: another ground floor with the same room at the same place keeps no device.
it.each([
  ['one floor under another key', (): PlanDocument => ({ ...draft(), floors: [{ ...draft().floors[0], key: 'new' }] })],
  ['two floors with the old one moved upstairs', (): PlanDocument => {
    const [ground] = draft().floors;
    return { ...draft(), schemaVersion: 2, floors: [{ ...ground, key: 'new' }, { ...ground, order: 1, z: 3, rooms: [{ ...ground.rooms[0], key: 'other' }] }] };
  }],
])('a draft that replaces the ground floor names every device that loses its place: %s', async (_name, document) => {
  startWith(document());
  show();
  await tab('Picture and scale');
  click('Publish');
  const said = (await screen.findByRole('dialog')).textContent;
  expect(said).toContain('2 devices lose their place:');
  expect(said).toContain('Pump 1');
  expect(said).toContain('Cold store temperature');
});

it('with one floor in the draft, a device upstairs is not drawn on the ground floor and keeps its own floor', async () => {
  const live = towerPlan();
  const [up, ground] = live.floors;
  // Right above the plant room.
  on.PublishedBuilding = () => ({ publishedBuilding: { ...live, floors: [ground, up], building: building(), placements: [...plan().placements, { deviceToken: 'fan-9', floorKey: 'up', roomKey: 'office', point: { x: 3, y: 3, z: 2 } }] } });
  show();
  await tab('Devices');
  const fan = await screen.findByRole('button', { name: /^Fan 9/ });
  const marks = () => [...document.querySelectorAll('[data-mark]')].map((mark) => mark.getAttribute('data-mark'));
  expect(marks()).toEqual(['pump-1', 'temp-1']);
  expect(fan.textContent).toContain('Office, First floor');
  fireEvent.click(fan);
  expect(screen.getByRole('radio', { name: /First floor/ }).getAttribute('aria-checked')).toBe('true');
  expect(marks()).toEqual(['fan-9']);
  expect(screen.getByText('In Office')).toBeTruthy();
});

/** Opens a draft with one floor while a version with two is there to be copied back. */
async function takeTwoFloors() {
  on.RollbackBuilding = () => {
    server = { ...server, text: JSON.stringify(twoFloors()), stamp: server.stamp + 1 };
    return { rollbackBuilding: building() };
  };
  show();
  await tab('Versions');
  press((await screen.findAllByRole('button', { name: 'Copy to draft' }))[0]);
  await inDialog('Copy to draft');
}

it.each([true, false])('a version with two floors replaces a draft with one, also when several floors were not allowed yet when it was opened (allowed: %s)', async (allowed) => {
  severalFloors = allowed;
  const first = on.BuildingDraft;
  on.BuildingDraft = (v) => { const answer = first(v); severalFloors = true; return answer; };
  await takeTwoFloors();
  expect(await screen.findByText(/is in the draft now/)).toBeTruthy();
  toFloor(/First floor/);
  expect(screen.getByRole('button', { name: /^Office/ })).toBeTruthy();
  await tab('Picture and scale');
  expect(screen.getByRole('button', { name: 'Add floor above' })).toBeTruthy();
});

it('a version with two floors that cannot be edited here takes the old draft off the page', async () => {
  await takeTwoFloors();
  expect(await screen.findByText(/switched off on this instance/)).toBeTruthy();
  expect(button('Save').disabled).toBe(true);
  expect(await screen.findByRole('button', { name: /^Pump 1/ })).toBeTruthy();
  expect(screen.queryByText(/did not answer/)).toBeNull();
});

it('what was marked and typed for a scale stays on its floor, also after a look at another tab', async () => {
  startWith(twoFloors());
  show();
  await tab('Picture and scale');
  type('Second point, pixels from the left', '540');
  type('True distance between them (m)', '20');
  toFloor(/First floor/);
  expect([field('Second point, pixels from the left').value, field('True distance between them (m)').value]).toEqual(['', '']);
  type('True distance between them (m)', '7');
  await tab('Rooms');
  toFloor(/Ground floor/);
  await tab('Picture and scale');
  expect([field('Second point, pixels from the left').value, field('True distance between them (m)').value]).toEqual(['540', '20']);
  type('Second point, pixels from the bottom', '60');
  click('Use this scale');
  // Once it is the scale, nothing of it is left over.
  await tab('Picture and scale');
  expect(field('True distance between them (m)').value).toBe('');
  toFloor(/First floor/);
  expect(field('True distance between them (m)').value).toBe('7');
});

it('what was marked on a picture is not kept for the one that replaces it', async () => {
  show();
  await tab('Picture and scale');
  type('Second point, pixels from the left', '540');
  type('True distance between them (m)', '20');
  pick();
  await answer({ picture: cleaned });
  await screen.findAllByText(/^The new picture is not part of the plan yet/);
  expect([field('Second point, pixels from the left').value, field('True distance between them (m)').value]).toEqual(['', '']);
});

it('elevations are compared in whole millimetres each, as the server does', async () => {
  // 3.0005 becomes 3.001 and 6.0004 becomes 6: a millimetre too little, although the gap alone rounds to 3.
  const tight = twoFloors();
  expect(floorProblem([{ ...tight.floors[0], z: 6.0004 }, { ...tight.floors[0], key: 'mid', z: 3.0005, height: 3 }])).toMatchObject({ floor: { key: 'up' }, over: { key: 'mid' } });
  startWith(tight);
  show();
  await tab('Picture and scale');
  toFloor(/First floor/);
  type('Elevation (m)', '3.0004');
  click('Save');
  await saved();
  expect(keyed(theDraft(), 'up').z).toBe(3);
});

it('a plan with one floor shows the short name when its absence is what keeps it from being saved', async () => {
  const blank = draft();
  blank.floors[0].short = '';
  startWith(blank);
  show();
  await tab('Picture and scale');
  expect(screen.getByText(/needs a name, a short name, an elevation/)).toBeTruthy();
  write('Short name', 'G');
  expect(text('Short name').value).toBe('G');
  click('Save');
  await saved();
  expect(theDraft().floors[0].short).toBe('G');
});

it('a new floor never takes a name or short name that is in use', async () => {
  startWith(twoFloors());
  show();
  await tab('Picture and scale');
  click('Add floor above');
  expect([text('Name of the floor').value, text('Short name').value]).toEqual(['Floor 2', '2']);
  // Floor 2 goes under the first floor, which makes that one the second and the next number up a taken one.
  type('Elevation (m)', '-3');
  toFloor(/First floor/);
  click('Add floor above');
  const names = theNames();
  click('Add floor above');
  expect(new Set(theNames().map(([name]) => name)).size).toBe(names.length + 1);
  expect(new Set(theNames().map(([, short]) => short)).size).toBe(names.length + 1);
});

/** Where the pump stands on the live plan with two floors, and what the server does with a move. */
function towerWith(floors: () => BuildingPlan['floors']) {
  startWith(twoFloors());
  on.PublishedBuilding = () => ({ publishedBuilding: { ...towerPlan(), floors: floors(), building: building(), placements } });
  on.PlaceDevice = (v) => (v.request.expectedEpoch === server.epoch ? { placeDevice: server.epoch } : refusal({ code: 'STALE_WRITE' }));
}

it('after a conflict a place on a floor that is gone does not become one on the floor that is shown instead', async () => {
  const [up, ground] = towerPlan().floors;
  let floors = [ground, up];
  towerWith(() => floors);
  show();
  await tab('Devices');
  fireEvent.click(await screen.findByRole('button', { name: /^Pump 1/ }));
  toFloor(/First floor/);
  type('Pump 1, metres to the right', '3');
  type('Pump 1, metres ahead', '5');
  // Someone else publishes a version without the first floor.
  floors = [ground];
  server = { ...server, epoch: '9', version: 4 };
  click('Move here');
  expect(await screen.findByText(/changed a moment ago/)).toBeTruthy();
  // The place it has, not the one meant for upstairs.
  expect([field('Pump 1, metres to the right').value, field('Pump 1, metres ahead').value]).toEqual(['2', '6']);
  expect(button('Move here').disabled).toBe(true);
  expect(calls('PlaceDevice')).toHaveLength(1);
});

it('a place that was entered for a device stays while someone looks at another floor', async () => {
  const [up, ground] = towerPlan().floors;
  towerWith(() => [ground, up]);
  show();
  await tab('Devices');
  fireEvent.click(await screen.findByRole('button', { name: /^Pump 1/ }));
  toFloor(/First floor/);
  type('Pump 1, metres to the right', '3');
  type('Pump 1, metres ahead', '5');
  toFloor(/Ground floor/);
  expect(field('Pump 1, metres to the right').value).toBe('2');
  toFloor(/First floor/);
  expect([field('Pump 1, metres to the right').value, field('Pump 1, metres ahead').value]).toEqual(['3', '5']);
  // Another device starts from its own place.
  fireEvent.click(screen.getByRole('button', { name: /^Cold store temperature/ }));
  toFloor(/First floor/);
  expect(field('Cold store temperature, metres to the right').value).toBe('');
});

it.each(['the building holds at most 2000 rooms', 'writing building plan v2 is disabled'])('a refusal is shown with the reason the server gives: %s', async (reason) => {
  on.SaveBuildingDraft = () => refusal({ code: 'INVALID_VALUE' }, reason);
  await rename('Freezer');
  click('Save');
  expect((await screen.findByText(new RegExp(reason))).textContent).toMatch(/server/i);
});

// ---- The area of a room.

const areaBox = () => screen.getByRole<HTMLButtonElement>('button', { name: /^Area \(optional\)/ });
async function openRoom(name: RegExp) {
  show();
  fireEvent.click(await screen.findByRole('button', { name }));
}
const areaOf = (room: string) => theDraft().floors[0].rooms.find(({ key }) => key === room)!.area;

it('a room is linked to an area by its number and ID, moved to another one, and let go of it', async () => {
  await openRoom(/^Cold store/);
  expect(screen.getByText('Customers see a room only through its area.')).toBeTruthy();
  await waitFor(() => expect(areaBox().disabled).toBe(false));
  const choose = (name: RegExp) => { click(/^Area \(optional\)/); click(name); };
  choose(/^Plantplant-area/);
  expect(areaBox().textContent).toBe('Plant');
  click('Save');
  await saved();
  expect(areaOf('cold')).toEqual({ id: '3', token: 'plant-area' });
  choose(/^north/);
  click('Save');
  await waitFor(() => expect(areaOf('cold')).toEqual({ id: '12', token: 'north' }));
  click('Clear');
  await waitFor(() => expect(button('Save').disabled).toBe(false));
  click('Save');
  await waitFor(() => expect(areaOf('cold')).toBeUndefined());
  expect(areaOf('plant')).toEqual({ id: '3', token: 'plant-area' });
});

it.each([['was deleted', () => []], ['was made anew under the same ID', () => [{ id: '44', token: 'plant-area', name: 'Plant' }]]])('an area that %s is called gone, and the link can be removed', async (_, left) => {
  areas = left();
  await openRoom(/^Plant room/);
  expect(await screen.findByText(/^The linked area plant-area was deleted or changed its ID/)).toBeTruthy();
  click('Remove link');
  expect(screen.queryByText(/^The linked area/)).toBeNull();
  click('Save');
  await saved();
  expect(areaOf('plant')).toBeUndefined();
});

it('a save refused for its area leads to the room and says so, though the area was still in the list', async () => {
  on.SaveBuildingDraft = () => refusal({ code: 'INVALID_ARGUMENT', floor: 'g', room: 'plant', reason: 'AREA' });
  await rename('Freezer');
  click('Save');
  expect(await screen.findByText(/^The linked area plant-area was deleted/)).toBeTruthy();
  expect(screen.getByRole<HTMLInputElement>('textbox', { name: 'Name of the room' }).value).toBe('Plant room');
  expect(button('Remove link')).toBeTruthy();
});

it('an earlier version whose area is gone is not copied, and says why', async () => {
  on.RollbackBuilding = () => refusal({ code: 'INVALID_ARGUMENT', room: 'cold', reason: 'AREA' });
  show();
  await tab('Versions');
  press((await screen.findAllByRole('button', { name: 'Copy to draft' }))[1]);
  await inDialog('Copy to draft');
  expect(await screen.findByText(/^Version 2 links a room to an area that was deleted/)).toBeTruthy();
});

it('someone who may not read areas keeps the link and has nothing to choose', async () => {
  on.Areas = () => refusal({ code: 'FORBIDDEN' });
  await openRoom(/^Plant room/);
  expect(await screen.findByText(/^Linked to the area plant-area\. You may not read areas/)).toBeTruthy();
  expect(screen.queryByRole('button', { name: /^Area \(optional\)/ })).toBeNull();
  type('Name of the room', 'Boiler room');
  click('Save');
  await saved();
  expect(areaOf('plant')).toEqual({ id: '3', token: 'plant-area' });
});

it('areas that cannot be read are not called gone', async () => {
  const read = on.Areas;
  on.Areas = () => null;
  await openRoom(/^Plant room/);
  expect(await screen.findByText(/^The areas could not be read/)).toBeTruthy();
  expect(screen.queryByText(/^The linked area/)).toBeNull();
  on.Areas = read;
  click('Retry');
  await waitFor(() => expect(areaBox().textContent).toBe('Plant'));
});

// ---- Rooms from a building file. The reader's answer is given; e2e/import-frame reads a real one.

const outline = (x: number, y: number, side = 4) => [[x, y], [x + side, y], [x + side, y + side], [x, y + side]];
const space = (n: number, name: string | null, over: object) => ({ id: `2aaaaaaaaaaaaaaaaaaaa${n}`, number: null, name, storey: 1, place: null, outline: null, height: null, problem: null, ...over });
const storey = (name: string, elevation: number) => ({ id: null, name, elevation, building: '0ccccccccccccccccccccc' });
/** The key of the room with that ID in that building. */
const keyOf = (n: number) => `ifc-269a69a69a69a69a69a69a69a69a69a6-a492492492492492492492492492490${n}`;
beforeEach(() => {
  // In the file everything lies 100 m further to the right than on the plan.
  ifc.answer = { schema: 'IFC4', storeys: [storey('Upstairs', 103.2), storey('Street level', 100)], spaces: [
    space(0, 'Archive', { outline: outline(100, 8), height: 2.7 }),
    space(1, 'Server room', { outline: outline(104, 8), height: 2.5 }),
    space(2, 'Shaft', { problem: 'holes' }),
    space(3, 'Over the store', { outline: outline(112, 2), height: 2.7 }),
    space(4, 'Attic', { storey: 0, outline: outline(100, 0), height: 2 }),
  ] };
});
/** Chooses the file on the first tab and says which storey is the ground floor. */
async function chooseFile(level = 'Street level', before = () => {}) {
  show();
  await tab('Picture and scale');
  await screen.findByRole('button', { name: 'Choose an IFC file' });
  before();
  const file = new File(['ISO-10303-21;'], 'house.ifc');
  fireEvent.change(document.querySelector('input[accept=".ifc"]')!, { target: { files: [file] } });
  fireEvent.click(await screen.findByRole('radio', { name: new RegExp(`^${level}`) }));
}
function setLandmarks() {
  const places = { 'Landmark 1, In the file': [100, 0], 'Landmark 1, On the plan': [0, 0], 'Landmark 2, In the file': [118, 0], 'Landmark 2, On the plan': [18, 0] };
  for (const [name, [right, ahead]] of Object.entries(places)) {
    type(`${name}, metres to the right`, String(right));
    type(`${name}, metres ahead`, String(ahead));
  }
}

it('rooms of a building file are looked at first, join the draft when someone says so, and are saved beside those that were there', async () => {
  await chooseFile();
  expect(screen.getByRole('radio', { name: /Upstairs.*1 room · 3.2 m from the ground floor/ })).toBeTruthy();
  expect(screen.getByText(/^Set both landmarks/)).toBeTruthy();
  setLandmarks();
  expect(within(screen.getByRole('list', { name: '2 rooms come in' })).getAllByRole('listitem').map((row) => row.textContent)).toEqual(['Archive', 'Server room']);
  expect(within(screen.getByRole('list', { name: '2 rooms stay out' })).getAllByRole('listitem').map((row) => row.textContent))
    .toEqual(['ShaftIt has a hole, for example around a shaft or a column.', 'Over the storeIt lies partly over another room.']);
  // Nothing was written or changed, here or there.
  expect(screen.getByText('All changes are saved.')).toBeTruthy();
  expect(theDraft()).toEqual(draft());
  click('Add 2 rooms to the draft');
  expect(await screen.findByText(/^2 rooms from the file are in the draft/)).toBeTruthy();
  expect(calls('SaveBuildingDraft')).toEqual([]);
  expect(screen.getByText('You have changes that are not saved.')).toBeTruthy();
  click('Save');
  await saved();
  const want = draft();
  want.floors[0].rooms.push(
    { key: keyOf(0), name: 'Archive', kind: 'ROOM', polygon: outline(0, 8) as [number, number][] },
    { key: keyOf(1), name: 'Server room', kind: 'ROOM', polygon: outline(4, 8) as [number, number][] },
  );
  expect(theDraft()).toEqual(want);
});

it('a building file is never sent, and until Save the server is only asked what the page always asks', async () => {
  await chooseFile();
  setLandmarks();
  click('Add 2 rooms to the draft');
  await screen.findByRole('button', { name: /^Archive/ });
  const bodies = vi.mocked(fetch).mock.calls.flatMap(([, init]) => init?.body ?? []);
  expect(bodies.filter((body) => typeof body !== 'string' || body.includes('ISO-10303'))).toEqual([]);
  expect(sent.map(({ op }) => op).filter((op) => !['BuildingByToken', 'BuildingDraft', 'RuleRooms'].includes(op))).toEqual([]);
});

it('rooms of a building file do not go over a draft that someone else changed', async () => {
  await chooseFile();
  setLandmarks();
  someoneElse('Their store');
  click('Add 2 rooms to the draft');
  click('Save');
  expect(await screen.findByText('Someone else changed this plan')).toBeTruthy();
  expect(theDraft().floors[0].rooms.map(({ name }) => name)).toEqual(['Plant room', 'Their store']);
  expect(screen.getByRole('button', { name: /^Archive/ })).toBeTruthy();
});

it('an empty plan takes the rooms without landmarks and a picture, and the floor takes their height', async () => {
  const empty = draft();
  Object.assign(empty.floors[0], { rooms: [], backdrop: { pictureToken: 'no-picture', widthPx: 1, heightPx: 1, origin: [0, 0], metresPerPixel: 1, turnDegrees: 0 } });
  server.text = JSON.stringify(empty);
  await chooseFile();
  expect(screen.getByText('The ground floor becomes 2.7 m high, like its highest room.')).toBeTruthy();
  click('Add 3 rooms to the draft');
  click('Save');
  await saved();
  const { height, backdrop, rooms } = theDraft().floors[0];
  expect([height, backdrop.pictureToken, rooms.map(({ name }) => name)]).toEqual([2.7, 'no-picture', ['Archive', 'Server room', 'Over the store']]);
  expect(rooms[2].polygon[0]).toEqual([12, 0]);
  // Without a picture they can still be looked at and changed.
  expect(await screen.findByRole('button', { name: /^Archive/ })).toBeTruthy();
});

const bare = { rooms: [], backdrop: { pictureToken: 'no-picture', widthPx: 1, heightPx: 1, origin: [0, 0] as [number, number], metresPerPixel: 1, turnDegrees: 0 } };

it('another storey starts with landmarks of its own', async () => {
  server.text = JSON.stringify({ ...draft(), floors: [{ ...draft().floors[0], ...bare }] });
  await chooseFile('Street level');
  click('Set landmarks instead');
  type('Landmark 1, On the plan, metres to the right', '7');
  fireEvent.click(screen.getByRole('radio', { name: /^Upstairs/ }));
  click('Add 1 room to the draft');
  click('Save');
  await saved();
  expect(theDraft().floors[0].rooms[0].polygon[0]).toEqual([0, 0]);
});

it('while a new picture has no scale no building file can be chosen', async () => {
  show();
  await tab('Picture and scale');
  pick();
  await answer({ picture: cleaned });
  await waitFor(() => expect(button('Choose an IFC file').disabled).toBe(true));
  expect(screen.getAllByText('The new picture is not part of the plan yet. Set its scale to use it.')).toHaveLength(2);
});

it('a height that someone gave the empty floor stays', async () => {
  server.text = JSON.stringify({ ...draft(), floors: [{ ...draft().floors[0], ...bare }] });
  await chooseFile('Street level', () => type('Height (m)', '4.5'));
  expect(screen.queryByText(/^The ground floor becomes/)).toBeNull();
  click('Add 3 rooms to the draft');
  click('Save');
  await saved();
  expect(theDraft().floors[0].height).toBe(4.5);
});

it('the rooms of the floor above that show where the new ones go are all in the drawing', async () => {
  severalFloors = true;
  const [ground] = draft().floors;
  server.text = JSON.stringify({ ...draft(), schemaVersion: 2, floors: [{ ...ground, ...bare }, { ...ground, key: 'up', name: 'Up', short: '1', order: 1, z: 4, rooms: [{ key: 'long', name: 'Long', kind: 'ROOM', polygon: [[100, 0], [120, 0], [120, 5], [100, 5]] }], backdrop: { ...ground.backdrop, metresPerPixel: 0.2 } }] });
  await chooseFile();
  setLandmarks();
  expect(screen.getByRole('button', { name: 'Add 3 rooms to the draft' })).toBeTruthy();
  const plan = screen.getByRole('application', { name: 'On the plan' });
  const across = plan.querySelector('[data-under]')!.getAttribute('points')!.split(' ').map((point) => Number(point.split(',')[0]));
  expect(Math.min(...across)).toBeGreaterThanOrEqual(0);
  expect(Math.max(...across)).toBeLessThanOrEqual(720);
});

it('what was marked for a building file stays through a look at another tab, and stopping leaves the plan as it was', async () => {
  await chooseFile();
  setLandmarks();
  await tab('Rooms');
  await tab('Picture and scale');
  expect(await screen.findByRole('button', { name: 'Add 2 rooms to the draft' })).toBeTruthy();
  click('Stop import');
  expect(screen.getByRole('button', { name: 'Choose an IFC file' })).toBeTruthy();
  expect(screen.getByText('All changes are saved.')).toBeTruthy();
});

it.each([['large', /larger than 25 MB/], ['slow', /took too long/], ['unavailable', /did not load/], ['failed', /could not be read/]])('a building file that is %s says what to do', async (problem, says) => {
  ifc.answer = problem;
  show();
  await tab('Picture and scale');
  await screen.findByRole('button', { name: 'Choose an IFC file' });
  fireEvent.change(document.querySelector('input[accept=".ifc"]')!, { target: { files: [new File(['x'], 'house.ifc')] } });
  expect(await screen.findByText(says)).toBeTruthy();
});

/** The draft after a first import, with an Area on the archive, and the same file once more: another name, a room less and a room more. */
function importedBefore() {
  const before = draft();
  const area = { id: '3', token: 'plant-area' };
  before.floors[0].rooms.push({ key: keyOf(0), name: 'Archive', kind: 'ROOM', polygon: outline(0, 8) as [number, number][], area }, { key: keyOf(1), name: 'Server room', kind: 'ROOM', polygon: outline(4, 8) as [number, number][] });
  server.text = JSON.stringify(before);
  Object.assign(ifc.answer as object, { spaces: [space(5, 'Studio', { outline: outline(108, 8), height: 2.7 }), space(0, 'Records', { outline: outline(100, 8), height: 2.7 })] });
  return before;
}

it('a file that comes again changes and removes only what someone ticks, and the third time nothing is left to do', async () => {
  const want = importedBefore();
  await chooseFile();
  setLandmarks();
  expect(screen.getByRole('list', { name: '1 room comes in' }).textContent).toBe('Studio');
  click('Add 1 room to the draft');
  click('Save');
  await saved();
  want.floors[0].rooms.push({ key: keyOf(5), name: 'Studio', kind: 'ROOM', polygon: outline(8, 8) as [number, number][] });
  expect(theDraft()).toEqual(want);
  cleanup();

  await chooseFile();
  setLandmarks();
  expect(screen.getByText('No new rooms')).toBeTruthy();
  expect(button('Add 0 rooms to the draft').disabled).toBe(true);
  fireEvent.click(screen.getByRole('checkbox', { name: 'Take the name “Records”' }));
  fireEvent.click(screen.getByRole('checkbox', { name: 'Remove “Server room” from the plan' }));
  click('Take the changes into the draft');
  expect(await screen.findByText(/^The changes from the file are in the draft/)).toBeTruthy();
  click('Save');
  await waitFor(() => expect(theDraft().floors[0].rooms.map(({ name }) => name)).toEqual(['Plant room', 'Cold store', 'Records', 'Studio']));
  expect(theDraft().floors[0].rooms[2]).toEqual({ ...want.floors[0].rooms[2], name: 'Records' });
  cleanup();

  await chooseFile();
  setLandmarks();
  expect(screen.getByText(/^2 rooms are the same in the file/)).toBeTruthy();
  expect(screen.queryAllByRole('checkbox')).toEqual([]);
});

it('what was ticked is forgotten with other landmarks', async () => {
  importedBefore();
  await chooseFile();
  setLandmarks();
  fireEvent.click(screen.getByRole('checkbox', { name: 'Take the name “Records”' }));
  type('Landmark 2, On the plan, metres to the right', '18.5');
  expect(screen.getByRole('checkbox', { name: 'Take the name “Records”' }).getAttribute('aria-checked')).toBe('false');
});

it('after a conflict the file is compared with the plan of the other person', async () => {
  const theirs = importedBefore();
  show();
  await tab('Rooms');
  click(/^Archive/);
  type('Name of the room', 'Mine');
  cleanup();
  await chooseFile();
  setLandmarks();
  fireEvent.click(screen.getByRole('checkbox', { name: 'Take the name “Records”' }));
  theirs.floors[0].rooms[2].name = 'Records';
  server = { ...server, text: JSON.stringify(theirs), stamp: server.stamp + 1 };
  click('Save');
  await screen.findByText('Someone else changed this plan');
  click('Load their plan');
  await inDialog('Load their plan');
  expect(await screen.findByText(/^1 room is the same in the file/)).toBeTruthy();
  expect(screen.queryByRole('checkbox', { name: /^Take the name/ })).toBeNull();
});

it('a room half drawn on the own plan is gone with it when the plan of the other person is loaded', async () => {
  await rename('Freezer');
  someoneElse('Their store');
  click('Draw a room');
  fireEvent.keyDown(screen.getByTestId('canvas'), { key: 'Enter' });
  click('Save');
  await screen.findByText('Someone else changed this plan');
  click('Load their plan');
  await inDialog('Load their plan');
  expect(await screen.findByRole('button', { name: /^Their store/ })).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Draw a room' })).toBeTruthy();
});

it('ticked storeys become floors in one step, with the landmarks of the ground floor or their own, and are saved together', async () => {
  severalFloors = true;
  await chooseFile();
  const storeys = (ifc.answer as { storeys: { id: string | null }[] }).storeys;
  expect(screen.getByRole<HTMLButtonElement>('checkbox', { name: 'Upstairs' }).disabled).toBe(true);
  storeys[0].id = '1aaaaaaaaaaaaaaaaaaaa1';
  setLandmarks();
  fireEvent.click(screen.getByRole('checkbox', { name: 'Upstairs' }));
  expect(screen.getByText(/^This storey is laid by the landmarks of the ground floor/)).toBeTruthy();
  expect(screen.getByRole('list', { name: '1 room comes in' }).textContent).toBe('Attic');
  expect(screen.getByText('The new floor starts 3.2 m from the ground floor and is 2 m high.')).toBeTruthy();
  // Its own landmarks: until both are set nothing at all is taken, and the ground floor says why.
  click('Set its own landmarks');
  type('Landmark 1, On the plan, metres ahead', '');
  fireEvent.click(screen.getByRole('button', { name: 'Street level' }));
  expect(screen.getByText(/^“Upstairs” is not ready yet/)).toBeTruthy();
  expect(button('Add 2 rooms to the draft').disabled).toBe(true);
  fireEvent.click(screen.getByRole('button', { name: 'Upstairs' }));
  type('Landmark 1, On the plan, metres ahead', '1');
  type('Landmark 2, On the plan, metres ahead', '1');
  click('Add 3 rooms to the draft');
  expect(calls('SaveBuildingDraft')).toEqual([]);
  click('Save');
  await saved();
  expect(calls('SaveBuildingDraft')).toHaveLength(1);
  const { floors: [ground, up], schemaVersion } = theDraft();
  expect([schemaVersion, ground.rooms.map(({ name }) => name)]).toEqual([2, ['Plant room', 'Cold store', 'Archive', 'Server room']]);
  expect([up.name, up.order, up.z, up.height, up.rooms[0].polygon[0]]).toEqual(['Upstairs', 1, 3.2, 2, [0, 1]]);
});

it('where the server takes one floor only, no other storey is offered', async () => {
  await chooseFile();
  expect(screen.queryByText('Take other storeys too')).toBeNull();
});

it('rooms of one name that are gone are told apart by a number, on the plan too, and the one that is pointed at stands out', async () => {
  const before = draft();
  before.floors[0].rooms.push(...[0, 1].map((n) => ({ key: keyOf(n), name: 'Archive', kind: 'ROOM' as const, polygon: outline(n * 4, 8) as [number, number][] })));
  server.text = JSON.stringify(before);
  const answer = ifc.answer as { spaces: object[] };
  answer.spaces = [space(5, 'Studio', { outline: outline(108, 8), height: 2.7 })];
  await chooseFile();
  setLandmarks();
  const plan = screen.getByRole('application', { name: 'On the plan' });
  expect(within(plan).getByText('Archive (2)')).toBeTruthy();
  const second = screen.getByRole('checkbox', { name: 'Remove “Archive (2)” from the plan' });
  const looks = () => plan.innerHTML;
  const plain = looks();
  fireEvent.focus(second);
  const focused = looks();
  expect(focused).not.toBe(plain);
  fireEvent.blur(second);
  expect(looks()).toBe(plain);
  fireEvent.mouseEnter(second.closest('li')!);
  expect(looks()).toBe(focused);
  fireEvent.click(second);
  click('Take the changes into the draft');
  click('Save');
  await saved();
  expect(theDraft().floors[0].rooms.map(({ key }) => key)).toEqual(['plant', 'cold', keyOf(0), keyOf(5)]);
});

it('while a room of the file cannot be identified no room can be removed, and one line says so', async () => {
  importedBefore();
  (ifc.answer as { spaces: object[] }).spaces.push(space(1, 'Server room', { id: null, outline: outline(104, 8), height: 2.7 }));
  await chooseFile();
  setLandmarks();
  expect(screen.getByRole('list', { name: '1 room is no longer in the file' }).textContent).toBe('Server room');
  expect(screen.getByText(/^The file has rooms without a clear ID/)).toBeTruthy();
  expect(screen.queryByRole('checkbox', { name: /^Remove/ })).toBeNull();
});

it('a storey whose building is not clear is not compared, and the page says why', async () => {
  importedBefore();
  const answer = ifc.answer as { storeys: object[] };
  answer.storeys = answer.storeys.map((storey) => ({ ...storey, building: null }));
  await chooseFile();
  setLandmarks();
  expect(screen.getByText(/^The file does not say clearly which building this storey is in/)).toBeTruthy();
  expect(screen.queryAllByRole('checkbox')).toEqual([]);
});

it('the zero point of an empty plan does not depend on which storeys are ticked', async () => {
  severalFloors = true;
  server.text = JSON.stringify({ ...draft(), floors: [{ ...draft().floors[0], ...bare }] });
  const of = (n: number, name: string, elevation: number) => ({ ...storey(name, elevation), id: `1aaaaaaaaaaaaaaaaaaaa${n}` });
  ifc.answer = { schema: 'IFC4', storeys: [of(0, 'Street level', 100), of(1, 'A', 103), of(2, 'B', 106), of(3, 'C', 109)], spaces: [
    space(1, 'Room A', { storey: 1, outline: outline(0, 0), height: 2.5 }), space(2, 'Room B', { storey: 2, outline: outline(20, 0), height: 2.5 }), space(3, 'Room C', { storey: 3, outline: outline(20, 0), height: 2.5 }),
  ] };
  await chooseFile();
  for (const name of ['A', 'C', 'B']) fireEvent.click(screen.getByRole('checkbox', { name }));
  click('Set its own landmarks');
  fireEvent.click(screen.getByRole('checkbox', { name: 'A' }));
  click('Add 2 rooms to the draft');
  click('Save');
  await saved();
  expect(theDraft().floors.slice(1).map(({ name, rooms }) => [name, rooms[0].polygon[0]])).toEqual([['B', [20, 0]], ['C', [20, 0]]]);
});

it('a storey that is on several floors is not taken, and a plan over a limit names it', async () => {
  severalFloors = true;
  const [ground] = draft().floors;
  const up = (n: number, rooms: typeof ground.rooms = []) => ({ ...ground, key: `up${n}`, name: `Up ${n}`, short: String(n), order: n, z: n * 5, rooms });
  const first = (ifc.answer as { storeys: { id: string | null }[]; spaces: object[] });
  first.storeys[0].id = '1aaaaaaaaaaaaaaaaaaaa1';
  first.spaces.push(space(5, 'Loft', { storey: 0, outline: outline(104, 0), height: 2 }));
  const of = (n: number, x: number) => ({ key: keyOf(n), name: 'Attic', kind: 'ROOM' as const, polygon: outline(x, 0) as [number, number][] });
  server.text = JSON.stringify({ ...draft(), schemaVersion: 2, floors: [ground, up(1, [of(4, 0)]), up(2, [of(5, 4)])] });
  await chooseFile();
  expect(screen.getByRole<HTMLButtonElement>('checkbox', { name: 'Upstairs' }).disabled).toBe(true);
  expect(screen.getByText(/^The plan does not show clearly which floor this storey is/)).toBeTruthy();
  cleanup();
  server.text = JSON.stringify({ ...draft(), schemaVersion: 2, floors: [ground, ...Array.from({ length: 59 }, (_, i) => up(i + 1))] });
  await chooseFile();
  setLandmarks();
  fireEvent.click(screen.getByRole('checkbox', { name: 'Upstairs' }));
  expect(screen.getByText(/^A building can have 60 floors/)).toBeTruthy();
  expect(button('Add 4 rooms to the draft').disabled).toBe(true);
});
