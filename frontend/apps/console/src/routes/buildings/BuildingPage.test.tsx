// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The building pages over a faked service, with the real client and API modules under them.
import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, onTestFinished, vi } from 'vitest';
import { setAuthTokenGetter } from '@devicechain/client';

const h = vi.hoisted(() => ({ claims: { username: 'ann', authorities: ['*'] as string[], scopeAnchors: [] as string[] } }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims, isAuthenticated: true }) }));

import { stopTenantWork } from '@/auth/tenantSession';
import type { BuildingPlan } from '@/lib/api/buildings';
import BuildingPage from './BuildingPage';
import BuildingsPage from './BuildingsPage';
import { plan, towerPlan, withheldPlan } from './fixtures.testutil';

type Answer = (variables: Record<string, any>) => unknown;
const refused = (code: string) => ({ errors: [{ message: `refused: ${code}`, extensions: { code } }] });
const pages = (results: unknown[]) => ({ results, pagination: { pageStart: 1, pageEnd: results.length, totalRecords: results.length } });
const alarm = (originatorToken: string, severity: string) => ({
  id: originatorToken, token: `${originatorToken}-${severity}`, originatorType: 'device', originatorId: '1', originatorToken, alarmKey: 'too-warm', metricKey: 'temperature',
  state: 'ACTIVE', acknowledged: false, severity, raisedTime: '2026-12-29T08:00:00Z', clearedTime: null, acknowledgedTime: null, acknowledgedBy: null, lastValue: 9.6,
});
const reading = (name: string, value: number) => ({ id: name, name, value, textValue: null, occurredTime: '2026-12-29T08:05:00Z' });

let on: Record<string, Answer>;
let sent: string[];
let pictures: string[];
let pictureAnswer: () => Promise<Response>;
const png = () => Promise.resolve(new Response(new Blob(['png'], { type: 'image/png' }), { headers: { 'Content-Type': 'image/png' } }));
const live = (of: BuildingPlan) => {
  on.BuildingByToken = () => ({ buildingsByToken: [of.building] });
  on.PublishedBuilding = () => ({ publishedBuilding: of });
};

beforeEach(() => {
  h.claims = { username: 'ann', authorities: ['*'], scopeAnchors: [] };
  sent = []; pictures = []; pictureAnswer = png;
  on = {
    Buildings: () => ({ buildings: pages([plan().building, { ...plan().building, token: 'annex', name: 'Annex', publishedVersion: null }]) }),
    LatestMeasurements: ({ deviceToken }) => ({ latestMeasurements: deviceToken === 'temp-1' ? [reading('temperature', 9.6)] : deviceToken === 'pump-1' ? [reading('flow', 3), reading('speed', 1450)] : [] }),
    DeviceMetricVocabulary: () => ({ deviceMetricVocabulary: { metrics: [{ metricKey: 'speed', dataType: 'DOUBLE', unit: 'rpm', minValue: null, maxValue: null, allowedValues: null, calculated: false }] } }),
    DevicesToLocate: () => ({ devices: pages([]) }),
    BuildingReportedPositions: () => ({ buildingReportedPositions: null }),
    Alarms: () => ({ alarms: pages([alarm('temp-1', 'WARNING'), alarm('temp-1', 'CRITICAL')]) }),
  };
  on.DeviceNames = ({ tokens }) => ({ devicesByToken: tokens.map((token: string) => ({ token, name: 'Visitor tag' })) });
  live(plan());
  setAuthTokenGetter(async () => 'ann');
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    if (url.includes('/pictures/')) { pictures.push(url); return pictureAnswer(); }
    const { query, variables } = JSON.parse(init.body as string) as { query: string; variables: Record<string, unknown> };
    const op = /(?:query|mutation) (\w+)/.exec(query)![1];
    sent.push(op);
    const answer = (await on[op](variables)) as object;
    return Response.json('errors' in answer ? answer : { data: answer });
  }));
  URL.createObjectURL = vi.fn(() => 'blob:floor');
  URL.revokeObjectURL = vi.fn();
});
afterEach(() => { cleanup(); setAuthTokenGetter(null); vi.unstubAllGlobals(); });

const at = (path = '/buildings/hq') => (
  <MemoryRouter initialEntries={[path]}><Routes><Route path="/buildings" element={<BuildingsPage />} /><Route path="/buildings/:token" element={<BuildingPage />} /></Routes></MemoryRouter>
);
const show = (path?: string) => render(at(path));
const pin = (token: string) => document.querySelector<HTMLElement>(`[data-pin="${token}"]`);
const list = async () => within((await screen.findByRole('heading', { name: 'Rooms and devices' })).closest('section')!);

it('lists the buildings and says which has no live plan', async () => {
  show('/buildings');
  expect((await screen.findByRole('link', { name: /Juniper House/ })).getAttribute('href')).toBe('/buildings/hq');
  expect(screen.getByText('Version 3')).toBeTruthy();
  expect(screen.getByText('Not published')).toBeTruthy();
});

