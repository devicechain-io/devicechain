// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Equipment in the editor, over a faked service that keeps one draft.
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { setAuthTokenGetter } from '@devicechain/client';

const h = vi.hoisted(() => ({ authorities: ['*'] }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: { username: 'ann', authorities: h.authorities, scopeAnchors: [] }, isAuthenticated: true }) }));

import { stopTenantWork } from '@/auth/tenantSession';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import BuildingEditorPage from './BuildingEditorPage';
import { equipmentAt, equipmentProblem, footprint, newEquipment, type Equipment } from './equipment';
import { draft, plan } from './fixtures.testutil';
import type { PlanDocument } from './plan-document';
import { toPixels } from './transform';

const bound = { device: { id: '42', token: 'motor' }, metricKey: 'rpm.avg', onAt: 1, thresholds: [{ value: 3, level: 'warning' }], staleAfterSeconds: 60 };
const body = (over: Partial<Equipment> = {}): Equipment => ({ key: 'p1', label: 'Feed pump', kind: 'pump', floorKey: 'g', roomKey: 'plant', base: [2, 3, 0.5], yawDegrees: 90, size: [1, 2, 1], binding: bound, ...over });
const pipe = { key: 'pipe-1', label: 'Supply pipe', floorKey: 'g', diameter: 0.1, from: { equipmentKey: 'p1', port: 'out' }, to: { equipmentKey: 't1', port: 'in' }, bends: [[4, 3, 1]], binding: bound };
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
let answerSave: (() => object | null) | undefined;
const building = () => ({ ...plan().building, updatedAt: `2026-12-20T10:00:0${server.stamp}Z` });
beforeEach(() => {
  server = { document: equipped(), stamp: 0 };
  h.authorities = ['*'];
  equipmentWrites = true; saves = []; answerSave = undefined;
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
  const canvas = screen.getByTestId('canvas');
  const at = (x: number, y: number) => {
    const [px, py] = toPixels({ originX: 40, originY: 640, metresPerPixel: 0.02, turnDegrees: 0 }, [x, y]);
    // The picture of 1000 by 700 fills the height of a drawing that was not measured: 720 by 480.
    const point = { button: 0, pointerId: 1, clientX: 360 + (px - 500) * (480 / 700), clientY: py * (480 / 700) };
    fireEvent.pointerDown(canvas, point); fireEvent.pointerUp(canvas, point);
  };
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
