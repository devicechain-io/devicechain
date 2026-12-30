// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The building widget on a real board: one saved definition, the real hub and the real requests, over a
// faked server that answers for whoever the access token says is asking.
import { invalidateAuthSession, setAuthTokenGetter } from '@devicechain/client';
import { DashboardHub, parseDashboardDefinition, SyntheticDataSource, type TimeRangeState, type WidgetDataSource } from '@devicechain/dashboards';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@devicechain/client', async (importOriginal) => ({ ...await importOriginal<typeof import('@devicechain/client')>(), subscribe: () => () => {} }));

import { builtinWidgetCatalog as catalog } from './builtin-descriptors';
import { DashboardRenderer } from './dashboard-renderer';
import { defaultWidgetRegistry } from './default-registry';
import { preloadWidgets } from './preload';
import { sharedStrings } from './shared-strings';

/** What dashboard-management stores and hands to every viewer, letter for letter. */
const stored = (options: object = { buildingToken: 'b-7f3a', title: 'Building' }) => JSON.stringify({
  schemaVersion: 2, title: 'Board', canvas: { grid: { columns: 12 } },
  widgets: [{ id: 'b', type: 'building', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 12, rows: 6 } }, options }],
});

const box = (width: number, depth: number) => [[0, 0], [width, 0], [width, depth], [0, depth]].map(([x, y]) => ({ x, y }));
const room = (key: string, areaToken: string | null, devices: string[], at: object | null = { x: 1, y: 1, z: 1 }) =>
  ({ key, areaToken, outline: box(6, 4), devices: devices.map((token) => ({ token, position: at })) });
const view = (floors: object[], more: object = {}) => ({ buildingView: { name: 'Juniper House', positionWithheld: false, floors, ...more } });
const refused = (code: string, message = 'forbidden') => ({ errors: [{ message, extensions: { code } }] });
const names: Record<string, string> = { lab: 'Laboratory', store: 'Cold store', 'pump-1': 'Pump 1', 'temp-1': 'Thermometer', 'fan-9': 'Fan 9' };
const named = ({ tokens }: { tokens: string[] }) => tokens.map((token) => ({ token, name: names[token] ?? null }));

type Answer = (variables: any, viewer: string) => object | Promise<object>;
let on: Record<string, Answer>;
let sent: { op: string; viewer: string }[];
let viewer: string;

const serve = () => vi.fn(async (_url: string, init: RequestInit) => {
  const { query, variables } = JSON.parse(init.body as string);
  const op = /query (\w+)/.exec(query)![1];
  const who = new Headers(init.headers).get('Authorization')!.replace('Bearer ', '');
  sent.push({ op, viewer: who });
  const answer = await on[op](variables, who);
  return Response.json('errors' in answer ? answer : { data: answer });
});

beforeEach(async () => {
  await preloadWidgets(defaultWidgetRegistry(), ['building']);
  viewer = 'west';
  sent = [];
  on = {
    DashboardBuildingView: (_, who) => (who === 'west' ? view([{ number: 1, rooms: [room('k-1', 'lab', ['pump-1'])] }, { number: 2, rooms: [room('k-3', null, ['fan-9'])] }])
      : view([{ number: 1, rooms: [room('k-2', 'store', ['temp-1'])] }])),
    DashboardBuildingsOn: () => ({ buildingsByToken: [] }),
    DashboardAreaNames: (v) => ({ areasByToken: named(v) }),
    DashboardDeviceNames: (v) => ({ devicesByToken: named(v) }),
    DashboardLatestMeasurements: ({ deviceToken }) => ({ latestMeasurements: [
      { id: '1', deviceToken, name: 'speed', value: 1450, textValue: null, occurredTime: '2026-12-29T08:05:00Z', classifier: null },
      { id: '2', deviceToken, name: 'level', value: 72, textValue: null, occurredTime: '2026-12-29T08:05:00Z', classifier: null },
    ] }),
    DashboardAlarms: (_, who) => ({ alarms: { pagination: { totalRecords: 1 }, results: [{
      token: 'al', originatorType: 'device', originatorToken: who === 'west' ? 'pump-1' : 'temp-1', alarmKey: 'too-fast', alarmName: null, metricKey: 'speed', severity: 'CRITICAL', state: 'ACTIVE', acknowledged: false, raisedTime: '2026-12-29T08:00:00Z',
    }] } }),
  };
  setAuthTokenGetter(async () => viewer);
  vi.stubGlobal('fetch', serve());
});
afterEach(() => { cleanup(); setAuthTokenGetter(null); vi.unstubAllGlobals(); vi.useRealTimers(); });

