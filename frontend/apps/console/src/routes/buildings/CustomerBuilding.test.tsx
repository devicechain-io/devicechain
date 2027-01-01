// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The building page of a member limited to some customers, over a faked service.
import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { setAuthTokenGetter } from '@devicechain/client';

const h = vi.hoisted(() => ({ claims: { username: 'ann', authorities: ['*'] as string[], scopeAnchors: [] as string[] } }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims, isAuthenticated: true }) }));

import type { BuildingView } from '@/lib/api/buildings';
import BuildingPage from './BuildingPage';
import { plan } from './fixtures.testutil';

type Answer = (variables: Record<string, any>) => unknown;
const refused = (message: string) => ({ errors: [{ message }] });
const box = (width: number, depth: number) => [[0, 0], [width, 0], [width, depth], [0, depth]].map(([x, y]) => ({ x, y }));
const room = (key: string, areaToken: string | null, device: string, position: { x: number; y: number; z: number } | null = { x: 1, y: 1, z: 1 }): BuildingView['floors'][number]['rooms'][number] =>
  ({ key, areaToken, outline: box(6, 4), devices: [{ token: device, position }] });
/** Two rooms on the first visible floor, one on the next. */
const view = (over: Partial<BuildingView> = {}): BuildingView => ({
  name: 'Juniper House', version: 'v-1', positionWithheld: false,
  floors: [{ number: 1, rooms: [room('k-1', 'lab', 'pump-1'), room('k-2', 'store', 'temp-1')] }, { number: 2, rooms: [room('k-3', 'office', 'fan-9')] }],
  ...over,
});
const withheld = () => view({ positionWithheld: true, floors: view().floors.map((floor) => ({ ...floor, rooms: floor.rooms.map((r) => ({ ...r, devices: r.devices.map((d) => ({ ...d, position: null })) })) })) });

let on: Record<string, Answer>;
let sent: string[];

beforeEach(() => {
  h.claims = { username: 'ann', authorities: ['device:read', 'device:write', 'state:read', 'alarm:read', 'location:installed:read'], scopeAnchors: ['customer:west'] };
  sent = [];
  on = {
    BuildingView: () => ({ buildingView: view() }),
    AreaByToken: ({ tokens }) => ({ areasByToken: tokens.map((token: string) => ({ token, name: { lab: 'Laboratory', store: 'Cold store', office: 'Office' }[token] })) }),
    DeviceNames: ({ tokens }) => ({ devicesByToken: tokens.map((token: string) => ({ token, name: { 'pump-1': 'Pump 1', 'temp-1': 'Thermometer', 'fan-9': 'Fan 9' }[token] })) }),
    LatestMeasurements: () => ({ latestMeasurements: [{ name: 'level', value: 72, textValue: null, occurredTime: '2026-12-29T08:05:00Z' }] }),
    Alarms: () => ({ alarms: { results: [], pagination: { pageStart: 0, pageEnd: 0, totalRecords: 0 } } }),
  };
  setAuthTokenGetter(async () => 'ann');
  vi.stubGlobal('fetch', vi.fn(async (_url: string, init: RequestInit) => {
    const { query, variables } = JSON.parse(init.body as string) as { query: string; variables: Record<string, unknown> };
    const op = /(?:query|mutation) (\w+)/.exec(query)![1];
    sent.push(op);
    const answer = (await on[op](variables)) as object;
    return Response.json('errors' in answer ? answer : { data: answer });
  }));
});
afterEach(() => { cleanup(); setAuthTokenGetter(null); vi.unstubAllGlobals(); vi.useRealTimers(); });

const page = () => <MemoryRouter initialEntries={['/buildings/hq']}><Routes><Route path="/buildings/:token" element={<BuildingPage />} /></Routes></MemoryRouter>;
const list = async () => within((await screen.findByRole('heading', { name: 'Rooms and devices' })).closest('section')!);
const drawings = () => [...document.querySelectorAll<HTMLElement>('[data-room-drawing]')];
const pins = () => [...document.querySelectorAll<HTMLElement>('[data-pin]')].map((mark) => mark.dataset.pin);
const everyMinute = () => vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
const aMinuteLater = () => act(async () => { await vi.advanceTimersByTimeAsync(60_000); });

