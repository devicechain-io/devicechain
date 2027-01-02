// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Equipment in the editor, over a faked service that keeps one draft.
import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { setAuthTokenGetter } from '@devicechain/client';

const h = vi.hoisted(() => ({ authorities: ['*'] }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: { username: 'ann', authorities: h.authorities, scopeAnchors: [] }, isAuthenticated: true }) }));

import { stopTenantWork } from '@/auth/tenantSession';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import BuildingEditorPage from './BuildingEditorPage';
import { bindingProblem, equipmentAt, equipmentProblem, footprint, newEquipment, newPipe, pipeAt, pipeProblem, portPlace, unlinked, withEquipment, type Binding, type Equipment, type Kind, type Pipe } from './equipment';
import { draft, plan } from './fixtures.testutil';
import { trimmed, type PlanDocument, type PlanWork } from './plan-document';
import { mm, toPixels } from './transform';

const bound: Binding = { device: { id: '42', token: 'motor' }, metricKey: 'rpm.avg', onAt: 1, thresholds: [{ value: 3, level: 'warning' }], staleAfterSeconds: 60 };
const body = (over: Partial<Equipment> = {}): Equipment => ({ key: 'p1', label: 'Feed pump', kind: 'pump', floorKey: 'g', roomKey: 'plant', base: [2, 3, 0.5], yawDegrees: 90, size: [1, 2, 1], binding: bound, ...over });
const pipe: Pipe = { key: 'pipe-1', label: 'Supply pipe', floorKey: 'g', diameter: 0.1, from: { equipmentKey: 'p1', port: 'out' }, to: { equipmentKey: 't1', port: 'in' }, bends: [[4, 3, 1]], binding: bound };
/** Two floors, the upper one first and its picture turned; two bodies joined by a pipe downstairs and one upstairs. */
const equipped = (): PlanDocument => {
  const one = draft();
  return { ...one, schemaVersion: 3,
    floors: [{ ...one.floors[0], key: 'up', name: 'First floor', short: '1', order: 1, z: 3, backdrop: { ...one.floors[0].backdrop, pictureToken: 'pic-up', origin: [500, 640], turnDegrees: 90 }, rooms: [{ key: 'office', name: 'Office', kind: 'ROOM', polygon: [[0, 0], [10, 0], [10, 8], [0, 8]] }] }, one.floors[0]],
    equipment: [body(), body({ key: 't1', label: 'Buffer tank', kind: 'tank', base: [6, 3, 0], binding: { ...bound, min: 0, max: 5 } }), body({ key: 'f1', label: 'Roof fan', kind: 'fan', floorKey: 'up', roomKey: 'office' })],
    pipes: [pipe] };
};

const forbidden = { errors: [{ message: 'forbidden', extensions: { code: 'FORBIDDEN' } }] };
let server: { document: PlanDocument; stamp: number };
let equipmentWrites: boolean;
let saves: PlanDocument[];
let measuredAt: string;
/** The devices there are: their numbers, and what they last sent. */
let devices: Record<string, { id: string; sent: Record<string, number | string> }>;
let answerSave: (() => object | null) | undefined;
/** Holds back the answer to a search for devices. */
let slow: ((text: string) => Promise<void> | undefined) | undefined;
const building = () => ({ ...plan().building, updatedAt: `2026-12-20T10:00:0${server.stamp}Z` });
beforeEach(() => {
  server = { document: equipped(), stamp: 0 };
  h.authorities = ['*'];
  measuredAt = new Date().toISOString();
  devices = { motor: { id: '42', sent: { 'rpm.avg': 1450 } }, spare: { id: '43', sent: { flow: 3, mode: 'eco', amps: 7 } } };
  equipmentWrites = true; saves = []; answerSave = slow = undefined;
  setAuthTokenGetter(async () => 'ann');
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    if (url.includes('/pictures/')) return new Response(new Blob(['png'], { type: 'image/png' }));
    const { query, variables } = JSON.parse(init.body as string);
    if (query.includes('mutation')) {
      saves.push(JSON.parse(variables.document));
      if (!answerSave || answerSave() === null) server = { document: saves[saves.length - 1], stamp: server.stamp + 1 };
      if (answerSave && !answerSave()) throw new TypeError('no answer');
      return Response.json(answerSave?.() ?? { data: { saveBuildingDraft: building() } });
    }
    const row = ([token, { id }]: [string, { id: string }]) => ({ id, token, name: token === 'spare' ? 'Spare motor' : null });
    if (query.includes('devicesByToken(')) return Response.json({ data: { devicesByToken: Object.entries(devices).filter(([token]) => variables.tokens.includes(token)).map(row) } });
    if (query.includes('devices(')) await slow?.(variables.criteria?.nameContains ?? '');
    if (query.includes('devices(')) return Response.json({ data: { devices: { results: Object.entries(devices).map(row), pagination: { totalRecords: 2 } } } });
    if (query.includes('latestMeasurements(')) return Response.json({ data: { latestMeasurements: Object.entries(devices[variables.deviceToken]?.sent ?? {}).map(([name, value]) => ({ name, value: typeof value === 'number' ? value : null, textValue: typeof value === 'string' ? value : null, occurredTime: measuredAt })) } });
    if (query.includes('deviceMetricVocabulary(')) return Response.json({ data: { deviceMetricVocabulary: { metrics: [['amps', 'DOUBLE', 'A'], ['mode', 'STRING', null], ['volts', 'DOUBLE', 'V']].map(([metricKey, dataType, unit]) => ({ metricKey, dataType, unit, calculated: false })) } } });
    if (query.includes('buildingDraft(') && server.document.equipment && !h.authorities.some((right) => right === '*' || right.startsWith('location:'))) return Response.json(forbidden);
    return Response.json({ data: query.includes('buildingDraft(')
      ? { buildingDraft: { document: JSON.stringify(server.document), updatedAt: building().updatedAt, severalFloors: true, equipmentWrites } } : { buildingsByToken: [building()] } });
  }));
  URL.createObjectURL = vi.fn(() => 'blob:floor');
  URL.revokeObjectURL = vi.fn();
});
afterEach(() => { cleanup(); stopTenantWork(); setAuthTokenGetter(null); vi.unstubAllGlobals(); });