it.each([['switched on', false], ['switched off', true]])('offers a new building only while buildings are %s', async (_name, off) => {
  if (off) on.Buildings = () => refused('FEATURE_SWITCHED_OFF');
  show('/buildings');
  await screen.findByText(off ? /not switched on/ : 'Annex');
  expect(screen.queryAllByRole('button', { name: 'New building' })).toHaveLength(off ? 0 : 1);
});

it('draws rooms, picture, scale and one pin per device with a place', async () => {
  show();
  await waitFor(() => expect(document.querySelector('image')?.getAttribute('href')).toBe('blob:floor'));
  expect(document.querySelectorAll('polygon')).toHaveLength(2);
  expect(screen.getByTestId('scale').textContent).toMatch(/^\d+ m$/);
  expect(pictures).toEqual(['/api/device-management/buildings/hq/pictures/pic']);
  expect(document.querySelectorAll('[data-pin]')).toHaveLength(2);
  expect(pin('tag-12')).toBeNull();
  expect((await list()).getByRole('region', { name: 'Needs a place' }).textContent).toContain('Visitor tag');
});

it('a device that lost its room keeps its ID when its name cannot be read', async () => {
  on.DeviceNames = () => refused('UNAVAILABLE');
  show();
  expect((await list()).getByRole('region', { name: 'Needs a place' }).textContent).toContain('tag-12');
});

it('a pin says reading, time and alarm in words, and marks the alarm by its shape', async () => {
  show();
  await waitFor(() => expect(pin('temp-1')?.getAttribute('aria-label')).toMatch(/^Cold store temperature, Cold store, Alarm, temperature 9\.6, .*2026/));
  expect(pin('temp-1')!.querySelector('[data-state-mark]')).toMatchObject({ dataset: { stateMark: 'alarm' }, textContent: '!' });
  await waitFor(() => expect(pin('pump-1')!.getAttribute('aria-label')).toContain('Reporting, flow 3'));
});

it('shows the reading in alarm, with its name and unit, on the plan and in the list', async () => {
  on.LatestMeasurements = () => ({ latestMeasurements: [reading('battery', 88), reading('temperature', 9.6)] });
  on.DeviceMetricVocabulary = () => ({ deviceMetricVocabulary: { metrics: [{ metricKey: 'temperature', dataType: 'DOUBLE', unit: '°C', minValue: null, maxValue: null, allowedValues: null, calculated: false }] } });
  show();
  await waitFor(() => expect(pin('temp-1')!.getAttribute('aria-label')).toContain('Alarm, temperature 9.6 °C'));
  expect(within(screen.getByTestId('plan')).getByText('9.6 °C temperature')).toBeTruthy();
  expect((await list()).getByRole('button', { name: /^Cold store temperature/ }).textContent).toMatch(/9\.6 °Ctemperature$/);
  expect(pin('pump-1')!.getAttribute('aria-label')).toContain('Reporting, battery 88,');
});

it('a reading gets the unit its profile has now, not the one from when the page was opened', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
  try {
    const inUnit = (unit: string) => () => ({ deviceMetricVocabulary: { metrics: [{ metricKey: 'temperature', dataType: 'DOUBLE', unit, minValue: null, maxValue: null, allowedValues: null, calculated: false }] } });
    on.DeviceMetricVocabulary = inUnit('°C');
    show();
    await waitFor(() => expect(pin('temp-1')!.getAttribute('aria-label')).toContain('temperature 9.6 °C'));
    on.DeviceMetricVocabulary = inUnit('°F');
    on.LatestMeasurements = () => ({ latestMeasurements: [reading('temperature', 77)] });
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    await waitFor(() => expect(pin('temp-1')!.getAttribute('aria-label')).toContain('temperature 77 °F'));
  } finally {
    vi.useRealTimers();
  }
});

it('the most urgent alarm decides also when there are more alarms than are read', async () => {
  const page = pages([alarm('temp-1', 'WARNING'), alarm('temp-1', 'CRITICAL'), ...Array.from({ length: 998 }, (_, i) => alarm(`other-${i}`, 'MINOR'))]);
  on.Alarms = () => ({ alarms: page });
  show();
  expect((await screen.findAllByText(/too many active alarms/)).length).toBeGreaterThan(0);
  await waitFor(() => expect(pin('temp-1')!.getAttribute('aria-label')).toContain('Cold store, Alarm'));
});

it('the drawing and the list share one choice', async () => {
  show();
  const rows = await list();
  fireEvent.click(await rows.findByRole('button', { name: /^Cold store temperature/ }));
  expect(pin('temp-1')!.getAttribute('aria-pressed')).toBe('true');
  fireEvent.click(pin('pump-1')!);
  const card = within(screen.getByTestId('chosen-device'));
  expect(card.getByRole('link', { name: 'Pump 1' }).getAttribute('href')).toBe('/devices/pump-1');
  expect(await card.findByText('1,450 rpm')).toBeTruthy();
  expect(rows.getByRole('button', { name: /^Cold store temperature/ }).getAttribute('aria-pressed')).toBe('false');
});

