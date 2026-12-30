// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/// <reference types="node" />

import { readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';
import type { FileAnswer, Space } from './read-file';
import type { Taken } from './compare';
import { heightsFrom, plainLandmarks, previewOf, withRooms, type Landmark, type Preview } from './preview';
import { draft } from '../fixtures.testutil';
import { newPlan, type PlanDocument } from '../plan-document';
import type { Point } from '../transform';

const STOREYS = [
  { id: null, name: 'Basement', elevation: 96.5, building: '3cUkl32yn9qRSPvBJVyWw5' },
  { id: null, name: 'Ground', elevation: 100, building: '3cUkl32yn9qRSPvBJVyWw5' },
  { id: null, name: 'First', elevation: 103.2, building: '3cUkl32yn9qRSPvBJVyWw5' },
  { id: null, name: 'Roof', elevation: null, building: null },
];
const room = (outline: Point[], change: Partial<Space> = {}): Space => ({
  id: null, number: '101', name: null, storey: 1, place: null, outline, height: 2.7, problem: null, ...change,
});
const square = (x: number, y: number, side = 4): Point[] => [[x, y], [x + side, y], [x + side, y + side], [x, y + side]];
/** Each room has an ID of its own, unless the test says one. */
const found = (...spaces: Space[]): FileAnswer => ({ schema: 'IFC4', storeys: STOREYS, spaces: spaces.map((space, i) => ({ ...space, id: space.id ?? String(i).padStart(22, '0') })) });
const BUILDING = 'ifc-e67aebc30bcc49d1b719e4b4dff20e85';
const EMPTY = newPlan({ id: '91', token: 'site', revision: 2, latitude: 51.1, longitude: -1, elevationMeters: 45.25, yawDegrees: 20 } as Parameters<typeof newPlan>[0], 'Ground');
/** The file's metres are the plan's. */
const SAME: [Landmark, Landmark] = [{ file: [0, 0], plan: [0, 0] }, { file: [10, 0], plan: [10, 0] }];
const preview = (spaces: Space[], marks = SAME) => previewOf(found(...spaces), 1, marks, EMPTY)!;

describe('previewOf', () => {
  it('turns and moves the file onto the two landmarks, and rounds once to millimetres', () => {
    // The file's point (10, 20) is at (1, 2), and its x runs along the plan's y.
    const marks: [Landmark, Landmark] = [{ file: [10, 20], plan: [1, 2] }, { file: [14, 20], plan: [1, 6.25] }];
    const { rooms, misfit } = preview([room([[10, 20], [12.0004, 20], [12.0004, 21.0006]])], marks);
    expect(rooms).toEqual([{ space: 0, key: `${BUILDING}-${'0'.repeat(32)}`, name: '101', polygon: [[1, 2], [1, 4], [-0.001, 4]] }]);
    expect(misfit).toBeCloseTo(0.25, 9);
  });

  it.each([
    ['the same place in the file', [{ file: [1, 1], plan: [0, 0] }, { file: [1, 1], plan: [5, 0] }]],
    ['the same place in the plan', [{ file: [0, 0], plan: [1, 1] }, { file: [5, 0], plan: [1, 1] }]],
    ['no number', [{ file: [0, 0], plan: [0, 0] }, { file: [Number.NaN, 0], plan: [5, 0] }]],
  ] as [string, [Landmark, Landmark]][])('is null for landmarks of %s', (_, marks) => {
    expect(previewOf(found(), 1, marks, EMPTY)).toBeNull();
  });

  it('counts each storey from the chosen ground, once', () => {
    expect(heightsFrom(STOREYS, 1)).toEqual([-3.5, 0, 3.2, null]);
    expect(previewOf(found(), 4, SAME, EMPTY)).toBeNull();
  });

  it('proposes the rooms of the ground storey alone, and says which have none it can tell', () => {
    const { rooms, rejected } = preview([
      room(square(0, 0), { name: '  Hall ', number: '1' }),
      room(square(10, 0), { storey: 0 }),
      room(square(20, 0), { storey: null }),
      room([], { outline: null, height: null, problem: 'holes' }),
      room(square(30, 0), { number: ' ', name: '' }),
      room([], { storey: 2, outline: null, height: null, problem: 'curves' }),
    ]);
    expect(rooms.map(({ space, name }) => [space, name])).toEqual([[0, 'Hall']]);
    expect(rejected).toEqual([{ space: 2, reason: 'storey' }, { space: 3, reason: 'holes' }, { space: 4, reason: 'unnamed' }]);
  });

  it('keeps rooms that share a wall, and refuses the later of two that overlap', () => {
    const { rooms, rejected } = preview([room(square(0, 0)), room(square(4, 0)), room(square(2, 2)), room(square(0, 4)), room(square(1, 1, 1))]);
    expect(rooms.map(({ space }) => space)).toEqual([0, 1, 3]);
    expect(rejected).toEqual([{ space: 2, reason: 'overlaps' }, { space: 4, reason: 'overlaps' }]);
  });

  // Each wall crosses the other room's at one of its corners, and no corner or middle of a wall is inside.
  it('refuses rooms that cross only at their corners', () => {
    const one: Point[] = [[-6, -1], [2, -1], [8, -1], [8, 1], [4, 1], [-6, 1]];
    const two: Point[] = [[2, -4], [4, -4], [4, -1], [4, 4], [2, 4], [2, 1]];
    expect(preview([room(one), room(two)]).rejected).toEqual([{ space: 1, reason: 'overlaps' }]);
  });

  it('counts the room text in the bytes the server would write', () => {
    const corners = (i: number): Point[] => Array.from({ length: 16 }, (_, k) =>
      [(i % 50) * 10 + 4 * Math.cos((2 * Math.PI * k) / 16), Math.floor(i / 50) * 10 + 4 * Math.sin((2 * Math.PI * k) / 16)]);
    for (const [name, bytes] of [['界'.repeat(128), 3], ['<'.repeat(128), 6]] as const) {
      const { rooms, rejected } = preview(Array.from({ length: 2000 }, (_, i) => room(corners(i), { number: name })));
      const written = rooms.reduce((all, { key, polygon }) => all + key.length + 128 * bytes + JSON.stringify(polygon).length, 0);
      expect(written).toBeLessThan(1_048_576);
      expect(written).toBeGreaterThan(750_000);
      expect(new Set(rejected.map(({ reason }) => reason))).toEqual(new Set(['budget']));
    }
  });

  it('proposes no room higher than a floor may be', () => {
    const { rooms, rejected, height } = preview([room(square(0, 0)), room(square(10, 0), { height: 12_000 })]);
    expect(rooms.map(({ space }) => space)).toEqual([0]);
    expect(rejected).toEqual([{ space: 1, reason: 'outside' }]);
    expect(height).toBe(2.7);
  });

  it('keeps a room that overlaps only one that is left out', () => {
    const { rooms, rejected } = preview([room(square(0, 0)), room(square(3, 0)), room(square(6, 0)), room(square(9, 0))]);
    expect(rooms.map(({ space }) => space)).toEqual([0, 2]);
    expect(rejected).toEqual([{ space: 1, reason: 'overlaps' }, { space: 3, reason: 'overlaps' }]);
  });

  it('keeps a room that fills the notch of another', () => {
    const ell: Point[] = [[0, 0], [6, 0], [6, 2], [2, 2], [2, 6], [0, 6]];
    expect(preview([room(ell), room(square(2, 2))]).rejected).toEqual([]);
  });

  it('looks at an outline as it is after rounding', () => {
    // As written the notch stops 0.4 mm short of the wall; in millimetres it touches it.
    const notched: Point[] = [[0, 0], [2, 0], [2, 2], [1, 0.0004], [0, 2]];
    expect(preview([room(notched)]).rejected).toEqual([{ space: 0, reason: 'crosses' }]);
  });

  it('takes 64 corners and no more, and none further than 10 km from the origin', () => {
    const circle = (corners: number, at: number): Point[] => Array.from({ length: corners }, (_, i) =>
      [at + 4 * Math.cos((2 * Math.PI * i) / corners), 4 * Math.sin((2 * Math.PI * i) / corners)]);
    const { rooms, rejected } = preview([room(circle(64, 0)), room(circle(65, 100)), room(square(10_000, 0))]);
    expect(rooms.map(({ space }) => space)).toEqual([0]);
    expect(rejected).toEqual([{ space: 1, reason: 'many' }, { space: 2, reason: 'outside' }]);
  });

  it('proposes 2,000 rooms at most', () => {
    const { rooms, rejected } = preview(Array.from({ length: 2001 }, (_, i) => room(square((i % 50) * 5, Math.floor(i / 50) * 5))));
    expect(rooms).toHaveLength(2000);
    expect(rejected).toEqual([{ space: 2000, reason: 'budget' }]);
  });

  it('fits a picture-less backdrop around the origin and the rooms', () => {
    const { backdrop, height } = preview([room(square(10, -20), { height: 2.4 }), room(square(20, 30), { height: 3.1 })]);
    const { pictureToken, widthPx, heightPx, origin, metresPerPixel: scale, turnDegrees } = backdrop;
    expect([pictureToken, turnDegrees]).toEqual(['no-picture', 0]);
    // What it covers, as the server works it out: the origin and every room, with a metre to spare.
    const [left, right, bottom, top] = [-origin[0] * scale, (widthPx - origin[0]) * scale, (origin[1] - heightPx) * scale, origin[1] * scale];
    expect([left, right, bottom, top].map(Math.round)).toEqual([-1, 25, -21, 35]);
    expect(widthPx * heightPx).toBeLessThanOrEqual(40_000_000);
    expect(height).toBe(3.1);
    const wide = preview([room(square(-7000, -7000)), room(square(6900, 6900))]).backdrop;
    expect(wide.widthPx * wide.heightPx).toBeLessThanOrEqual(40_000_000);
  });

  it('keeps the picture a floor already has, and refuses what lies beside it', () => {
    const drawn = { pictureToken: 'pic', widthPx: 100, heightPx: 100, origin: [0, 100] as Point, metresPerPixel: 0.1, turnDegrees: 0 };
    const withDrawn = { ...EMPTY, floors: [{ ...EMPTY.floors[0], backdrop: drawn }] };
    const { backdrop, rooms, rejected } = previewOf(found(room(square(0, 0)), room(square(8, 0))), 1, SAME, withDrawn)!;
    expect(backdrop).toBe(drawn);
    expect(rooms.map(({ space }) => space)).toEqual([0]);
    expect(rejected).toEqual([{ space: 1, reason: 'outside' }]);
  });

  // The server's model tests decode this very document.
  it('gives a plan the server accepts', () => {
    const proposed = preview([
      room(square(0, 0), { number: 'Hall' }),
      room([[4, 0], [9, 0], [9, 2], [6, 2], [6, 4], [4, 4]], { number: 'Ell' }),
      room([[6, 2], [9, 2], [9, 4], [6, 4]], { number: 'Store' }),
    ], [{ file: [0, 0], plan: [2, 1] }, { file: [10, 0], plan: [10.660254, 6] }]);
    expect(proposed.rooms).toHaveLength(3);
    const fixture = path.resolve(import.meta.dirname, '../../../../../../../backend/services/device-management/model/testdata/ifc-plan.json');
    expect(withRooms(EMPTY, proposed)).toEqual(JSON.parse(readFileSync(fixture, 'utf8')));
  });

  it('proposes a height only where nobody chose one, and none that a floor cannot have', () => {
    const height = (high: number, plan = EMPTY) => previewOf(found(room(square(0, 0), { height: high })), 1, SAME, plan)!.height;
    expect([height(2.7), height(0.05), height(2.7, { ...EMPTY, floors: [{ ...EMPTY.floors[0], height: 4.5 }] })]).toEqual([2.7, null, null]);
    expect(withRooms(EMPTY, preview([room(square(0, 0), { height: 0.05 })])).floors[0].height).toBe(3);
  });

  it('gives up on rooms that lie over each other without end, and says so, but not on many that do not', () => {
    // Long rooms with 64 corners side by side, all aslant, so that every one's bounds cross all others'.
    const long = (i: number): Point[] => {
      const side = (at: number) => Array.from({ length: 32 }, (_, k): Point => [i * 2 + at + (k * 2000) / 31 + (k % 2) * 0.3, (k * 2000) / 31]);
      return [...side(0), ...side(1).reverse()];
    };
    const many = (twice: number) => preview(Array.from({ length: 1000 }, (_, i) => room(long(i < 1000 - twice ? i : (i - 1000 + twice) * 9))));
    expect(many(0).rejected.filter(({ reason }) => reason !== 'budget')).toEqual([]);
    const { rooms, rejected } = many(100);
    expect(rooms.length).toBeGreaterThan(0);
    expect(rejected.some(({ reason }) => reason === 'unchecked')).toBe(true);
  }, 20_000);

  it('refuses a room without an ID of its own, and one that is on another floor', () => {
    const twice = '2aaaaaaaaaaaaaaaaaaa00';
    const before = withRooms(EMPTY, preview([room(square(0, 0))]));
    const nowhere = { ...found(room(square(30, 0))), storeys: STOREYS.map((storey) => ({ ...storey, building: null })) };
    const { rooms, rejected } = previewOf(found(room(square(0, 0)), room(square(10, 0), { id: twice }), room(square(20, 0), { id: twice, storey: 0 })), 1, SAME, before)!;
    expect(rooms).toEqual([]);
    expect(rejected).toEqual([{ space: 1, reason: 'unidentified' }]);
    const above = { ...EMPTY, floors: [EMPTY.floors[0], { ...before.floors[0], key: 'up', order: 1 }] };
    expect(previewOf(found(room(square(0, 0))), 1, SAME, above)!.rejected).toEqual([{ space: 0, reason: 'known' }]);
    expect(previewOf(nowhere, 1, SAME, EMPTY)!.rejected).toEqual([{ space: 0, reason: 'unidentified' }]);
  });

  it('leaves the rooms that are there as they are, and refuses what lies over them', () => {
    const plan = draft();
    const [plant, cold] = plan.floors[0].rooms;
    const proposed = previewOf(found(room(square(1, 1)), room(square(0, 8))), 1, SAME, plan)!;
    expect(proposed.rejected).toEqual([{ space: 0, reason: 'overlaps' }]);
    const { floors: [floor] } = withRooms(plan, proposed);
    expect(floor).toEqual({ ...plan.floors[0], rooms: [plant, cold, { key: proposed.rooms[0].key, name: '101', kind: 'ROOM', polygon: square(0, 8) }] });
  });

  it('counts the rooms and the text of the whole plan, in bytes', () => {
    const many = (name: string, count: number): PlanDocument => ({ ...EMPTY, floors: [EMPTY.floors[0], { ...EMPTY.floors[0], key: 'up', order: 1, rooms: Array.from({ length: count }, (_, i) => ({ key: `r${i}`, name, kind: 'ROOM' as const, polygon: square(i * 5, 0) })) }] });
    const into = (plan: PlanDocument) => previewOf(found(room(square(0, 0)), room(square(5, 0))), 1, SAME, plan)!.rejected;
    expect(into(many('Büro', 1999))).toEqual([{ space: 1, reason: 'budget' }]);
    expect(into(many('𠮷'.repeat(128), 1900))).toHaveLength(2);
    expect(into(many('x'.repeat(128), 1900))).toEqual([]);
    // The server writes each of these in six bytes.
    expect(into(many('&'.repeat(128), 1300))).toHaveLength(2);
  });

  it('puts the lower left corner of the rooms on the zero point of a plan that has none', () => {
    const [one, two] = plainLandmarks([square(500_010, 200), square(500_020, 190)]);
    expect([one, two]).toEqual([{ file: [500_010, 190], plan: [0, 0] }, { file: [500_024, 190], plan: [14, 0] }]);
    expect(previewOf(found(), 1, plainLandmarks([]), EMPTY)).not.toBeNull();
  });
});

describe('a file that comes again', () => {
  const [A, B, C, D] = ['a', 'b', 'c', 'd'].map((digit) => `2${digit.repeat(21)}`);
  const first = [room(square(0, 0), { id: A, name: 'Hall' }), room(square(4, 0), { id: B, name: 'Office' }), room(square(8, 0), { id: C, name: 'Office' })];
  /** As the server gives it back, with an Area someone linked. */
  const plan: PlanDocument = JSON.parse(JSON.stringify(withRooms(EMPTY, preview(first))));
  const area = { id: '7', token: 'hall-area' };
  const [hall, office, last] = plan.floors[0].rooms;
  hall.area = area;
  const again = (spaces: Space[], taken: Taken = {}, of = plan) => previewOf(found(...spaces), 1, SAME, of, taken)!;
  const roomsOf = (proposed: Preview, of = plan) => withRooms(of, proposed).floors[0].rooms;

  it('changes nothing when it says the same, in whatever order, and wherever the outlines start', () => {
    const turned = first.map((space, i) => ({ ...space, outline: i === 0 ? [...space.outline!.slice(2), ...space.outline!.slice(0, 2)] : [...space.outline!].reverse() })).reverse();
    for (const spaces of [first, turned]) {
      const proposed = again(spaces);
      expect(proposed).toMatchObject({ rooms: [], rejected: [], changed: [], missing: [], unresolved: [], unchanged: 3, foreign: 0, shifted: false });
      expect(withRooms(plan, proposed)).toEqual(plan);
    }
  });

  it('knows a room by its ID, not by its name or its place', () => {
    const { rooms, changed, missing } = again([{ ...first[0], name: 'Lobby' }, first[1], room(square(12, 0), { id: D, name: 'Office' })]);
    expect(rooms.map(({ name, polygon }) => [name, polygon[0]])).toEqual([['Office', [12, 0]]]);
    expect(changed).toEqual([{ room: hall, name: 'Lobby', polygon: undefined, took: { name: false, outline: false } }]);
    expect(missing).toEqual([{ room: last, took: false }]);
  });

  it('keeps what the plan has until someone takes the name or the outline, and the Area even then', () => {
    const spaces = [{ ...first[0], name: 'Lobby', outline: square(0, 0, 3.5) }, first[1], first[2]];
    expect(roomsOf(again(spaces))).toEqual([hall, office, last]);
    expect(roomsOf(again(spaces, { [hall.key]: { was: hall, name: true } }))).toEqual([{ ...hall, name: 'Lobby' }, office, last]);
    expect(roomsOf(again(spaces, { [hall.key]: { was: hall, outline: true } }))).toEqual([{ ...hall, polygon: square(0, 0, 3.5) }, office, last]);
    // Taken for the room as it was: someone renamed it since.
    expect(roomsOf(again(spaces, { [hall.key]: { was: { ...hall, name: 'Hal' }, name: true } }))).toEqual([hall, office, last]);
  });

  it('removes a room only when someone says so, and only one the file does not have', () => {
    const gone = { [office.key]: { was: office, gone: true } };
    expect(roomsOf(again([first[0], first[2]]))).toEqual([hall, office, last]);
    expect(roomsOf(again([first[0], first[2]], gone))).toEqual([hall, last]);
    for (const [reason, change] of [['holes', { outline: null, height: null, problem: 'holes' }], ['storey', { storey: null }], ['elsewhere', { storey: 2 }], ['outside', { outline: square(10_000, 0) }]] as [string, Partial<Space>][]) {
      const proposed = again([first[0], { ...first[1], ...change }, first[2]], gone);
      expect(proposed).toMatchObject({ rejected: [], missing: [], unresolved: [{ room: office, reason }] });
      expect(roomsOf(proposed)).toEqual([hall, office, last]);
    }
    const twice = again([...first, room(square(20, 0), { id: B })], gone);
    expect(twice).toMatchObject({ rooms: [], rejected: [], missing: [], unresolved: [{ room: office, reason: 'unidentified' }] });
  });

  it('offers no room for removal while a room of the file, or its ID, could be that one', () => {
    const gone = { [office.key]: { was: office, gone: true } };
    const from = (...spaces: Space[]) => previewOf({ schema: 'IFC4', storeys: [...STOREYS, { ...STOREYS[1], building: '0ccccccccccccccccccccc' }], spaces }, 1, SAME, plan, gone)!;
    for (const lost of [{ ...first[1], id: null }, { ...first[1], id: null, storey: null }, { ...first[1], id: null, storey: 2 }]) {
      const proposed = from(first[0], lost, first[2]);
      expect(proposed).toMatchObject({ unsure: true, missing: [{ room: office, took: false }] });
      expect(roomsOf(proposed)).toEqual([hall, office, last]);
    }
    // One of these two may be the office with an ID copied from the hall.
    expect(from(first[0], { ...first[1], id: A }, first[2])).toMatchObject({ unsure: true, missing: [{ room: office, took: false }] });
    // In another building it cannot be.
    expect(from(first[0], { ...first[1], id: null, storey: 4 }, first[2])).toMatchObject({ unsure: false, missing: [{ room: office, took: true }] });
  });

  it('does not take a room for another one with the same ID that is on no storey', () => {
    const proposed = again([{ ...first[0], storey: null }, { ...first[1], id: A, outline: square(20, 0) }, first[2]]);
    expect(proposed).toMatchObject({ changed: [], unresolved: [{ room: hall, reason: 'unidentified' }] });
  });

  it('compares nothing with a storey whose building is not clear', () => {
    const unclear = { ...found(...first), storeys: STOREYS.map((storey) => ({ ...storey, building: null })) };
    const proposed = previewOf(unclear, 1, SAME, plan)!;
    expect(proposed).toMatchObject({ unclear: true, foreign: 0, changed: [], missing: [], unresolved: [], rooms: [] });
    expect(withRooms(plan, proposed)).toEqual(plan);
    expect(again(first).unclear).toBe(false);
  });

  it('says when a new outline does not fit the rooms as they would be, and gives new rooms the space of removed ones', () => {
    const wider = [first[0], { ...first[1], outline: [[4, 0], [9, 0], [9, 4], [4, 4]] as Point[] }, { ...first[2], outline: [[9, 0], [12, 0], [12, 4], [9, 4]] as Point[] }];
    const one = { [office.key]: { was: office, outline: true } };
    expect(again(wider, one).changed.map(({ problem }) => problem)).toEqual(['overlaps', undefined]);
    expect(again(wider, { ...one, [last.key]: { was: last, outline: true } }).changed.map(({ problem }) => problem)).toEqual([undefined, undefined]);
    const instead = [first[0], first[1], room(square(8, 0), { id: D, name: 'Studio' })];
    expect(again(instead).rejected).toEqual([{ space: 2, reason: 'overlaps' }]);
    expect(roomsOf(again(instead, { [last.key]: { was: last, gone: true } })).map(({ name }) => name)).toEqual(['Hall', 'Office', 'Studio']);
  });

  it('tells another building and other landmarks from changed rooms', () => {
    const other = { ...found(...first), storeys: STOREYS.map((storey) => ({ ...storey, building: '0ccccccccccccccccccccc' })) };
    expect(previewOf(other, 1, SAME, plan)).toMatchObject({ foreign: 3, changed: [], missing: [], unresolved: [], rooms: [] });
    const off = (by: number): [Landmark, Landmark] => [{ file: [0, 0], plan: [by, 0] }, { file: [10, 0], plan: [10 + by, 0] }];
    expect(previewOf(found(...first), 1, off(0.5), plan)).toMatchObject({ shifted: true, unchanged: 0 });
    expect(previewOf(found(...first), 1, off(0.009), plan)).toMatchObject({ shifted: false, unchanged: 3 });
  });
});