const show = () => render(<MemoryRouter initialEntries={['/buildings/hq/edit']}><ConfirmProvider><Routes><Route path="/buildings/:token/edit" element={<BuildingEditorPage />} /></Routes></ConfirmProvider></MemoryRouter>);
const tab = async (name: string) => fireEvent.mouseDown(await screen.findByRole('tab', { name }), { button: 0 });
const open = async () => { show(); await tab('Equipment'); };
const click = (name: string | RegExp) => fireEvent.click(screen.getByRole('button', { name }));
const field = (name: string) => screen.getByRole<HTMLInputElement>('spinbutton', { name });
const type = (name: string, value: string) => fireEvent.change(field(name), { target: { value } });
const toFloor = (name: RegExp) => fireEvent.click(screen.getByRole('radio', { name }));
const listed = () => within(screen.getByRole('list', { name: 'Equipment' })).getAllByRole('button').map((row) => row.textContent);
/** A click on the drawing, at a place of the ground floor. */
const at = (x: number, y: number) => {
  const canvas = screen.getByTestId('canvas');
  const [px, py] = toPixels({ originX: 40, originY: 640, metresPerPixel: 0.02, turnDegrees: 0 }, [x, y]);
  // The picture of 1000 by 700 fills the height of a drawing that was not measured: 720 by 480.
  const point = { button: 0, pointerId: 1, clientX: 360 + (px - 500) * (480 / 700), clientY: py * (480 / 700) };
  fireEvent.pointerDown(canvas, point); fireEvent.pointerUp(canvas, point);
};
const save = async () => { click('Save'); await screen.findByText(/^The draft is saved/); return saves[saves.length - 1]; };

it('new equipment is saved in version 3 with every floor, room, pipe and other equipment as it was', async () => {
  await open();
  click('Valve');
  expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Save' }).disabled).toBe(true);
  type('Right (m)', '12.0004'); type('Ahead (m)', '2'); type('Above the floor (m)', '1.5'); type('Turned to the right (°)', '30'); type('Width (m)', '0.5');
  expect(await save()).toEqual({ ...equipped(), equipment: [...equipped().equipment!, {
    key: expect.stringMatching(/^equipment-/), label: 'Valve 1', kind: 'valve', floorKey: 'g', roomKey: 'cold', base: [12, 2, 1.5], yawDegrees: 30, size: [0.5, 0.3, 0.4],
    binding: { metricKey: '', onAt: 1, thresholds: [], staleAfterSeconds: 180 },
  }] });
});

it('an edit keeps the device, the pipes and the other fields', async () => {
  await open();
  click(/^Feed pump/);
  type('Turned to the right (°)', '180');
  fireEvent.change(screen.getByRole('textbox'), { target: { value: ' Main pump ' } });
  const want = equipped();
  want.equipment![0] = body({ label: 'Main pump', yawDegrees: 180 });
  expect(await save()).toEqual(want);
});

it('each floor shows its own equipment, in the list and on the drawing', async () => {
  await open();
  const drawn = () => [...document.querySelectorAll('[data-mark]')].map((mark) => mark.getAttribute('data-mark')).sort();
  expect([listed(), drawn()]).toEqual([['Feed pumpPlant room', 'Buffer tankPlant room'], ['p1', 't1']]);
  toFloor(/First floor/);
  expect([listed(), drawn()]).toEqual([['Roof fanOffice'], ['f1']]);
});

it('what was entered for something not placed yet is still there after another floor and another tab', async () => {
  await open();
  click('Pump');
  type('Right (m)', '4');
  toFloor(/First floor/);
  expect(listed()).toHaveLength(1);
  await tab('Rooms');
  await tab('Equipment');
  toFloor(/Ground floor/);
  click(/^Pump 1.*Needs work/);
  expect([field('Right (m)').value, field('Ahead (m)').value]).toEqual(['4', '']);
});

it('a click on the drawing places it, another chooses, and only the move button moves it', async () => {
  await open();
  click('Fan');
  at(14, 4);
  expect(Number(field('Right (m)').value)).toBeCloseTo(14, 1);
  expect(screen.getByText('Fan 1 is in Cold store.')).toBeTruthy();
  at(2, 3);
  expect(screen.getByRole<HTMLInputElement>('textbox').value).toBe('Feed pump');
  expect(field('Right (m)').value).toBe('2');
  click('Move on the drawing');
  at(4, 6);
  expect(Number(field('Right (m)').value)).toBeCloseTo(4, 1);
  at(16, 7);
  expect(screen.queryByRole('textbox')).toBeNull();
});

