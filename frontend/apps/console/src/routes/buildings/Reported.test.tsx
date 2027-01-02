// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Devices by the position they report, on the building pages over a faked service.
import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { setAuthTokenGetter } from '@devicechain/client';

const h = vi.hoisted(() => ({ claims: { username: 'ann', authorities: ['*'] as string[], scopeAnchors: [] as string[] } }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims, isAuthenticated: true }) }));

import BuildingPage from './BuildingPage';
import { towerPlan } from './fixtures.testutil';

type Row = Record<string, unknown>;
let on: Record<string, (variables: Record<string, any>) => object>;
let sent: string[];
let rows: Row[];
let lots: string[][];
let devices: { token: string; name: string | null }[];
let total: number;
const ago = (seconds: number) => new Date(Date.now() - seconds * 1000).toISOString();
const placed = (token: string, room: string, seconds = 60, more: Row = {}): Row => ({ token, version: '3', status: 'PLACED', room, position: { x: 1, y: 2 }, accuracy: 0.5, fixTime: ago(seconds), ...more });
const unplaced = (token: string, status: string, fixTime: string | null = ago(60)): Row => ({ token, version: '3', status, room: null, position: null, accuracy: null, fixTime });
const broken = { errors: [{ message: 'reported positions are unavailable' }] };

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: new Date('2026-12-30T10:00:00Z'), toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] });
  h.claims = { username: 'ann', authorities: ['*'], scopeAnchors: [] };
  sent = []; lots = [];
  devices = [{ token: 'cart-1', name: 'Cart 1' }, { token: 'cart-2', name: 'Cart 2' }];
  total = 2;
  rows = [placed('cart-1', 'cold')];
  const { building } = towerPlan();
  on = {
    BuildingByToken: () => ({ buildingsByToken: [building] }),
    PublishedBuilding: () => ({ publishedBuilding: towerPlan() }),
    LatestMeasurements: () => ({ latestMeasurements: [] }),
    DeviceMetricVocabulary: () => ({ deviceMetricVocabulary: null }),
    DeviceNames: ({ tokens }) => ({ devicesByToken: tokens.map((token: string) => ({ token, name: null })) }),
    AreaByToken: ({ tokens }) => ({ areasByToken: tokens.map((token: string) => ({ token, name: 'Laboratory' })) }),
    Alarms: () => ({ alarms: { results: [], pagination: { totalRecords: 0 } } }),
    BuildingView: () => ({ buildingView: { name: 'Juniper House', version: 'v-1', positionWithheld: false, floors: [{ number: 1, rooms: [{ key: 'k-1', areaToken: 'lab', outline: [[0, 0], [6, 0], [6, 4], [0, 4]].map(([x, y]) => ({ x, y })), devices: [] }] }] } }),
    DevicesToLocate: () => ({ devices: { results: devices, pagination: { totalRecords: total } } }),
    BuildingReportedPositions: ({ deviceTokens }) => { lots.push(deviceTokens); return { buildingReportedPositions: rows.filter(({ token }) => deviceTokens.includes(token)) }; },
  };
  setAuthTokenGetter(async () => 'ann');
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    if (url.includes('/pictures/')) return new Response(null, { status: 503 });
    const { query, variables } = JSON.parse(init.body as string);
    const op = /(?:query|mutation) (\w+)/.exec(query)![1];
    sent.push(op);
    const answer = await on[op](variables);
    return Response.json('errors' in answer ? answer : { data: answer });
  }));
});
afterEach(() => { cleanup(); setAuthTokenGetter(null); vi.unstubAllGlobals(); vi.useRealTimers(); });

const show = () => render(<MemoryRouter initialEntries={['/buildings/hq']}><Routes><Route path="/buildings/:token" element={<BuildingPage />} /></Routes></MemoryRouter>);
const panel = async () => (await screen.findByRole('heading', { name: 'Reported positions' })).closest('section')!;
const mark = (token: string) => document.querySelector<HTMLElement>(`[data-reported="${token}"]`);
const circle = (token: string) => document.querySelector(`[data-accuracy="${token}"]`);
const wait = (seconds: number) => act(async () => { await vi.advanceTimersByTimeAsync(seconds * 1000); });
const floor = (name: RegExp) => fireEvent.click(screen.getByRole('radio', { name }));