it('a device whose position is withheld is in its room in the list and nowhere on the drawing', async () => {
  live(withheldPlan());
  show();
  expect(await screen.findByText(/not where it stands and not the floor picture/)).toBeTruthy();
  expect((await list()).getByRole('region', { name: 'Plant room' }).textContent).toContain('Pump 1');
  expect(document.querySelectorAll('polygon')).toHaveLength(2);
  expect(document.querySelectorAll('[data-pin]')).toHaveLength(0);
  expect(pictures).toEqual([]);
});

it.each([
  ['switched off', () => { on.BuildingByToken = () => refused('FEATURE_SWITCHED_OFF'); }, /not switched on/],
  ['an older server', () => { on.BuildingByToken = () => ({ errors: [{ message: 'Cannot query field "buildingsByToken" on type "Query".' }] }); }, /still being upgraded/],
  ['a server that knows one floor', () => { on.PublishedBuilding = () => ({ errors: [{ message: 'Cannot query field "floors" on type "BuildingPlan".' }] }); }, /still being upgraded/],
  ['a server that sends no equipment', () => { on.PublishedBuilding = () => ({ errors: [{ message: 'Cannot query field "equipment" on type "BuildingPlan".' }] }); }, /still being upgraded/],
  ['a server that sends no pipes', () => { on.PublishedBuilding = () => ({ errors: [{ message: 'Cannot query field "pipes" on type "BuildingPlan".' }] }); }, /still being upgraded/],
  ['nothing published', () => live({ ...plan(), building: { ...plan().building, publishedVersion: null } }), /no published plan yet/],
  ['no such building', () => { on.BuildingByToken = () => ({ buildingsByToken: [] }); }, /hq.*(not|no longer|exist)/],
  ['a picture that does not load', () => { pictureAnswer = async () => new Response('gone', { status: 503 }); }, /picture could not be loaded/],
  ['alarms that do not load', () => { on.Alarms = () => refused('UNAVAILABLE'); }, /alarms could not be read/],
])('says so: %s', async (_name, given, says) => {
  given();
  show();
  expect((await screen.findAllByText(says)).length).toBeGreaterThan(0);
});

it.each([
  ['without the right', '/buildings/hq', { authorities: ['alarm:read'], scopeAnchors: [] }],
  ['limited to a customer and without the right', '/buildings/hq', { authorities: ['alarm:read'], scopeAnchors: ['customer:west'] }],
  ['limited to a customer who opens the list', '/buildings', { authorities: ['*'], scopeAnchors: ['customer:west'] }],
])('asks the server nothing for a member %s', (_name, path, over) => {
  h.claims = { username: 'ann', ...over };
  show(path);
  expect(screen.getByText(/You cannot see buildings/)).toBeTruthy();
  expect(sent).toEqual([]);
});

it('says what a member without state and alarm rights is missing, and does not ask for it', async () => {
  h.claims = { username: 'ann', authorities: ['device:read', 'location:installed:read'], scopeAnchors: [] };
  show();
  expect(await screen.findByText(/You cannot see readings/)).toBeTruthy();
  expect(screen.getByText(/You cannot see alarms/)).toBeTruthy();
  await waitFor(() => expect(sent).toEqual(['BuildingByToken', 'PublishedBuilding', 'DeviceNames']));
});

it('positions and readings are gone at once when the member loses the right to them', async () => {
  const { rerender } = render(at());
  await waitFor(() => expect(document.querySelector('image')).toBeTruthy());
  on.BuildingByToken = () => new Promise(() => {});
  h.claims = { ...h.claims, authorities: ['device:read'] };
  rerender(at());
  expect(document.querySelectorAll('[data-pin], polygon, image')).toHaveLength(0);
});

it('reads a chosen device that needs a place on a crowded plan', async () => {
  const [first] = plan().placements;
  const crowd = Array.from({ length: 201 }, (_, i) => ({ ...first, deviceToken: `d-${i}` }));
  const asked: string[] = [];
  live({ ...plan(), placements: [...crowd, { ...first, deviceToken: 'tag-12', floorKey: null, roomKey: null, point: null }] as BuildingPlan['placements'] });
  on.LatestMeasurements = ({ deviceToken }) => { asked.push(deviceToken); return { latestMeasurements: [] }; };
  on.DeviceNames = ({ tokens }) => ({ devicesByToken: tokens.map((token: string) => ({ token, name: token })) });
  show();
  const tag = await screen.findByRole('button', { name: /tag-12/ });
  expect(asked).not.toContain('tag-12');
  fireEvent.click(tag);
  await waitFor(() => expect(asked).toContain('tag-12'));
});

it('gives the picture back on leaving, and at once on sign-out', async () => {
  const { unmount } = show();
  await waitFor(() => expect(document.querySelector('image')).toBeTruthy());
  act(() => stopTenantWork());
  expect(URL.revokeObjectURL).toHaveBeenCalledTimes(1);
  await waitFor(() => expect(URL.createObjectURL).toHaveBeenCalledTimes(2));
  unmount();
  expect(URL.revokeObjectURL).toHaveBeenCalledTimes(2);
});