it('it is turned once and clockwise, over a straight and over a turned picture', () => {
  const near = (points: readonly (readonly number[])[], want: number[][]) => points.forEach((point, i) => point.forEach((n, axis) => expect(n).toBeCloseTo(want[i][axis], 6)));
  const { ring, front } = footprint(body({ base: [10, 10, 0], size: [2, 4, 1], yawDegrees: 90 }));
  near([front, ...ring], [[12, 10], [8, 11], [8, 9], [12, 9], [12, 11]]);
  near([footprint(body({ base: [0, 0, 0], size: [2, 4, 1], yawDegrees: 30 })).front], [[1, Math.sqrt(3)]]);
  const lie = { originX: 0, originY: 0, metresPerPixel: 1, turnDegrees: 90 };
  near([toPixels(lie, footprint(body({ base: [0, 0, 0], size: [2, 4, 1], yawDegrees: 0 })).front)], [[-2, 0]]);
});

it('the drawing shows that outline', async () => {
  await open();
  const corners = document.querySelector('[data-mark=p1] [data-outline]')!.getAttribute('points')!.split(' ').map((p) => p.split(',').map(Number));
  const span = (axis: number) => Math.max(...corners.map((c) => c[axis])) - Math.min(...corners.map((c) => c[axis]));
  // One wide and two deep, turned by 90 degrees: twice as wide as high.
  expect(span(0) / span(1)).toBeCloseTo(2, 5);
});

it('equipment with a pipe goes only after a yes, and takes that pipe along', async () => {
  await open();
  click(/^Buffer tank/);
  click('Remove');
  const dialog = await screen.findByRole('dialog');
  expect(dialog.textContent).toMatch(/1 pipe is connected to “Buffer tank”.*Supply pipe/);
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  expect(screen.getByText('All changes are saved.')).toBeTruthy();
  click('Remove');
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Remove with pipes' }));
  await waitFor(() => expect(listed()).toEqual(['Feed pumpPlant room']));
  const want = equipped();
  expect(await save()).toEqual({ ...want, equipment: [want.equipment![0], want.equipment![2]], pipes: [] });
});

const pipeNamed = (name: RegExp) => fireEvent.click(within(screen.getByRole('list', { name: 'Pipes' })).getByRole('button', { name }));
/** Opens a closed choice with the keyboard and takes an option with it. */
const pick = async (field: RegExp, option: string) => {
  const box = screen.getByRole('combobox', { name: field });
  box.focus();
  fireEvent.keyDown(box, { key: 'Enter' });
  const item = await screen.findByRole('option', { name: option });
  item.focus();
  fireEvent.keyDown(item, { key: 'Enter' });
  await waitFor(() => expect(screen.queryByRole('option')).toBeNull());
};

it('a pipe is drawn with clicks, from a port over its bends to a port of something else, and saved beside all the rest', async () => {
  await open();
  click('Pipe');
  expect(saveButton().disabled).toBe(true);
  at(1, 3);
  expect(screen.getByText(/^The pipe starts here: Inlet of Feed pump\./)).toBeTruthy();
  // The second click of a double click means nothing else, however near or far that is.
  at(1, 3); at(2, 3);
  expect(screen.getAllByRole('status').map((said) => said.textContent)).toContain('Click the inlet or outlet where the pipe ends, or choose it in the list.');
  expect(saveButton().disabled).toBe(true);
  at(6.2, 3);
  expect(screen.getByText('The pipe ends here: Inlet of Buffer tank.')).toBeTruthy();
  click('Add bend');
  expect(saveButton().disabled).toBe(true);
  at(1, 6);
  expect(field('Bend 1, metres above the floor').value).toBe('1');
  click('Add bend');
  type('Bend 2, metres to the right', '6.00049'); type('Bend 2, metres ahead', '6'); type('Bend 2, metres above the floor', '2.5');
  type('Diameter (m)', '0.05');
  const sent = await save();
  expect(sent).toEqual({ ...equipped(), pipes: [pipe, {
    key: expect.stringMatching(/^pipe-/), label: 'Pipe 1', floorKey: 'g', diameter: 0.05, from: { equipmentKey: 'p1', port: 'in' }, to: { equipmentKey: 't1', port: 'in' },
    bends: [[expect.closeTo(1, 1), expect.closeTo(6, 1), 1], [6, 6, 2.5]], binding: { metricKey: '', onAt: 1, thresholds: [], staleAfterSeconds: 180 },
  }] });
});

it('the same without the drawing: ends from a list, the page says what is still missing, and a pipe back to its start is refused', async () => {
  await open();
  click('Pipe');
  const says = (text: RegExp) => expect(screen.getByText(new RegExp(`needs work before.*${text.source}`))).toBeTruthy();
  says(/where the pipe starts/);
  await pick(/^From/, 'Outlet of Buffer tank');
  says(/where the pipe ends/);
  await pick(/^To/, 'Inlet of Buffer tank');
  says(/two different pieces/);
  expect(saveButton().disabled).toBe(true);
  await pick(/^To/, 'Outlet of Feed pump');
  const added = (await save()).pipes![1];
  expect([added.from, added.to]).toEqual([{ equipmentKey: 't1', port: 'out' }, { equipmentKey: 'p1', port: 'out' }]);
});

it('a pipe is chosen on the drawing, edited and removed, and nothing else changes', async () => {
  await open();
  at(4.5, 3);
  expect(screen.getByRole<HTMLInputElement>('textbox').value).toBe('Supply pipe');
  click('Remove bend 1');
  type('Flows from', '0.5');
  expect((await save()).pipes).toEqual([{ ...pipe, bends: [], binding: { ...bound, onAt: 0.5 } }]);
  click('Remove');
  expect(await save()).toEqual({ ...equipped(), pipes: [] });
});