it('a device is drawn in the room the server names, with its age, and the list says the same', async () => {
  show();
  const list = await panel();
  await waitFor(() => expect(mark('cart-1')).toBeTruthy());
  expect(mark('cart-1')!.textContent).toBe('1');
  expect(circle('cart-1')).toBeTruthy();
  expect(list.querySelector('[data-accuracy]')).toBeNull();
  expect(document.querySelector('[data-label="seen cart-1"]')!.textContent).toBe('Cart 1 · 1 min. ago');
  const row = within(list).getByRole('listitem');
  expect(row.textContent).toMatch(/^1Cart 1Cold store, Ground floorReported 1 min\. ago · .*2026.* · within 0\.5 m$/);
  expect(within(row).getByRole('link').getAttribute('href')).toBe('/devices/cart-1');
});

it('missing accuracy leaves the numbered position and time without a circle or a distance', async () => {
  rows = [placed('cart-1', 'cold', 60, { accuracy: null }), placed('cart-2', 'plant')];
  show();
  const list = await panel();
  await waitFor(() => expect(circle('cart-2')).toBeTruthy());
  expect(circle('cart-1')).toBeNull();
  expect(mark('cart-1')!.textContent).toBe('1');
  const row = within(list).getByRole('link', { name: 'Cart 1' }).closest('li')!;
  expect(row.textContent).toContain('Reported 1 min. ago');
  expect(row.textContent).not.toContain('within');
  expect(within(list).getByRole('link', { name: 'Cart 2' }).closest('li')!.textContent).toContain('within 0.5 m');
});

it.each(['STALE', 'INVALID_FIX', 'UNKNOWN', 'ROOM_UNKNOWN', 'FLOOR_UNKNOWN', 'OUTSIDE', 'NO_FIX'])(
  'a %s fix cannot supply a circle even if its coordinates and accuracy are present',
  async (status) => {
    rows = [placed('cart-1', 'cold', 60, { status }), placed('cart-2', 'cold')];
    show();
    await waitFor(() => expect(circle('cart-2')).toBeTruthy());
    expect(circle('cart-1')).toBeNull();
    expect(mark('cart-1')).toBeNull();
  },
);

it.each([
  { fixTime: null },
  { fixTime: 'unreadable' },
  { position: null },
  { room: 'retired' },
])('an incomplete placement (%j) supplies no accuracy circle', async (missing) => {
  rows = [placed('cart-1', 'cold', 60, missing), placed('cart-2', 'cold')];
  show();
  await waitFor(() => expect(circle('cart-2')).toBeTruthy());
  expect(circle('cart-1')).toBeNull();
  expect(mark('cart-1')).toBeNull();
});

it('only the fix for the displayed plan version gets an accuracy circle', async () => {
  // All three versions use the same room key and the same coordinates.
  devices.push({ token: 'cart-3', name: 'Cart 3' });
  total = devices.length;
  rows = [
    placed('cart-1', 'cold', 60, { version: '2' }),
    placed('cart-2', 'cold', 60, { version: '3' }),
    placed('cart-3', 'cold', 60, { version: '4' }),
  ];
  show();
  const list = await panel();
  await waitFor(() => expect(circle('cart-2')).toBeTruthy());
  expect(circle('cart-1')).toBeNull();
  expect(circle('cart-3')).toBeNull();
  expect(within(list).getByRole('region', { name: 'No room named' }).textContent).toMatch(/Cart 1.*Cart 3/);
});

it('a long name is cut on the plan, never the age', async () => {
  devices = [{ token: 'cart-1', name: 'Pallet truck of the night shift' }];
  show();
  await waitFor(() => expect(document.querySelector('[data-label="seen cart-1"]')?.textContent).toBe('Pallet truck of the night shift · 1 min. ago'));
  const kept = document.querySelector('[data-label="seen cart-1"] [data-kept]')!;
  expect(kept.textContent).toBe(' · 1 min. ago');
  expect(kept.closest('.truncate')).toBeNull();
});

it('the point is measured from the corner of the room', async () => {
  // Pump 1 stands at 2, 6. The plant room begins at 0, 0 and the cold store at 10, 0.
  rows = [placed('cart-1', 'plant', 60, { position: { x: 2, y: 6 } }), placed('cart-2', 'cold', 60, { position: { x: 4, y: 2 } })];
  show();
  await waitFor(() => expect(mark('cart-2')).toBeTruthy());
  const spot = (of: Element | null) => { const { left, top } = (of as HTMLElement).style; return [left, top]; };
  expect(spot(mark('cart-1'))).toEqual(spot(document.querySelector('[data-pin="pump-1"]')));
  expect(spot(mark('cart-2'))).toEqual(spot(document.querySelector('[data-pin="temp-1"]')));
  for (const token of ['cart-1', 'cart-2']) {
    const edge = circle(token)!.querySelector('circle')!;
    expect(Number(edge.getAttribute('cx'))).toBeCloseTo(parseFloat(mark(token)!.style.left));
    expect(Number(edge.getAttribute('cy'))).toBeCloseTo(parseFloat(mark(token)!.style.top));
  }
});