it('a plan or picture that arrives after a tenant switch is dropped', async () => {
  let late!: (value: unknown) => void;
  let latePicture!: (value: Response) => void;
  pictureAnswer = () => new Promise((done) => { latePicture = done; });
  show();
  await waitFor(() => expect(pictures).toHaveLength(1));
  pictureAnswer = () => new Promise(() => {});
  on.BuildingByToken = () => new Promise((done) => { late = done; });
  act(() => stopTenantWork());
  await act(async () => { latePicture(await png()); });
  expect(URL.createObjectURL).not.toHaveBeenCalled();
  expect(screen.queryByText('Plant room')).toBeNull();
  act(() => stopTenantWork());
  const stale = late;
  await act(async () => { stale({ buildingsByToken: [plan().building] }); });
  expect(screen.queryByText('Juniper House')).toBeNull();
});

const floors = () => within(screen.getByRole('radiogroup', { name: 'Floors' }));
const floorShown = () => floors().getAllByRole('radio').find((radio) => radio.getAttribute('aria-checked') === 'true')?.textContent;
const pins = () => [...document.querySelectorAll<HTMLElement>('[data-pin]')].map((mark) => mark.dataset.pin);
const inTower = (more: Partial<BuildingPlan> = {}) => {
  live({ ...towerPlan(), ...more });
  on.Alarms = () => ({ alarms: pages([alarm('fan-9', 'MINOR'), alarm('leak-1', 'CRITICAL'), alarm('elsewhere', 'CRITICAL')]) });
  show();
  return list();
};

it('a building with one floor has no picker, no floor headings and no list of alarms', async () => {
  show();
  const rows = await list();
  await waitFor(() => expect(pin('temp-1')!.getAttribute('aria-label')).toContain('Alarm'));
  expect(screen.queryByRole('radiogroup', { name: 'Floors' })).toBeNull();
  expect(rows.queryByRole('region', { name: 'Active alarms' })).toBeNull();
  expect(rows.getAllByRole('region').map((part) => part.getAttribute('aria-label'))).toEqual(['Plant room', 'Cold store', 'Needs a place']);
});

const FENCE = 'room-1234567890abcdef';
/** What the server says of the rooms used in rules, with the version it says it of. */
const fenced = (roomKey: string, fenceToken = FENCE, publishedVersion = plan().building.publishedVersion) => () => ({
  publishedBuilding: { building: { publishedVersion }, floors: [], roomFences: [{ roomKey, roomName: 'Library', fenceToken }] },
});

it('opens at the renamed room upstairs of a geofence, even when another room has its old name', async () => {
  const tower = towerPlan();
  tower.floors[0].rooms[0].name = 'Library';
  tower.floors[1].rooms[0].name = 'Office';
  live(tower);
  on.RuleRooms = fenced('office');
  show(`/buildings/hq?fence=${FENCE}`);
  const rows = await list();
  await waitFor(() => expect(floorShown()).toMatch(/^1/));
  expect(rows.getByRole('button', { name: /^Library/, pressed: true })).toBeTruthy();
  fireEvent.click(floors().getByRole('radio', { name: /Basement/ }));
  expect(floorShown()).toMatch(/^B1/);
});

it.each([
  ['was removed', fenced('removed')],
  ['gave its key to a later room with a geofence of its own', fenced('cold', 'room-fedcba0987654321')],
  ['cannot be looked up, as on an older server', () => refused('GRAPHQL_VALIDATION_FAILED')],
])('a room that %s leaves the plan open with no other room selected', async (_why, answer) => {
  on.RuleRooms = answer;
  show(`/buildings/hq?fence=${FENCE}`);
  const rows = await list();
  expect(await screen.findByText('This room cannot be shown on the published plan.')).toBeTruthy();
  expect(rows.queryByRole('button', { pressed: true })).toBeNull();
});

it('an answer about another version than the one on screen selects nothing', async () => {
  on.RuleRooms = fenced(plan().floors[0].rooms[0].key, FENCE, plan().building.publishedVersion! + 1);
  show(`/buildings/hq?fence=${FENCE}`);
  const rows = await list();
  await waitFor(() => expect(sent).toContain('RuleRooms'));
  await act(async () => { await new Promise((done) => { setTimeout(done, 20); }); });
  expect(rows.queryByRole('button', { pressed: true })).toBeNull();
});

it('opens on the ground floor, with the floors from the basement up whatever order they were drawn in', async () => {
  const rows = await inTower();
  expect(floors().getAllByRole('radio').map((radio) => radio.dataset.shotOption)).toEqual(['b', 'g', 'up']);
  expect(floorShown()).toBe('G');
  expect(pins()).toEqual(['pump-1', 'temp-1']);
  expect(document.querySelectorAll('polygon')).toHaveLength(2);
  expect(rows.getAllByRole('region').map((part) => part.getAttribute('aria-label')).filter((name) => /floor|Basement/.test(name!))).toEqual(['Basement', 'Ground floor', 'First floor']);
});