it('the ends of a pipe go along when its equipment is moved and turned', async () => {
  await open();
  const start = () => document.querySelector('[data-pipe=pipe-1] polyline')!.getAttribute('points')!.split(' ')[0].split(',').map(Number);
  const front = () => document.querySelector('[data-mark=p1] [data-outline]')!.getAttribute('points')!.split(' ').slice(2).map((p) => p.split(',').map(Number)).reduce((a, b) => [(a[0] + b[0]) / 2, (a[1] + b[1]) / 2]);
  const near = () => start().forEach((n, axis) => expect(n).toBeCloseTo(front()[axis], 1));
  near();
  const before = start();
  click(/^Feed pump/);
  type('Right (m)', '3'); type('Turned to the right (°)', '200');
  near();
  expect(start()).not.toEqual(before);
  // What is saved of the pipe names its equipment and no place of its own.
  expect((await save()).pipes).toEqual([pipe]);
});

it('a pipe without both ends stays when something else is removed, and goes with what it starts at', async () => {
  await open();
  click('Pipe');
  at(7, 3);
  click(/^Feed pump/);
  click('Remove');
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Remove with pipes' }));
  await waitFor(() => expect(listed()).toHaveLength(1));
  pipeNamed(/^Pipe 1/);
  expect(screen.getByRole('combobox', { name: /^From/ }).textContent).toBe('Outlet of Buffer tank');
  click(/^Buffer tank/);
  click('Remove');
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Remove with pipes' }));
  await waitFor(() => expect(screen.queryByRole('list')).toBeNull());
  expect((await save()).pipes).toEqual([]);
});

it('a pipe needs two pieces of equipment on its floor, and only those of its floor are offered', async () => {
  await open();
  toFloor(/First floor/);
  expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Pipe' }).disabled).toBe(true);
  expect(screen.getByText(/^A pipe joins two pieces of equipment on the same floor/)).toBeTruthy();
  expect(screen.queryByRole('list', { name: 'Pipes' })).toBeNull();
  toFloor(/Ground floor/);
  click('Pipe');
  fireEvent.keyDown(screen.getByRole('combobox', { name: /^From/ }), { key: 'Enter' });
  expect((await screen.findAllByRole('option')).map((option) => option.textContent)).toEqual(['Choose a port', 'Inlet of Feed pump', 'Outlet of Feed pump', 'Inlet of Buffer tank', 'Outlet of Buffer tank']);
});

it('when the server no longer finds the device of a pipe, the pipe is opened', async () => {
  await open();
  click(/^Feed pump/);
  type('Turned to the right (°)', '180');
  answerSave = () => ({ errors: [{ message: 'unknown device for pipe-1', extensions: { code: 'INVALID_VALUE' } }] });
  click('Save');
  expect(await screen.findByText(/the device linked to “Supply pipe” was deleted or replaced/)).toBeTruthy();
  answerSave = undefined;
  click('Remove link');
  expect((await save()).pipes![0].binding.device).toBeUndefined();
});

it('a port is where the server puts it', () => {
  // The numbers of TestPipeClockwiseYaw and TestPipeCollapsedSegment in building_pipes_test.go.
  const pump = body({ base: [1, 2, 1], size: [0.1, 10, 2], yawDegrees: 90 });
  expect([portPlace(pump, 'out'), portPlace(pump, 'in')]).toEqual([[6, 2, 2], [-4, 2, 2]]);
  expect(portPlace(body({ kind: 'valve', base: [3, 3, 0], size: [1, 2, 1], yawDegrees: 0 }), 'in')).toEqual([3, 2, 0.5]);
  const tank = body({ kind: 'tank', base: [6, 3, 0.2], size: [2, 2, 2], yawDegrees: 180 });
  expect([portPlace(tank, 'in'), portPlace(tank, 'out')]).toEqual([[6, 3, 2.2], [6, 2, 1.2]]);
  // Place and size are rounded before the port is, and half a millimetre goes away from zero.
  const straight = (y: number, depth: number) => portPlace(body({ base: [1, y, 0], size: [1, depth, 1], yawDegrees: 0 }), 'out')[1];
  expect([straight(1.5004, 1.0004), straight(-1, 0.101)]).toEqual([2, -0.95]);
});

it('rounds to the millimetre as the server does', () => {
  // What roundToScale of the server answers. 1.0005 times 1000 is a little less than 1000.5 in a float.
  const [given, want] = [[1.0005, -1.0005, -0.0005, 0.0004, -0.0004, 1e-7, 8.0245, -8.0245, 9999.9995, 1.6864999999999999], [1.001, -1.001, -0.001, 0, 0, 0, 8.025, -8.025, 10000, 1.686]];
  expect(given.map(mm)).toEqual(want);
  expect(mm(NaN)).toBeNaN();
});

it.each<[string, Partial<Pipe>, string | null]>([
  ['as it is', {}, null], ['straight', { bends: [] }, null], ['no start', { from: { equipmentKey: '', port: '' } }, 'pipe_from'], ['an end that is gone', { to: { equipmentKey: 'gone', port: 'in' } }, 'pipe_to'],
  ['an end on another floor', { to: { equipmentKey: 'f1', port: 'in' } }, 'pipe_to'], ['back to its start', { to: { equipmentKey: 'p1', port: 'in' } }, 'pipe_same'], ['no name', { label: ' ' }, 'pipe_label'],
  ['too thin', { diameter: 0.009 }, 'pipe_diameter'], ['too thick', { diameter: 1.001 }, 'pipe_diameter'], ['a bend without its height', { bends: [[4, 3, NaN]] }, 'pipe_bend'],
  ['too far from the zero point', { bends: [[10_000.1, 3, 1]] }, 'pipe_outside'], ['beside the picture', { bends: [[-0.9, 3, 1]] }, 'pipe_outside'], ['under the floor', { bends: [[4, 3, -0.001]] }, 'pipe_height'], ['through the ceiling', { bends: [[4, 3, 3.001]] }, 'pipe_height'],
  ['a bend on its start', { bends: [[3, 3, 1.0004]] }, 'pipe_twice'], ['two bends in one place', { bends: [[4, 3, 1], [4, 3, 1.0004]] }, 'pipe_twice'], ['straight up', { bends: [[4, 3, 1], [4, 3, 2]] }, null],
  ['no metric', { binding: { ...bound, metricKey: '' } }, 'equipment_metric'], ['the scale of a tank is not asked for', { binding: bound }, null],
])('says before saving what the server would refuse about a pipe: %s', (_, over, want) => {
  const [ground] = draft().floors;
  // Wide enough that only the distance counts for a bend out there.
  const wide = { ...ground, backdrop: { ...ground.backdrop, widthPx: (over.bends?.[0]?.[0] ?? 0) > 1000 ? 1e6 : 1000 } };
  expect(pipeProblem({ ...pipe, ...over }, wide, equipped().equipment!)).toBe(want);
});