it('a fresh answer without accuracy removes the previous circle and its distance together', async () => {
  show();
  const list = await panel();
  await waitFor(() => expect(circle('cart-1')).toBeTruthy());
  expect(list.textContent).toContain('within 0.5 m');

  rows = [placed('cart-1', 'cold', 1, { accuracy: null, position: { x: 2, y: 3 } })];
  await wait(60);
  await waitFor(() => expect(circle('cart-1')).toBeNull());
  expect(mark('cart-1')).toBeTruthy();
  expect(list.textContent).not.toContain('within');

  rows = [placed('cart-1', 'cold', 1, { accuracy: 0.25 })];
  await wait(60);
  await waitFor(() => expect(circle('cart-1')).toBeTruthy());
  expect(list.textContent).toContain('within 0.25 m');
});

it('a reported and a placed device are never announced or drawn alike', async () => {
  rows = [placed('temp-1', 'cold')];
  show();
  await waitFor(() => expect(mark('temp-1')).toBeTruthy());
  const pin = document.querySelector('[data-pin="temp-1"]')!;
  expect(mark('temp-1')!.getAttribute('aria-label')).toBe('1: Cold store temperature, reported position, Cold store, 1 min. ago');
  expect(pin.getAttribute('aria-label')).not.toMatch(/reported position/);
  expect(mark('temp-1')!.closest('[role=group]')!.getAttribute('aria-label')).toBe('Devices by reported position');
  expect(pin.closest('[role=group]')!.getAttribute('aria-label')).toBe('Devices on the plan');
  expect(mark('temp-1')!.querySelector('[data-state-mark]')).toBeNull();
  expect(mark('temp-1')!.querySelector('[data-reported-mark]')).toBeTruthy();
});

it('a position that gets older than five minutes is called old, also before the next read', async () => {
  rows = [placed('cart-1', 'cold', 290)];
  show();
  await waitFor(() => expect(mark('cart-1')?.getAttribute('aria-label')).toBe('1: Cart 1, reported position, Cold store, 4 min. ago'));
  const reads = lots.length;
  expect(circle('cart-1')).toBeTruthy();
  await wait(15);
  expect(lots).toHaveLength(reads);
  expect(circle('cart-1')).toBeNull();
  expect(mark('cart-1')!.getAttribute('aria-label')).toBe('1: Cart 1, old reported position, Cold store, 5 min. ago');
  expect(mark('cart-1')!.querySelector('[data-reported-mark]')).toMatchObject({ dataset: { reportedMark: 'old' } });
  expect(document.querySelector('[data-label="seen cart-1"]')!.textContent).toContain('old, 5 min. ago');
  expect((await panel()).textContent).toMatch(/Old position, reported 5 min\. ago .*within 0\.5 m/);
});

it('a retained fix loses its circle on expiry while the refresh is failing, then gets a new radius', async () => {
  rows = [placed('cart-1', 'cold', 230)];
  show();
  await waitFor(() => expect(circle('cart-1')).toBeTruthy());
  const radius = Number(circle('cart-1')!.querySelector('circle')!.getAttribute('r'));
  const answer = on.BuildingReportedPositions;
  on.BuildingReportedPositions = () => broken;
  await wait(60);
  await screen.findByText(/You see the last ones that were read/);
  expect(circle('cart-1')).toBeTruthy();
  await wait(11);
  expect(circle('cart-1')).toBeNull();
  expect(mark('cart-1')).toBeTruthy();
  rows = [placed('cart-1', 'cold', 1, { accuracy: 0.75 })];
  on.BuildingReportedPositions = answer;
  await wait(49);
  await waitFor(() => expect(circle('cart-1')).toBeTruthy());
  expect(Number(circle('cart-1')!.querySelector('circle')!.getAttribute('r'))).toBeCloseTo(1.5 * radius);
});