it('fetches only the picture of the floor that is shown', async () => {
  await inTower();
  const of = (token: string) => `/api/device-management/buildings/hq/pictures/${token}`;
  await waitFor(() => expect(document.querySelector('image')).toBeTruthy());
  expect(pictures).toEqual([of('pic')]);
  fireEvent.click(floors().getByRole('radio', { name: /Basement/ }));
  await waitFor(() => expect(pictures).toEqual([of('pic'), of('pic-b')]));
  await waitFor(() => expect(document.querySelector('image')).toBeTruthy());
  expect(pictures).toHaveLength(2);
  expect(URL.revokeObjectURL).toHaveBeenCalledTimes(1);
});

it('lists every floor, and a device or a room there brings its floor', async () => {
  const rows = await inTower();
  fireEvent.click(within(rows.getByRole('region', { name: 'First floor' })).getByRole('button', { name: /^Fan 9/ }));
  expect(floorShown()).toMatch(/^1/);
  expect(pins()).toEqual(['fan-9']);
  expect(pin('fan-9')!.getAttribute('aria-pressed')).toBe('true');
  expect(screen.getByTestId('chosen-device').textContent).toContain('Office, First floor');
  expect(screen.getByRole('heading', { name: 'First floor' })).toBeTruthy();
  fireEvent.click(rows.getByRole('button', { name: /^Tank room/ }));
  expect(floorShown()).toMatch(/^B1/);
  expect(screen.queryByTestId('chosen-device')).toBeNull();
});

it('the list opens at its top, with the alarms in sight, and moves only to a floor that is picked', async () => {
  const rects = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    return new DOMRect(0, this.hasAttribute('data-floor-shown') ? 500 : 0, 100, 20);
  });
  onTestFinished(() => rects.mockRestore());
  const rows = await inTower();
  const panel = (await rows.findByRole('region', { name: 'Active alarms' })).parentElement!.parentElement!.parentElement!;
  expect(panel.querySelector('[data-floor-shown]')).toBeTruthy();
  expect(panel.scrollTop).toBe(0);
  fireEvent.click(floors().getByRole('radio', { name: /Basement/ }));
  await waitFor(() => expect(panel.scrollTop).toBe(484));
});

it('names the alarms of all floors, the most urgent first, marks their floors and goes there', async () => {
  const rows = await inTower();
  const alarms = within(await rows.findByRole('region', { name: 'Active alarms' }));
  expect(alarms.getAllByRole('button').map((button) => button.textContent)).toEqual([expect.stringMatching(/Leak sensorTank room, Basement/), expect.stringMatching(/Fan 9Office, First floor/)]);
  expect(floors().getByRole('radio', { name: 'B1 Basement, 1 device with an alarm' })).toBeTruthy();
  expect(floors().getByRole('radio', { name: 'G Ground floor' })).toBeTruthy();
  expect([...document.querySelectorAll('[role=radio] [data-state-mark]')].map((mark) => mark.getAttribute('data-state-mark'))).toEqual(['alarm', 'warning']);
  fireEvent.click(alarms.getByRole('button', { name: /^!?Leak sensor/ }));
  expect(floorShown()).toMatch(/^B1/);
  expect(pins()).toEqual(['leak-1']);
  expect(screen.getByTestId('chosen-device').textContent).toContain('too-warm');
});

it('a device whose position is withheld is listed on its floor and is never drawn, also when its alarm is chosen', async () => {
  const rows = await inTower(withheldPlan(towerPlan()));
  fireEvent.click(within(await rows.findByRole('region', { name: 'Active alarms' })).getByRole('button', { name: /Fan 9/ }));
  expect(floorShown()).toMatch(/^1/);
  expect(within(rows.getByRole('region', { name: 'First floor' })).getByRole('button', { name: /^!?Fan 9/ }).getAttribute('aria-pressed')).toBe('true');
  expect(document.querySelectorAll('polygon')).toHaveLength(1);
  expect(pins()).toEqual([]);
  expect(pictures).toEqual([]);
});

it('goes back to the ground floor when a new version drops the floor that was shown', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
  try {
    await inTower();
    fireEvent.click(floors().getByRole('radio', { name: /First floor/ }));
    const { floors: [, ground, basement], ...rest } = towerPlan();
    live({ ...rest, floors: [basement, ground], placements: rest.placements.map((p) => (p.floorKey === 'up' ? { ...p, floorKey: null, roomKey: null, point: null } : p)) });
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    await waitFor(() => expect(floorShown()).toMatch(/^G/));
    expect(within((await list()).getByRole('region', { name: 'Needs a place' })).getAllByRole('button')).toHaveLength(2);
  } finally {
    vi.useRealTimers();
  }
});

it('says that a floor has no rooms', async () => {
  const [up, ...others] = towerPlan().floors;
  await inTower({ floors: [{ ...up, rooms: [] }, ...others], placements: plan().placements });
  fireEvent.click(floors().getByRole('radio', { name: /First floor/ }));
  expect(screen.getAllByText('No rooms are drawn on this floor.')).toHaveLength(2);
});