it('a click on a pipe means the pipe, also close beside something small', async () => {
  // Drawn at 34 pixels a metre: seven pixels are 0.2 metres.
  server.document.equipment!.push(body({ key: 'v1', label: 'Bypass valve', kind: 'valve', base: [4.5, 3.2, 0], size: [0.1, 0.1, 0.1] }));
  await open();
  at(4.5, 3);
  expect(screen.getByRole<HTMLInputElement>('textbox').value).toBe('Supply pipe');
  at(4.5, 3.2);
  expect(screen.getByRole<HTMLInputElement>('textbox').value).toBe('Bypass valve');
  at(4.5, 3.35);
  expect(screen.getByRole<HTMLInputElement>('textbox').value).toBe('Bypass valve');
});

it('the pipe nearest to a point is meant, within reach', () => {
  const bodies = equipped().equipment!;
  expect(pipeAt([pipe], bodies, [5, 3.2], 0.2)?.key).toBe('pipe-1');
  expect(pipeAt([pipe], bodies, [5, 3.2], 0.1)).toBeUndefined();
  expect(pipeAt([{ ...pipe, bends: [[3, 3, 2]], to: { equipmentKey: '', port: '' } }], bodies, [3, 3], 0.1)?.key).toBe('pipe-1');
});

it('without equipment a plan keeps its version, also when something was placed and removed again', async () => {
  server.document = draft();
  await open();
  click('Tank');
  click('Remove');
  expect(await screen.findByText('All changes are saved.')).toBeTruthy();
  await tab('Rooms');
  click(/^Cold store/);
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Freezer' } });
  const sent = await save();
  expect([sent.schemaVersion, 'equipment' in sent]).toEqual([1, false]);
});

it('a floor takes its equipment along, and says so', async () => {
  await open();
  toFloor(/First floor/);
  await tab('Picture and scale');
  click('Remove floor');
  const dialog = await screen.findByRole('dialog');
  expect(dialog.textContent).toContain('1 piece of equipment on this floor is removed too');
  fireEvent.click(within(dialog).getByRole('button', { name: 'Remove floor' }));
  await waitFor(() => expect(screen.queryByRole('radio')).toBeNull());
  const sent = await save();
  expect([sent.schemaVersion, sent.equipment!.map(({ key }) => key), sent.pipes]).toEqual([3, ['p1', 't1'], [pipe]]);
});

it('what names a floor that is not there is not sent, so that it cannot hold up the plan', () => {
  const sent = trimmed({ ...equipped(), equipment: [body(), body({ key: 'x', floorKey: 'gone' })], pipes: [pipe, { ...pipe, key: 'left', floorKey: 'gone' }] });
  expect([sent.equipment!.map(({ key }) => key), sent.pipes]).toEqual([['p1'], [pipe]]);
  // Nor is it counted: it goes with its floor at once.
  const begun = newPipe('Pipe 1', { ...draft().floors[0], key: 'gone' });
  const work = { plan: { ...equipped(), pipes: [pipe, begun] }, saved: equipped() } as unknown as PlanWork;
  expect(withEquipment(work, (all) => all).plan.pipes).toEqual([pipe]);
});

it('a pipe that was only begun goes with its floor too', async () => {
  server.document.equipment!.push(body({ key: 'f2', label: 'Roof pump', floorKey: 'up', roomKey: 'office', base: [6, 3, 0] }));
  await open();
  toFloor(/First floor/);
  click('Pipe');
  await tab('Picture and scale');
  click('Remove floor');
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Remove floor' }));
  await waitFor(() => expect(screen.queryByRole('radio')).toBeNull());
  expect((await save()).pipes).toEqual([pipe]);
});

it('where the server takes no equipment none is offered, and a plan that has some says why it cannot be changed', async () => {
  equipmentWrites = false;
  server.document = draft();
  show();
  expect(await screen.findByRole('tab', { name: 'Rooms' })).toBeTruthy();
  expect(screen.queryByRole('tab', { name: 'Equipment' })).toBeNull();
  cleanup(); stopTenantWork();
  server.document = equipped();
  show();
  expect(await screen.findByText(/^Plans with equipment are switched off on this instance/)).toBeTruthy();
  expect(screen.queryByRole('tab', { name: 'Equipment' })).toBeNull();
  for (const name of ['Picture and scale', 'Rooms']) expect(screen.getByRole<HTMLButtonElement>('tab', { name }).disabled).toBe(true);
});