it('what the server cannot place is on no floor, and the list says why', async () => {
  devices = ['STALE', 'FLOOR_UNKNOWN', 'ROOM_UNKNOWN', 'OUTSIDE', 'UNKNOWN', 'INVALID_FIX', 'NO_FIX'].map((status) => ({ token: status, name: `Tag ${status}` }));
  rows = devices.map(({ token }) => unplaced(token, token, token === 'NO_FIX' ? null : ago(600)));
  show();
  const list = await panel();
  for (const [name, status, why] of [
    ['Position too old', 'STALE', 'more than 5 minutes ago'], ['Floor not known', 'FLOOR_UNKNOWN', 'must report its height and a vertical accuracy'], ['Room not known', 'ROOM_UNKNOWN', 'next to a wall'],
    ['Outside every room', 'OUTSIDE', 'in none of its rooms'], ['No room named', 'UNKNOWN', 'with certainty'], ['Position not usable', 'INVALID_FIX', 'in the future'],
  ]) {
    const group = within(list).getByRole('region', { name });
    expect(group.textContent).toContain(why);
    expect(within(group).getAllByRole('listitem').map((row) => row.textContent)).toEqual([expect.stringMatching(new RegExp(`^Tag ${status} ${status === 'INVALID_FIX' ? '12/30/2026' : 'Reported 10 min\\. ago'}`))]);
  }
  expect(within(list).getByText('1 device has not reported a position.')).toBeTruthy();
  for (const name of [/Ground floor/, /First floor/, /Basement/]) {
    floor(name);
    expect(document.querySelectorAll('[data-reported]')).toHaveLength(0);
  }
});

it('a device is drawn only on the floor it is on', async () => {
  rows = [placed('cart-1', 'office')];
  show();
  expect((await panel()).textContent).toContain('Office, First floor');
  expect(mark('cart-1')).toBeNull();
  expect(circle('cart-1')).toBeNull();
  floor(/First floor/);
  expect(mark('cart-1')).toBeTruthy();
  expect(circle('cart-1')).toBeTruthy();
  floor(/Ground floor/);
  expect(circle('cart-1')).toBeNull();
});

it('a room the plan shown does not have is not made up', async () => {
  rows = [placed('cart-1', 'new-room')];
  show();
  expect(within(await panel()).getByRole('region', { name: 'No room named' }).textContent).toContain('Cart 1');
  expect(document.querySelectorAll('[data-reported]')).toHaveLength(0);
});

it('a position of another version is on no floor, also when the plan changed under the last answer', async () => {
  const published = (version: number, up: string, ground: string) => {
    const tower = towerPlan();
    tower.building = { ...tower.building, publishedVersion: version };
    // The same room is upstairs in one version and on the ground floor in the other.
    tower.floors[0].rooms[0].key = up;
    tower.floors[1].rooms[1].key = ground;
    return () => ({ publishedBuilding: tower });
  };
  const shown = () => ['Ground floor', 'First floor'].filter((name) => {
    floor(new RegExp(name));
    expect(!!circle('cart-1')).toBe(!!mark('cart-1'));
    return mark('cart-1');
  });
  on.PublishedBuilding = published(3, 'cart-room', 'cold');
  rows = [placed('cart-1', 'cart-room')];
  show();
  await panel();
  await waitFor(() => expect(shown()).toEqual(['First floor']));
  // The plan is read first, and its positions take their time.
  on.PublishedBuilding = published(4, 'office', 'cart-room');
  let release = (_: object) => {};
  const { BuildingReportedPositions: answer } = on;
  on.BuildingReportedPositions = () => new Promise<object>((resolve) => { release = resolve; });
  await wait(60);
  await screen.findByText('Version 4');
  expect(circle('cart-1')).toBeNull();
  expect(shown()).toEqual([]);
  rows = [placed('cart-1', 'cart-room', 60, { version: '4' })];
  on.BuildingReportedPositions = answer;
  await act(async () => release(answer({ deviceTokens: ['cart-1'] })));
  await waitFor(() => expect(shown()).toEqual(['Ground floor']));
  // Positions that are ahead of the plan wait for it.
  rows = [placed('cart-1', 'cart-room', 60, { version: '5' })];
  await wait(60);
  await waitFor(() => expect(shown()).toEqual([]));
  expect(circle('cart-1')).toBeNull();
});

it('one failed refresh keeps the last picture and says so, and the ages go on', async () => {
  show();
  await waitFor(() => expect(mark('cart-1')).toBeTruthy());
  const { BuildingReportedPositions: good } = on;
  on.BuildingReportedPositions = () => broken;
  await wait(60);
  expect(await screen.findByText(/You see the last ones that were read/)).toBeTruthy();
  expect(mark('cart-1')!.getAttribute('aria-label')).toContain('2 min. ago');
  expect(document.querySelectorAll('[data-pin]')).toHaveLength(2);
  on.BuildingReportedPositions = good;
  await wait(60);
  await waitFor(() => expect(screen.queryByText(/You see the last ones/)).toBeNull());
});