it('in a building with too many devices reads those of the floor shown, and says the others are not read', async () => {
  const many = Array.from({ length: 200 }, (_, i) => ({ deviceToken: `m-${i}`, floorKey: 'up', roomKey: 'office', point: null }));
  const asked: string[] = [];
  on.DeviceNames = () => refused('UNAVAILABLE');
  on.LatestMeasurements = ({ deviceToken }) => { asked.push(deviceToken); return { latestMeasurements: [] }; };
  const rows = await inTower({ placements: [...towerPlan().placements, ...many] });
  expect(screen.getByText(/more than 200 devices. You see the readings of the floor shown/)).toBeTruthy();
  await waitFor(() => expect(asked.sort()).toEqual(['pump-1', 'temp-1']));
  expect(rows.getByText('m-7').closest('button')!.textContent).toContain('Not read');
  fireEvent.click(floors().getByRole('radio', { name: /First floor/ }));
  expect(screen.getByText(/This floor has more than 200 devices. Choose a room/)).toBeTruthy();
  fireEvent.click(floors().getByRole('radio', { name: /Basement/ }));
  await waitFor(() => expect(asked).toContain('leak-1'));
  expect(asked).not.toContain('m-7');
});

it('a meter right above a room of the ground floor is drawn upstairs only', async () => {
  const [up, ground] = towerPlan().floors;
  const meter = { deviceToken: 'fan-9', floorKey: 'up', roomKey: 'office', point: { x: 2, y: 6, z: 1 } };
  await inTower({ floors: [ground, up], placements: [...plan().placements, meter] });
  expect(pins()).toEqual(['pump-1', 'temp-1']);
  fireEvent.click(floors().getByRole('radio', { name: /First floor/ }));
  expect(pins()).toEqual(['fan-9']);
});

const aMinuteLater = () => act(async () => { await vi.advanceTimersByTimeAsync(60_000); });

it('warns about missing alarms at 5,000, after a failed poll and on recovery until a short page', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
  try {
    // Only the last page has an alarm on this plan. Another one is beyond the cap.
    const active = Array.from({ length: 5001 }, (_, i) => alarm(`other-${i}`, 'MINOR'));
    active[4999] = alarm('temp-1', 'CRITICAL');
    active[5000] = alarm('pump-1', 'CRITICAL');
    const requests: unknown[] = [];
    let failAt = 0;
    on.Alarms = ({ criteria }) => {
      const { pageNumber, pageSize } = criteria;
      requests.push(criteria);
      if (pageNumber === failAt) return refused('UNAVAILABLE');
      const start = (pageNumber - 1) * pageSize;
      const results = active.slice(start, start + pageSize);
      return { alarms: { results, pagination: { pageStart: start + 1, pageEnd: start + results.length, totalRecords: active.length } } };
    };

    const checkPages = (count: number) => {
      expect(requests).toEqual(Array.from({ length: count }, (_, i) =>
        expect.objectContaining({ pageNumber: i + 1, pageSize: 1000, state: 'ACTIVE' })));
      requests.length = 0;
    };
    const partial = /too many active alarms/i;
    const failed = /alarms could not be read/i;
    const caution = /device without an alarm mark may still have one/i;
    show();
    const notice = await screen.findByText(partial);
    expect(notice.textContent).toMatch(caution);
    expect(notice.closest('[role="status"]')).toBeTruthy();
    checkPages(5);
    expect(pin('temp-1')!.getAttribute('aria-label')).toContain('Cold store, Alarm');
    expect(pin('pump-1')!.getAttribute('aria-label')).not.toContain('Alarm');

    // A failure partway through a refresh leaves the last answer on the drawing.
    // Keep warning about missing marks, even though the reason has changed.
    failAt = 2;
    await aMinuteLater();
    expect(screen.getByText(failed).textContent).toMatch(caution);
    checkPages(2);
    expect(pin('temp-1')!.getAttribute('aria-label')).toContain('Cold store, Alarm');

    // A successful retry can itself be capped.
    // Exactly 5,000 also ends on a full page. Exchange the two marks so
    // the test sees that this is a fresh answer.
    active[4999] = active.pop()!;
    failAt = 0;
    await aMinuteLater();
    expect(screen.queryByText(failed)).toBeNull();
    expect(screen.getByText(partial).textContent).toMatch(caution);
    checkPages(5);
    expect(pin('pump-1')!.getAttribute('aria-label')).toContain('Alarm');
    expect(pin('temp-1')!.getAttribute('aria-label')).not.toContain('Alarm');

    // Only a short last page establishes completeness. The old mark goes too.
    active.splice(1000, active.length, alarm('temp-1', 'CRITICAL'));
    await aMinuteLater();
    checkPages(2);
    expect(screen.queryByText(caution)).toBeNull();
    expect(screen.queryByText(partial)).toBeNull();
    expect(screen.queryByText(failed)).toBeNull();
    expect(pin('temp-1')!.getAttribute('aria-label')).toContain('Alarm');
    expect(pin('pump-1')!.getAttribute('aria-label')).not.toContain('Alarm');
  } finally {
    vi.useRealTimers();
  }
});