it('without the right to read positions no equipment is offered, and a plan with some says which right is missing', async () => {
  h.authorities = ['device:read', 'device:write'];
  const { unmount } = show();
  expect(await screen.findByText(/^This plan contains equipment.*right to read installed positions/)).toBeTruthy();
  unmount();
  server.document = draft();
  show();
  fireEvent.click(await screen.findByRole('button', { name: /^Cold store/ }));
  expect(screen.queryByRole('tab', { name: 'Equipment' })).toBeNull();
  // Meanwhile someone else placed equipment: this draft must not go over it.
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Freezer' } });
  answerSave = () => forbidden;
  click('Save');
  expect(await screen.findByText(/^This plan contains equipment/)).toBeTruthy();
  cleanup(); stopTenantWork();
  h.authorities.push('location:read');
  show();
  expect(await screen.findByRole('tab', { name: 'Equipment' })).toBeTruthy();
});

it('the reason of the server names the equipment as the person does, and a lost answer is no conflict', async () => {
  await open();
  click(/^Buffer tank/);
  type('Above the floor (m)', '0.25');
  answerSave = () => ({ errors: [{ message: 'equipment t1: tank requires min < max', extensions: { code: 'INVALID_VALUE' } }] });
  click('Save');
  expect(await screen.findByText(/It says: equipment “Buffer tank”: tank requires/)).toBeTruthy();
  answerSave = () => null;
  expect((await save()).equipment![1].base[2]).toBe(0.25);
});

const choose = async (field: RegExp, option: RegExp) => {
  await waitFor(() => expect(screen.getByRole<HTMLButtonElement>('button', { name: field }).disabled).toBe(false));
  click(field);
  const list = within(await screen.findByRole('dialog'));
  fireEvent.click(await list.findByRole('button', { name: option }));
};
const saveButton = () => screen.getByRole<HTMLButtonElement>('button', { name: 'Save' });

/** Assert the actual SVG paint, independently of the words beside it. */
const preview = (name: RegExp) => screen.getByRole('group', { name });
const last = /^Last reading/;
const sample = /^Sample state/;
const symbol = (name: RegExp, kind = 'pump') => preview(name).querySelector(`svg[data-symbol="${kind}"]`);
const state = (name: RegExp) => symbol(name)?.getAttribute('data-state');

it('the preview follows the selected metric even when another number comes first', async () => {
  devices.motor.sent = { amps: 0, 'rpm.avg': 2 };
  await open();
  click(/^Feed pump/);
  await waitFor(() => expect(state(last)).toBe('running'));
  type('Sample value', '9');
  await choose(/^Metric/, /^amps/);
  expect(preview(last).textContent).toContain('Last reading 0 A');
  expect(field('Sample value · A').value).toBe('');
  expect(state(last)).toBe('stopped');
  await choose(/^Metric/, /^volts/);
  expect(preview(last).textContent).toContain('No numeric reading');
  expect(state(last)).toBe('unknown');
});

it('the preview changes colour as the limit moves across the reading', async () => {
  devices.motor.sent = { 'rpm.avg': 5 };
  server.document.equipment![0].binding = { ...bound, thresholds: [{ value: 5, level: 'major' }] };
  await open();
  click(/^Feed pump/);
  await screen.findByRole('group', { name: 'Last reading 5' });
  expect(state(last)).toBe('fault');
  type('Limit 1, from', '6');
  expect(state(last)).toBe('running');
  type('On from', '6');
  expect(state(last)).toBe('stopped');
  type('Limit 1, from', '5');
  expect(state(last)).toBe('fault');
});

it('the sample shows each severity at its boundary, including limits entered out of order', async () => {
  const thresholds: Binding['thresholds'] = [
    { value: 5, level: 'critical' }, { value: 2, level: 'warning' }, { value: 3, level: 'minor' }, { value: 4, level: 'major' }, { value: 1, level: 'normal' },
  ];
  server.document.equipment![0].binding = { ...bound, thresholds };
  await open();
  click(/^Feed pump/);
  click('Add limit');
  type('Limit 6, from', '-1');
  for (const [value, level, colour] of [
    ['0', 'Warning', 'stopped'], ['1', 'Normal', 'running'], ['2', 'Warning', 'running'],
    ['3', 'Minor', 'running'], ['4', 'Major', 'fault'], ['5', 'Critical', 'fault'],
  ]) {
    type('Sample value', value);
    expect(state(sample)).toBe(colour);
    expect(preview(sample).textContent).toContain(level);
  }
  type('Limit 6, from', '5');
  expect(screen.queryByRole('group', { name: sample })).toBeNull();
  type('Limit 6, from', '');
  expect(screen.queryByRole('group', { name: sample })).toBeNull();
});

it('an old reading loses its colour and changing the age setting rechecks the same reading', async () => {
  measuredAt = new Date(Date.now() - 90_000).toISOString();
  devices.motor.sent = { 'rpm.avg': 2 };
  await open();
  click(/^Feed pump/);
  await screen.findByRole('group', { name: 'Last reading 2' });
  expect(preview(last).textContent).toContain('Out of date');
  expect(state(last)).toBe('unknown');
  type('Out of date after (s)', '120');
  expect(state(last)).toBe('running');
  type('Out of date after (s)', '60');
  expect(state(last)).toBe('unknown');
});

it('the last reading expires while the editor stays open and the sample keeps its own state', async () => {
  await open();
  click(/^Feed pump/);
  await screen.findByText(/^Last reading [1-9]/);
  vi.useFakeTimers({ now: Date.parse(measuredAt) });
  try {
    type('Out of date after (s)', '120');
    type('Sample value', '0');
    expect(state(last)).toBe('running');
    act(() => { vi.advanceTimersByTime(120_001); });
    expect(state(last)).toBe('unknown');
    expect(preview(last).textContent).toContain('Out of date');
    expect(state(sample)).toBe('stopped');
  } finally {
    vi.useRealTimers();
  }
});