it('asks for a hundred at a time, the devices of the plan first, and says how many were left out', async () => {
  devices = Array.from({ length: 500 }, (_, i) => ({ token: `d-${i}`, name: null }));
  total = 620;
  rows = [placed('d-150', 'cold')];
  show();
  await waitFor(() => expect(mark('d-150')).toBeTruthy());
  expect(lots.slice(0, 5).map((lot) => lot.length)).toEqual([100, 100, 100, 100, 100]);
  expect(lots.flat()).toEqual(expect.arrayContaining(['pump-1', 'temp-1', 'tag-12']));
  expect(screen.getByText('Looked up for 500 of 620 devices. The others are left out here.')).toBeTruthy();
});

it('the 101st device is asked for too, and nothing is said to be left out', async () => {
  devices = Array.from({ length: 101 }, (_, i) => ({ token: `d-${i}`, name: null }));
  total = 101;
  rows = [placed('d-100', 'cold')];
  show();
  await waitFor(() => expect(mark('d-100')).toBeTruthy());
  expect(screen.queryByText(/left out here/)).toBeNull();
});

it.each([
  ['is switched off', () => ({ buildingReportedPositions: null })],
  ['is not served yet', () => ({ errors: [{ message: 'Cannot query field "buildingReportedPositions" on type "Query".' }] })],
  ['is not allowed', () => ({ errors: [{ message: 'forbidden', extensions: { code: 'FORBIDDEN' } }] })],
])('nothing of it shows, and no error, where it %s', async (_name, answer) => {
  on.BuildingReportedPositions = answer;
  show();
  await waitFor(() => expect(sent).toContain('BuildingReportedPositions'));
  await wait(1);
  expect(document.querySelectorAll('[data-pin]')).toHaveLength(2);
  expect(screen.queryByText(/reported position/i)).toBeNull();
  expect(document.querySelector('[data-accuracy]')).toBeNull();
});

it('without the right to read positions it is not even asked for', async () => {
  h.claims.authorities = ['device:read', 'location:installed:read'];
  show();
  await waitFor(() => expect(document.querySelectorAll('[data-pin]')).toHaveLength(2));
  await wait(1);
  expect(sent).not.toContain('DevicesToLocate');
  expect(document.querySelector('[data-accuracy]')).toBeNull();
});

it('a failed scoped read removes the last circle even while its position is fresh', async () => {
  h.claims = { username: 'ann', authorities: ['device:read', 'location:read'], scopeAnchors: ['customer:west'] };
  rows = [placed('cart-1', 'k-1', 60, { version: 'v-1' })];
  show();
  await waitFor(() => expect(circle('cart-1')).toBeTruthy());
  on.BuildingReportedPositions = () => broken;
  await wait(60);
  await screen.findByText('Reported positions could not be read.');
  expect(circle('cart-1')).toBeNull();
  expect(mark('cart-1')).toBeNull();
});

it('a member limited to some customers sees what the server returns, without a word on anything hidden', async () => {
  h.claims = { username: 'ann', authorities: ['device:read', 'location:read'], scopeAnchors: ['customer:west'] };
  rows = [placed('cart-1', 'k-1', 60, { version: 'v-1' }), unplaced('cart-2', 'UNKNOWN')];
  show();
  const list = await panel();
  expect(mark('cart-1')!.getAttribute('aria-label')).toBe('1: Cart 1, reported position, Laboratory, 1 min. ago');
  expect(circle('cart-1')).toBeTruthy();
  expect(within(list).getByRole('region', { name: 'No room named' }).textContent).toMatch(/^No room namedThe position cannot be matched to a room with certainty\.Cart 2/);
  expect(list.textContent).not.toMatch(/hidden|you (can|may|cannot)|other (room|floor)|allowed/i);
  // Another version of the rooms they see: what was read for the old one is not drawn in it.
  rows = [placed('cart-1', 'k-1', 60, { version: 'v-2' })];
  await wait(60);
  await waitFor(() => expect(mark('cart-1')).toBeNull());
  expect(circle('cart-1')).toBeNull();
  // Their access may be what changed: nothing read under the old one stays.
  on.BuildingReportedPositions = () => broken;
  await wait(60);
  expect(await screen.findByText('Reported positions could not be read.')).toBeTruthy();
  expect(mark('cart-1')).toBeNull();
});