it('a device that was chosen by its alarm takes the drawing along when it moves to another floor', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
  try {
    const rows = await inTower();
    const row = async () => within(await rows.findByRole('region', { name: 'Active alarms' })).getByRole('button', { name: /Fan 9/ });
    fireEvent.click(await row());
    expect(floorShown()).toMatch(/^1/);
    const tower = towerPlan();
    live({ ...tower, placements: tower.placements.map((p) => (p.deviceToken === 'fan-9' ? { ...p, floorKey: 'g', roomKey: 'cold', point: { x: 12, y: 4, z: 1 } } : p)) });
    await aMinuteLater();
    await waitFor(() => expect(floorShown()).toMatch(/^G/));
    expect(pins()).toContain('fan-9');
    expect(screen.getByTestId('chosen-device').textContent).toContain('Cold store, Ground floor');
    // Letting go of it stays where it is now.
    fireEvent.click(await row());
    expect(screen.queryByTestId('chosen-device')).toBeNull();
    expect(floorShown()).toMatch(/^G/);
  } finally {
    vi.useRealTimers();
  }
});

it('in a building with too many devices the readings of a floor that was left are no longer shown as current', async () => {
  const many = Array.from({ length: 200 }, (_, i) => ({ deviceToken: `m-${i}`, floorKey: 'up', roomKey: 'office', point: null }));
  on.DeviceNames = () => refused('UNAVAILABLE');
  let holdBack = false;
  on.LatestMeasurements = () => (holdBack ? new Promise(() => {}) : { latestMeasurements: [{ name: 'flow', value: 47.25, textValue: null, classifier: null, occurredTime: '2026-12-20T10:00:00Z' }] });
  const rows = await inTower({ placements: [...towerPlan().placements, ...many] });
  const pump = () => rows.getByRole('button', { name: /^Pump 1/ }).textContent;
  await waitFor(() => expect(pump()).toContain('47.25'));
  holdBack = true;
  fireEvent.click(floors().getByRole('radio', { name: /Basement/ }));
  expect(pump()).toContain('Not read');
  expect(pump()).not.toContain('47.25');
  // Back on its floor the old reading does not return before it was read again.
  fireEvent.click(floors().getByRole('radio', { name: /Ground floor/ }));
  expect(pump()).not.toContain('47.25');
});

// ---- Equipment on the flat plan

/** As the server sends it. */
const point = (x: number, y: number, z: number) => ({ x, y, z });
const standing = [
  { key: 'e1', label: 'Feed pump', kind: 'pump', floorKey: 'g', roomKey: 'plant', base: point(5, 2, 0), yawDegrees: 0, size: { width: 2, depth: 2, height: 1 }, binding: { device: { token: 'plc-1' }, metricKey: 'running', onAt: null, thresholds: [], staleAfterSeconds: 90, min: null, max: null } },
];
const withEquipment = (equipment: object[] = standing) => live(plan({ equipment } as object));
const symbol = () => document.querySelector<HTMLElement>('[data-body="e1"]')!;
const signOf = () => symbol().querySelector<HTMLElement>('[data-equipment-mark]')!.dataset.equipmentMark;

it('equipment on the plan loses its colour the moment its reading is too old, between two polls', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-12-29T08:05:50Z') });
  try {
    withEquipment();
    on.LatestMeasurements = () => ({ latestMeasurements: [reading('running', 1)] });
    show();
    await waitFor(() => expect(signOf()).toBe('running'));
    // It speaks for 90 seconds, up to 08:06:30. The next poll comes at 08:06:50.
    const reads = sent.filter((op) => op === 'LatestMeasurements').length;
    await act(async () => { await vi.advanceTimersByTimeAsync(36_000); });
    expect(signOf()).toBe('running');
    await act(async () => { await vi.advanceTimersByTimeAsync(6_000); });
    expect(signOf()).toBe('unknown');
    expect(sent.filter((op) => op === 'LatestMeasurements')).toHaveLength(reads);
    expect(symbol().querySelector('svg')!.dataset.state).toBe('unknown');
    expect(symbol().getAttribute('aria-label')).toContain('Out of date');
  } finally {
    vi.useRealTimers();
  }
});

it('equipment of a member without the right to readings is drawn as withheld, and its device is never asked', async () => {
  h.claims.authorities = ['device:read', 'location:read', 'alarm:read'];
  withEquipment();
  vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
  try {
    show();
    await waitFor(() => expect(symbol().getAttribute('aria-label')).toContain('Reading withheld'));
    await aMinuteLater();
    expect(signOf()).toBe('unknown');
    expect(sent).not.toContain('LatestMeasurements');
    expect(sent.filter((op) => op === 'PublishedBuilding').length).toBeGreaterThan(1);
  } finally {
    vi.useRealTimers();
  }
});

it('the alarm of equipment stays on the plan beside a normal reading', async () => {
  withEquipment();
  on.LatestMeasurements = () => ({ latestMeasurements: [{ ...reading('running', 1), occurredTime: new Date().toISOString() }] });
  on.Alarms = () => ({ alarms: pages([alarm('plc-1', 'CRITICAL')]) });
  show();
  await waitFor(() => expect(signOf()).toBe('running'));
  await waitFor(() => expect(symbol().querySelector('[data-state-mark="alarm"]')).toBeTruthy());
});