it('a person without state access can try samples without requesting measurements', async () => {
  h.authorities = ['device:read', 'device:write', 'location:read'];
  await open();
  click(/^Feed pump/);
  expect(await screen.findByText('Reading withheld')).toBeTruthy();
  type('Sample value', '2');
  expect(state(sample)).toBe('running');
  expect(vi.mocked(fetch).mock.calls.some(([, init]) => String(init?.body).includes('latestMeasurements('))).toBe(false);
});

it('a sample works without a reading and never enters the saved draft', async () => {
  devices.motor.sent = { amps: 77 };
  await open();
  click(/^Feed pump/);
  await screen.findByText('No numeric reading');
  expect(state(last)).toBe('unknown');
  type('Sample value', '0');
  expect(state(sample)).toBe('stopped');
  expect(state(last)).toBe('unknown');
  expect(saveButton().disabled).toBe(true);
  type('Sample value', '');
  expect(screen.queryByRole('group', { name: sample })).toBeNull();
  type('On from', '2');
  type('Sample value', '123.456');
  expect(state(sample)).toBe('running');
  const expected = equipped();
  expected.equipment![0].binding = { ...bound, onAt: 2 };
  expect(await save()).toEqual(expected);
});

it('the sample follows the scale of a tank and the direction of a pipe', async () => {
  await open();
  click(/^Buffer tank/);
  type('Sample value', '2.5');
  expect(preview(sample).textContent).toContain('50% full');
  expect(symbol(sample, 'tank')?.querySelector('[data-liquid]')).toBeTruthy();
  type('Full at', '10');
  expect(preview(sample).textContent).toContain('25% full');
  pipeNamed(/^Supply pipe/);
  expect(field('Sample value').value).toBe('');
  type('Sample value', '-2');
  expect(symbol(sample, 'pipe')?.getAttribute('data-flow')).toBe('reverse');
  expect(preview(sample).textContent).toContain('Flowing in reverse');
});

it('a linked device has no metric until someone chooses one, and the page says that it is missing', async () => {
  server.document.equipment![0].binding = newEquipment('pump', '', draft().floors[0]).binding;
  await open();
  click(/^Feed pump/);
  await choose(/^Device/, /Spare motor/);
  expect(await screen.findByRole('button', { name: 'Metric Choose a metric' })).toBeTruthy();
  expect(screen.getByText(/^“Feed pump, Ground floor” needs work.*Choose which metric of the device is shown/)).toBeTruthy();
  expect(saveButton().disabled).toBe(true);
  await waitFor(() => expect(screen.getByRole<HTMLButtonElement>('button', { name: /^Metric/ }).disabled).toBe(false));
  click(/^Metric/);
  const offered = within(await screen.findByRole('dialog')).getAllByRole('button').map((option) => option.textContent);
  // Declared or sent, but never one that is text.
  expect(offered).toEqual(['ampsLast reading 7 A', 'flowLast reading 3', 'voltsV']);
  expect(saveButton().disabled).toBe(true);
  fireEvent.click(screen.getByRole('button', { name: /^flow/ }));
  expect((await save()).equipment![0].binding).toEqual({ device: { id: '43', token: 'spare' }, metricKey: 'flow', onAt: 1, thresholds: [], staleAfterSeconds: 180 });
});

it('the late answer to an older search changes nothing about the device that is offered', async () => {
  await open();
  click(/^Feed pump/);
  let answer = () => {};
  slow = (text) => (text ? undefined : new Promise((resolve) => { answer = resolve; }));
  click(/^Device/);
  const list = within(await screen.findByRole('dialog'));
  fireEvent.change(list.getByRole('textbox'), { target: { value: 'spare' } });
  const row = await list.findByRole('button', { name: /Spare motor/ });
  devices.spare.id = '77';
  answer();
  await new Promise((resolve) => { setTimeout(resolve, 50); });
  devices.spare.id = '43';
  fireEvent.click(row);
  await choose(/^Metric/, /^flow/);
  expect((await save()).equipment![0].binding.device).toEqual({ id: '43', token: 'spare' });
});

it('a metric whose name the server would refuse is not offered', async () => {
  const long = '气'.repeat(128);
  devices.motor.sent = { [long]: 1, [`${long}x`]: 2 };
  await open();
  click(/^Feed pump/);
  await waitFor(() => expect(screen.getByRole<HTMLButtonElement>('button', { name: /^Metric/ }).disabled).toBe(false));
  click(/^Metric/);
  const offered = within(await screen.findByRole('dialog')).getAllByRole('button').map((option) => option.textContent!);
  expect(offered.filter((text) => text.startsWith('气'))).toEqual([`${long}Last reading 1`]);
});

it('another device asks for its metric again and keeps the limits; the settings are saved in rising order', async () => {
  await open();
  click(/^Buffer tank/);
  await choose(/^Device/, /Spare motor/);
  expect(await screen.findByRole('button', { name: 'Metric Choose a metric' })).toBeTruthy();
  await choose(/^Metric/, /^amps/);
  type('Full at', '12.5'); type('Out of date after (s)', '600');
  click('Add limit');
  expect(saveButton().disabled).toBe(true);
  type('Limit 2, from', '3');
  expect(saveButton().disabled).toBe(true);
  type('Limit 2, from', '-1');
  expect((await save()).equipment![1].binding).toEqual({ device: { id: '43', token: 'spare' }, metricKey: 'amps', onAt: 1, thresholds: [{ value: -1, level: 'warning' }, { value: 3, level: 'warning' }], staleAfterSeconds: 600, min: 0, max: 12.5 });
});