const live = () => new DashboardHub({ resolver: { devicesForAnchor: async () => [], deviceExists: async () => true } });
const board = (hub: WidgetDataSource, json = stored(), timeRange?: TimeRangeState) => <DashboardRenderer definition={parseDashboardDefinition(JSON.parse(json), { catalog })} hub={hub} timeRange={timeRange} />;
const open = (hub: WidgetDataSource = live(), json?: string) => render(board(hub, json));
const list = async () => within(await screen.findByRole('region', { name: 'Rooms and devices' }));
const pins = () => [...document.querySelectorAll<HTMLElement>('[data-pin]')].map((pin) => pin.dataset.pin);
const drawings = () => [...document.querySelectorAll('[data-room-drawing]')].map((part) => part.getAttribute('aria-label'));
const ops = () => [...new Set(sent.map(({ op }) => op))].sort();
const WEST = /Laboratory|Pump 1|Fan 9/;

describe('one saved board, two customers', () => {
  it('shows each of them their own rooms and devices, asked under their own sign-in', async () => {
    const json = stored();
    const first = open(live(), json);
    expect(await (await list()).findByRole('button', { name: /^Pump 1.*1450.*speed/ })).toBeTruthy();
    expect(document.body.textContent).toMatch(WEST);
    first.unmount();

    viewer = 'east';
    open(live(), json);
    expect(await (await list()).findByRole('button', { name: /^Thermometer/ })).toBeTruthy();
    expect(document.body.textContent).not.toMatch(WEST);
    expect(sent.filter((r) => r.op === 'DashboardBuildingView').map((r) => r.viewer)).toEqual(['west', 'east']);
  });

  it('drops everything of the first the moment another signs in on the open board', async () => {
    open();
    await (await list()).findByRole('button', { name: /^Pump 1.*1450/ });
    on.DashboardBuildingView = () => new Promise(() => {});
    viewer = 'east';
    act(() => invalidateAuthSession());
    expect(document.body.textContent).not.toMatch(WEST);
    expect(document.body.textContent).not.toContain('Juniper House');
    expect(document.querySelectorAll('polygon, [data-pin]')).toHaveLength(0);
  });

  it('an answer for the first that comes late is not shown to the second', async () => {
    let answer!: (value: object) => void;
    const west = on.DashboardBuildingView({}, 'west');
    on.DashboardBuildingView = (_, who) => (who === 'west' ? new Promise<object>((resolve) => { answer = resolve; }) : { buildingView: null });
    open();
    await waitFor(() => expect(answer).toBeTruthy());
    viewer = 'east';
    act(() => invalidateAuthSession());
    expect(await screen.findByText(/not available/)).toBeTruthy();
    await act(async () => { answer(await west); });
    expect(document.body.textContent).not.toMatch(WEST);
  });

  it('draws nothing that someone wrote into the saved board', async () => {
    const seeded = { buildingToken: 'b-7f3a', title: 'Building', name: 'Seeded House', floors: view([{ number: 1, rooms: [room('secret', null, ['secret-device'])] }]).buildingView.floors, view: { name: 'Seeded House' } };
    on.DashboardBuildingView = () => ({ buildingView: null });
    open(live(), stored(seeded));
    expect(await screen.findByText(/not available/)).toBeTruthy();
    expect(document.querySelectorAll('polygon, [data-pin]')).toHaveLength(0);
    expect(document.body.textContent).not.toMatch(/Seeded|secret/);
  });
});