it('equipment is chosen on the plan and in the list alike, and is in the list alone without the right to its place', async () => {
  withEquipment();
  show();
  const rows = await list();
  fireEvent.click(await waitFor(symbol));
  expect(rows.getByRole('button', { name: /^Feed pump/ }).getAttribute('aria-pressed')).toBe('true');
  fireEvent.click(rows.getByRole('button', { name: /^Feed pump/ }));
  expect(symbol().getAttribute('aria-pressed')).toBe('false');
  fireEvent.click(rows.getByRole('button', { name: /^Feed pump/ }));
  expect(symbol().getAttribute('aria-pressed')).toBe('true');
  cleanup();
  live({ ...withheldPlan(), equipment: standing.map((e) => ({ ...e, base: null })) } as object as BuildingPlan);
  show();
  expect((await list()).getByRole('button', { name: /^Feed pump/ })).toBeTruthy();
  expect(document.querySelector('[data-body], [data-footprint]')).toBeNull();
});

it.each([
  { server: 'nullable ends', from: null, to: null },
  { server: 'older pod', from: { equipmentKey: 'e1', port: 'out' }, to: { equipmentKey: 'e2', port: 'in' } },
])('a withheld pipe stays in the list and hides its connections in both the row and the panel ($server)', async ({ from, to }) => {
  const gone = { ...standing[0].binding, device: null };
  const equipment = [{ ...standing[0], base: null }, { ...standing[0], key: 'e2', label: 'Old pump', base: null, binding: gone }];
  const pipes = [{ key: 'p1', label: 'Feed line', floorKey: 'g', diameter: 0.1, from, to, bends: null, binding: gone }];
  live({ ...withheldPlan(), equipment, pipes } as object as BuildingPlan);
  const asked: unknown[] = [];
  on.LatestMeasurements = (variables) => { asked.push(variables); return { latestMeasurements: [{ ...reading('running', 1), occurredTime: new Date().toISOString() }] }; };
  show();
  const rows = await list();
  await waitFor(() => expect(rows.getByRole('button', { name: /^Feed pump/ }).textContent).toContain('Running'));
  expect(rows.getByRole('button', { name: /^Old pump/ }).textContent).toContain('No device linked');
  const row = screen.getByRole('button', { name: /^Feed line/ });
  const hidden = 'You don’t have permission to see the ends of this pipe.';
  expect(row.textContent).toContain(hidden);
  expect(row.textContent).toContain('No device linked');
  expect(row.textContent).not.toMatch(/Feed pump|Old pump|→/);
  fireEvent.click(row);
  const detail = within(screen.getByTestId('chosen-equipment'));
  expect(detail.getByText(hidden)).toBeTruthy();
  expect(detail.getByText('Diameter (m)')).toBeTruthy();
  expect(detail.queryByText(/Feed pump|Old pump|Inlet|Outlet|^From$|^To$/)).toBeNull();
  expect(document.querySelector('[data-pipe]')).toBeNull();
  expect(document.querySelector('[data-body], [data-footprint]')).toBeNull();
  expect(JSON.stringify(asked)).not.toMatch(/null|""/);
});

it('a pipe is read, listed on its floor with its state and value, and chosen in the list and on the plan alike', async () => {
  const equipment = [...standing, { ...standing[0], key: 'e2', label: 'Tank', kind: 'tank', base: point(5, 6, 0) }];
  const pipes = [{ key: 'p1', label: 'Feed line', floorKey: 'g', diameter: 0.1, from: { equipmentKey: 'e1', port: 'out' }, to: { equipmentKey: 'e2', port: 'in' }, bends: [point(8, 3, 0.5), point(8, 6, 1)], binding: { device: { token: 'flow-1' }, metricKey: 'flow', onAt: null, thresholds: [], staleAfterSeconds: 90, min: null, max: null } }];
  live(plan({ equipment, pipes } as object));
  on.LatestMeasurements = () => ({ latestMeasurements: [{ ...reading('flow', -4), occurredTime: new Date().toISOString() }] });
  show();
  const row = () => screen.getByRole('region', { name: 'Pipes' }).querySelector<HTMLElement>('[data-equipment="p1"]')!;
  await waitFor(() => expect(row().textContent).toMatch(/Feed line.*Feed pump → Tank · Flowing in reverse.*-4/));
  fireEvent.click(row());
  const button = document.querySelector<HTMLElement>('[data-body="p1"]')!;
  expect(button.getAttribute('aria-pressed')).toBe('true');
  const detail = within(screen.getByTestId('chosen-equipment'));
  expect(detail.getByText('Outlet of Feed pump')).toBeTruthy();
  expect(detail.getByText('Inlet of Tank')).toBeTruthy();
  expect(detail.queryByText(/permission to see the ends/)).toBeNull();
  fireEvent.click(button);
  expect(row().getAttribute('aria-pressed')).toBe('false');
});
