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

import { stopTenantWork } from '@/auth/tenantSession';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { uploadPicture, thisSession } from '@/lib/api/buildings';
import { mayLeave } from '@/lib/leave-guard';
import BuildingEditorPage from './BuildingEditorPage';
import { CreateBuilding } from './CreateBuilding';
import { PictureImport } from './PictureImport';
import type { BuildingPlan } from '@/lib/api/buildings';
import type { WorkerAnswer } from './picture.worker';
import { draft, plan } from './fixtures.testutil';
import { keepWork, keptWork, type PlanDocument } from './plan-document';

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

const field = (name: string) => screen.getByRole<HTMLInputElement>('spinbutton', { name });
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