describe('what it shows', () => {
  it('draws every room by itself, with a mark for each device and the reading its alarm is about', async () => {
    on.DashboardBuildingView = () => view([{ number: 1, rooms: [room('k-1', 'lab', ['pump-1']), room('k-2', 'store', ['temp-1'])] }]);
    open();
    await screen.findByRole('button', { name: /^Pump 1, Laboratory, Alarm, 1450 speed/ });
    expect(drawings()).toEqual(['Laboratory', 'Cold store']);
    const shapes = [...document.querySelectorAll('[data-room-plan]')].map((plan) => [...plan.querySelectorAll('polygon')].map((shape) => shape.getAttribute('points')));
    // Rooms of one shape look the same: nothing tells which is left of the other, or how far.
    expect(shapes[0]).toHaveLength(1);
    expect(shapes[0]).toEqual(shapes[1]);
    expect(document.querySelector('[data-pin="pump-1"] [data-state-mark]')!.getAttribute('data-state-mark')).toBe('alarm');
  });

  it('has a floor picker with a mark for alarms, and a device in the list brings its floor', async () => {
    open();
    const rows = await list();
    const floors = within(screen.getByRole('group', { name: 'Floors' }));
    expect(await floors.findByRole('button', { name: 'Floor 1, 1 device with an alarm', pressed: true })).toBeTruthy();
    fireEvent.click(await rows.findByRole('button', { name: /^Fan 9/ }));
    expect(floors.getByRole('button', { name: 'Floor 2' }).getAttribute('aria-pressed')).toBe('true');
    expect(pins()).toEqual(['fan-9']);
    expect(drawings()).toEqual(['Room 1']);
    expect(document.querySelector('[data-chosen-device]')!.textContent).toMatch(/level.*72.*speed.*1450/);
  });

  it('a withheld position is said, and draws no mark', async () => {
    on.DashboardBuildingView = () => view([{ number: 1, rooms: [room('k-1', 'lab', ['pump-1'], null)] }], { positionWithheld: true });
    open();
    expect(await (await list()).findByRole('button', { name: /^Pump 1/ })).toBeTruthy();
    expect(screen.getByText(/not where it stands/)).toBeTruthy();
    expect(document.querySelectorAll('polygon')).toHaveLength(1);
    expect(pins()).toEqual([]);
  });

  it('says which rights are missing for readings and alarms, and asks for readings once', async () => {
    on.DashboardLatestMeasurements = () => refused('FORBIDDEN');
    on.DashboardAlarms = () => refused('FORBIDDEN');
    open();
    expect(await screen.findByText(/cannot see readings/)).toBeTruthy();
    expect(await screen.findByText(/cannot see alarms/)).toBeTruthy();
    expect(sent.filter(({ op }) => op === 'DashboardLatestMeasurements').length).toBeLessThanOrEqual(2);
  });

  it('says that a fixed time window does not apply to it', async () => {
    const range = { spanSeconds: 3600, paused: false, absolute: { fromMs: 1_700_000_000_000, toMs: 1_700_003_600_000 } };
    render(board(live(), undefined, range));
    await list();
    expect(screen.getByText(sharedStrings().currentState)).toBeTruthy();
  });
});

describe('when there is nothing to show', () => {
  it.each([
    ['gone, not published or not visible', { DashboardBuildingView: () => ({ buildingView: null }) }, 'unavailable', /may be gone, not published/],
    ['switched off', { DashboardBuildingView: () => ({ buildingView: null }), DashboardBuildingsOn: () => refused('FEATURE_SWITCHED_OFF') }, 'off', /not switched on/],
    ['off, to a member who may not be told', { DashboardBuildingView: () => ({ buildingView: null }), DashboardBuildingsOn: () => refused('FORBIDDEN') }, 'unavailable', /not available/],
    ['no right', { DashboardBuildingView: () => refused('FORBIDDEN') }, 'forbidden', /right to read devices/],
    ['an older server', { DashboardBuildingView: () => ({ errors: [{ message: 'Cannot query field "buildingView" on type "Query".' }] }) }, 'unsupported', /still being upgraded/],
    ['a failure', { DashboardBuildingView: () => ({ errors: [{ message: 'internal: pq broke' }] }) }, 'failed', /could not be read/],
  ] as [string, Record<string, Answer>, string, RegExp][])('says so: %s', async (_name, answers, state, says) => {
    Object.assign(on, answers);
    open();
    expect((await screen.findByText(says)).closest('[data-building-state]')!.getAttribute('data-building-state')).toBe(state);
    expect(document.body.textContent).not.toContain('pq broke');
    expect(ops().filter((op) => /Names|Latest|Alarms/.test(op))).toEqual([]);
  });

  it('asks for a building when none is chosen, and reads nothing', async () => {
    open(live(), stored({ title: 'Building' }));
    expect(await screen.findByText(/Choose a building/)).toBeTruthy();
    expect(sent).toEqual([]);
  });

  it('reads nothing at all in the offline preview', async () => {
    open(new SyntheticDataSource());
    expect(await screen.findByText(/live dashboard only/)).toBeTruthy();
    await act(async () => { await Promise.resolve(); });
    expect(fetch).not.toHaveBeenCalled();
  });

  it.each([
    ['answers nothing', () => ({ buildingView: null }), /not available/],
    ['fails', () => ({ errors: [{ message: 'broke' }] }), /could not be read/],
  ] as [string, Answer, RegExp][])('the rooms are gone when a refresh %s', async (_name, answer, says) => {
    vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
    open();
    await list();
    on.DashboardBuildingView = answer;
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(await screen.findByText(says)).toBeTruthy();
    expect(document.body.textContent).not.toMatch(WEST);
  });
});