it('asks only for what a member limited to some customers may read', async () => {
  render(page());
  await waitFor(() => expect(pins()).toEqual(['pump-1', 'temp-1']));
  await waitFor(() => expect(sent).toContain('LatestMeasurements'));
  expect([...new Set(sent)].sort()).toEqual(['Alarms', 'AreaByToken', 'BuildingView', 'DeviceNames', 'LatestMeasurements']);
});

it('asks for names in lots the server takes, and keeps those of the others when one fails', async () => {
  const lots: number[] = [];
  const rooms = Array.from({ length: 1001 }, (_, i) => room(`k-${i}`, `a-${String(i).padStart(4, '0')}`, `d-${String(i).padStart(4, '0')}`));
  on.BuildingView = () => ({ buildingView: view({ floors: [{ number: 1, rooms }] }) });
  on.AreaByToken = ({ tokens }) => { lots.push(tokens.length); return tokens.length > 1 ? refused('busy') : { areasByToken: [{ token: tokens[0], name: 'Last room' }] }; };
  on.DeviceNames = ({ tokens }) => { lots.push(tokens.length); return { devicesByToken: [] }; };
  render(page());
  expect((await screen.findAllByText('Last room', {}, { timeout: 15_000 })).length).toBeGreaterThan(0);
  await waitFor(() => expect([...lots].sort()).toEqual([1, 1, 1000, 1000]));
}, 30_000);

it('offers nothing to change, no history, no picture and no 3D view', async () => {
  render(page());
  await list();
  expect(screen.queryByRole('link', { name: 'Edit' })).toBeNull();
  expect(screen.getAllByRole('radiogroup').map((group) => group.getAttribute('aria-label'))).toEqual(['Floors']);
  expect(screen.queryByText(/Version|Floor picture|Stacked floors|3D|Publish|draft/i)).toBeNull();
});

it('draws every room by itself, in a drawing that fits that room alone', async () => {
  render(page());
  await list();
  expect(drawings().map((part) => part.getAttribute('aria-label'))).toEqual(['Laboratory', 'Cold store']);
  expect(screen.getAllByTestId('plan')).toHaveLength(2);
  const shapes = screen.getAllByTestId('plan').map((drawing) => [...drawing.querySelectorAll('polygon')].map((shape) => shape.getAttribute('points')));
  expect(shapes.map((of) => of.length)).toEqual([1, 1]);
  // Rooms of one shape look the same: nothing tells which is left of the other, or how far.
  expect(shapes[0]).toEqual(shapes[1]);
  expect(screen.getByText(/Their order says nothing/)).toBeTruthy();
});

it('floors have numbers only, and a device in the list brings its floor and its drawing', async () => {
  render(page());
  const rows = await list();
  const floors = screen.getAllByRole('radio');
  expect(floors.map((radio) => [radio.textContent, radio.getAttribute('aria-checked')])).toEqual([['Floor 1', 'true'], ['Floor 2', 'false']]);
  const row = await rows.findByRole('button', { name: /^Fan 9/ });
  row.focus();
  expect(document.activeElement).toBe(row);
  fireEvent.click(row);
  expect(pins()).toEqual(['fan-9']);
  expect(document.querySelector('[data-pin="fan-9"]')!.getAttribute('aria-pressed')).toBe('true');
  expect(screen.getByTestId('chosen-device').textContent).toContain('Office, Floor 2');
});

it('numbers a room whose area cannot be read, and rooms that share an area', async () => {
  on.AreaByToken = () => ({ areasByToken: [{ token: 'lab', name: 'Laboratory' }] });
  on.BuildingView = () => ({ buildingView: view({ floors: [{ number: 1, rooms: [room('k-1', 'lab', 'a'), room('k-2', 'lab', 'b'), room('k-3', 'gone', 'c')] }] }) });
  render(page());
  await list();
  expect(drawings().map((part) => part.getAttribute('aria-label'))).toEqual(['Laboratory (1)', 'Laboratory (2)', 'Room 3']);
  expect(document.body.textContent).not.toMatch(/k-\d|gone/);
});