it('a device that was deleted or replaced under the same ID can be unlinked', async () => {
  devices.motor.id = '77';
  await open();
  click(/^Feed pump/);
  expect(await screen.findByText(/^The linked device motor was deleted or replaced/)).toBeTruthy();
  click('Remove link');
  expect((await save()).equipment![0].binding).toEqual({ metricKey: '', onAt: 1, thresholds: bound.thresholds, staleAfterSeconds: 60 });
});

it('when the server no longer finds a device, its equipment is opened on its floor with the way to unlink it', async () => {
  await open();
  click(/^Feed pump/);
  type('Turned to the right (°)', '180');
  answerSave = () => ({ errors: [{ message: 'unknown device for f1', extensions: { code: 'INVALID_VALUE' } }] });
  click('Save');
  expect(await screen.findByText(/the device linked to “Roof fan” was deleted or replaced/)).toBeTruthy();
  expect(screen.getByRole<HTMLInputElement>('textbox').value).toBe('Roof fan');
  answerSave = undefined;
  click('Remove link');
  expect((await save()).equipment![2].binding.device).toBeUndefined();
});

it.each<[string, Kind, Partial<Binding>, string | null]>([
  ['as it is', 'pump', {}, null], ['no metric', 'pump', { metricKey: ' ' }, 'metric'], ['no device', 'tank', { device: undefined, metricKey: '' }, null],
  ['a long name for a metric', 'pump', { metricKey: 'm'.repeat(129) }, 'metric'], ['a tank without a scale', 'tank', {}, 'scale'], ['an upside-down scale', 'tank', { min: 5, max: 5 }, 'scale'], ['a scale', 'tank', { min: -1, max: 5 }, null],
  ['no value to be on from', 'fan', { onAt: NaN }, 'onAt'], ['too short', 'fan', { staleAfterSeconds: 59 }, 'stale'], ['half a second', 'fan', { staleAfterSeconds: 60.5 }, 'stale'], ['too long', 'fan', { staleAfterSeconds: 86401 }, 'stale'],
  ['one limit twice', 'pump', { thresholds: [{ value: 1, level: 'minor' }, { value: 1, level: 'major' }] }, 'limits'], ['an empty limit', 'pump', { thresholds: [{ value: NaN, level: 'minor' }] }, 'limits'],
])('says before saving what the server would refuse about the device: %s', (_, kind, over, want) => {
  expect(bindingProblem(kind, { ...bound, ...over })).toBe(want);
});

it('unlinking drops half a scale and what the server would refuse, and keeps all the rest', () => {
  const { device: _, ...left } = { ...bound, metricKey: '' };
  expect(unlinked('tank', { ...bound, min: 0 })).toEqual(left);
  expect(unlinked('tank', { ...bound, min: 0, max: 5 })).toEqual({ ...left, min: 0, max: 5 });
  const thresholds = [...bound.thresholds, { value: NaN, level: 'minor' as const }, { value: 3, level: 'major' as const }];
  expect(unlinked('fan', { ...bound, thresholds })).toEqual(left);
  expect(unlinked('fan', { ...bound, onAt: NaN, staleAfterSeconds: 5 })).toEqual({ ...left, onAt: 1, staleAfterSeconds: 180 });
});

it('no more than 200 can be placed', async () => {
  server.document.equipment = Array.from({ length: 199 }, (_, i) => body({ key: `p${i}`, label: `Pump ${i + 1}` }));
  server.document.pipes = [];
  await open();
  click('Pump');
  expect(screen.getByRole<HTMLInputElement>('textbox').value).toBe('Pump 200');
  expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Pump' }).disabled).toBe(true);
  expect(screen.getByText(/has 200 pieces of equipment/)).toBeTruthy();
});

it.each<[string, Partial<Equipment>, string | null]>([
  ['on the wall, up to the ceiling', { base: [10, 8, 2], size: [0.1, 10, 1] }, null],
  ['no place', { base: [NaN, 3, 0] }, 'place'], ['no name', { label: ' ' }, 'label'], ['too thin', { size: [0.099, 1, 1] }, 'size'], ['too deep', { size: [1, 10.001, 1] }, 'size'],
  ['a missing side', { size: [1, NaN, 1] }, 'size'], ['a whole turn', { yawDegrees: 360 }, 'direction'], ['a turn back', { yawDegrees: -1 }, 'direction'],
  ['under the floor', { base: [2, 3, -0.001] }, 'up'], ['no height above the floor', { base: [2, 3, NaN] }, 'up'], ['over the ceiling', { base: [2, 3, 2.001] }, 'high'], ['in no room', { base: [2, 8.001, 0] }, 'room'],
])('says before saving what the server would refuse: %s', (_, over, want) => {
  expect(equipmentProblem(body(over), draft().floors[0])).toBe(want);
});

it('new equipment fits under a low ceiling, and a small one is found under a large one', () => {
  expect(newEquipment('tank', 'Tank 1', { ...draft().floors[0], height: 1.2 }).size[2]).toBe(1.2);
  const [large, small] = [body({ key: 'large', size: [6, 6, 1] }), body({ key: 'small', size: [0.2, 0.2, 1] })];
  expect(equipmentAt([large, small], [2, 3], 0)?.key).toBe('small');
  expect(equipmentAt([small], [2.3, 3], 0.4)?.key).toBe('small');
  expect(equipmentAt([small], [2.3, 3], 0.1)).toBeUndefined();
});