it('a withheld device is in the list, says why, and has no marker anywhere', async () => {
  on.BuildingView = () => ({ buildingView: withheld() });
  render(page());
  const rows = await list();
  expect(await rows.findByRole('button', { name: /^Pump 1/ })).toBeTruthy();
  expect(screen.getAllByText(/not where it stands/)).toHaveLength(1);
  expect(document.querySelectorAll('polygon')).toHaveLength(2);
  expect(pins()).toEqual([]);
});

it('says the same for every building it gets nothing about', async () => {
  on.BuildingView = () => ({ buildingView: null });
  render(page());
  expect(await screen.findByText('This building is not available.')).toBeTruthy();
  expect(sent).toEqual(['BuildingView']);
});

it('says so on an older server', async () => {
  on.BuildingView = () => refused('Cannot query field "buildingView" on type "Query".');
  render(page());
  expect(await screen.findByText(/available after the upgrade finishes/)).toBeTruthy();
});

it.each([
  ['answers nothing', () => ({ buildingView: null }), /not available/],
  ['fails', () => refused('internal: pq broke'), /could not be read/],
])('the old rooms are gone when a refresh %s, and stay gone while it is asked again', async (_name, answer, says) => {
  everyMinute();
  render(page());
  await list();
  on.BuildingView = answer;
  await aMinuteLater();
  expect(await screen.findByText(says)).toBeTruthy();
  const nothingLeft = () => {
    expect(document.querySelectorAll('polygon, [data-pin]')).toHaveLength(0);
    expect(document.body.textContent).not.toMatch(/Juniper House|Laboratory|Pump 1|pq broke/);
  };
  nothingLeft();
  on.BuildingView = () => new Promise(() => {});
  await aMinuteLater();
  nothingLeft();
});

it('a room that is no longer visible goes with the next refresh', async () => {
  everyMinute();
  render(page());
  const rows = await list();
  fireEvent.click(await rows.findByRole('button', { name: /^Pump 1/ }));
  on.BuildingView = () => ({ buildingView: view({ floors: [{ number: 1, rooms: [room('k-2', 'store', 'temp-1')] }] }) });
  await aMinuteLater();
  await waitFor(() => expect(drawings().map((part) => part.getAttribute('aria-label'))).toEqual(['Cold store']));
  expect(document.body.textContent).not.toMatch(/Laboratory|Pump 1/);
});

it.each([
  ['another customer', { scopeAnchors: ['customer:east'] }],
  ['fewer rights', { authorities: ['device:read'] }],
])('the old rooms are gone at once when the member gets %s', async (_name, change) => {
  const { rerender } = render(page());
  await list();
  on.BuildingView = () => new Promise(() => {});
  h.claims = { ...h.claims, ...change };
  rerender(page());
  expect(document.querySelectorAll('polygon')).toHaveLength(0);
  expect(document.body.textContent).not.toMatch(/Juniper House|Laboratory|Pump 1/);
});

it('a plan read without a limit is gone at once when the member is limited to a customer', async () => {
  h.claims = { ...h.claims, authorities: ['*'], scopeAnchors: [] };
  on.BuildingByToken = () => ({ buildingsByToken: [plan().building] });
  on.PublishedBuilding = () => ({ publishedBuilding: plan() });
  on.DeviceMetricVocabulary = () => ({ deviceMetricVocabulary: null });
  const { rerender } = render(page());
  expect((await screen.findAllByText('Plant room')).length).toBeGreaterThan(0);
  on.BuildingView = () => new Promise(() => {});
  h.claims = { ...h.claims, scopeAnchors: ['customer:west'] };
  rerender(page());
  expect(screen.queryByText('Plant room')).toBeNull();
  expect(screen.queryByRole('link', { name: 'Edit' })).toBeNull();
});
