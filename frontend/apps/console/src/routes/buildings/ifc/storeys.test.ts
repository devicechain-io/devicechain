// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/// <reference types="node" />

import { readFileSync } from 'node:fs';
import path from 'node:path';
import { expect, it } from 'vitest';
import { newPlan, type Floor, type PlanDocument } from '../plan-document';
import type { Point } from '../transform';
import type { Landmark } from './preview';
import type { FileAnswer, Space } from './read-file';
import { floorOf, mayTake, staged, type Part } from './storeys';

const BLOCK = '3cUkl32yn9qRSPvBJVyWw5';
const level = (n: number, name: string | null, elevation: number | null, building: string | null = BLOCK) => ({ id: `1${String(n).padStart(21, '0')}`, name, elevation, building });
const STOREYS = [level(0, 'Ground', 100), level(1, 'First', 103.2), level(2, null, 96.5), level(3, 'Second', 106.4)];
const square = (x: number, y: number, side = 4): Point[] => [[x, y], [x + side, y], [x + side, y + side], [x, y + side]];
const room = (n: number, storey: number, name: string, change: Partial<Space> = {}): Space => ({ id: `2${String(n).padStart(21, '0')}`, number: null, name, storey, place: null, outline: square(0, 0), height: 2.7, problem: null, ...change });
const file = (...spaces: Space[]): FileAnswer => ({ schema: 'IFC4', storeys: STOREYS, spaces });
const HALL = [room(0, 0, 'Hall'), room(1, 1, 'Office'), room(2, 2, 'Cellar', { height: 5 })];
const SAME: [Landmark, Landmark] = [{ file: [0, 0], plan: [0, 0] }, { file: [10, 0], plan: [10, 0] }];
const EMPTY = newPlan({ id: '91', token: 'site', revision: 2, latitude: 51.1, longitude: -1, elevationMeters: 45.25, yawDegrees: 20 } as Parameters<typeof newPlan>[0], 'Ground');
const lay = (answer: FileAnswer, storeys: number[], plan: PlanDocument = EMPTY, change: Record<number, Partial<Part>> = {}) =>
  staged(answer, 0, storeys.map((storey) => ({ storey, marks: SAME, ...change[storey] })), plan, (order) => `Level ${order}`);
/** A floor someone drew by hand. */
const byHand = (key: string, order: number, z: number, rooms: Floor['rooms'] = []): Floor => ({ ...EMPTY.floors[0], key, name: key, short: String(order), order, z, rooms });
const reopened = (plan: PlanDocument): PlanDocument => JSON.parse(JSON.stringify(plan));
const roomKeys = (plan: PlanDocument) => plan.floors.flatMap(({ rooms }) => rooms.map(({ key }) => key));

// The server's model tests decode this very document.
it('makes a floor of each storey, in one plan the server accepts, and none is too high for the next', () => {
  const { plan, problem } = lay(file(...HALL, room(3, 1, 'Studio', { outline: square(4, 0) })), [0, 2, 1]);
  expect(problem).toBeNull();
  expect(plan.schemaVersion).toBe(2);
  expect(plan.floors.map(({ name, short, order, z, height, rooms }) => [name, short, order, z, height, rooms.map((of) => of.name)])).toEqual([
    ['Ground', '0', 0, 0, 2.7, ['Hall']], ['Level -1', '-1', -1, -3.5, 3.5, ['Cellar']], ['First', '1', 1, 3.2, 2.7, ['Office', 'Studio']],
  ]);
  const fixture = path.resolve(import.meta.dirname, '../../../../../../../backend/services/device-management/model/testdata/ifc-floors-plan.json');
  expect(plan).toEqual(JSON.parse(readFileSync(fixture, 'utf8')));
});

it('leaves every other floor as it was, and puts a new one between them', () => {
  const attic = byHand('attic', 1, 12, [{ key: 'a', name: 'Attic', kind: 'ROOM', polygon: square(0, 0) }]);
  const { plan } = lay(file(...HALL), [0, 1], { ...EMPTY, schemaVersion: 2, floors: [...EMPTY.floors, attic] });
  expect(plan.floors.map(({ key, order, short }) => [key, order, short])).toEqual([['ground', 0, '0'], ['attic', 2, '1'], [plan.floors[2].key, 1, '2']]);
  expect(plan.floors[1]).toEqual({ ...attic, order: 2 });
});

it('counts rooms for the whole building, and takes no room twice', () => {
  const full = { ...EMPTY, schemaVersion: 2 as const, floors: [...EMPTY.floors, byHand('top', 1, 20, Array.from({ length: 1999 }, (_, i) => ({ key: `r${i}`, name: 'R', kind: 'ROOM' as const, polygon: square(i * 5, 0) })))] };
  // Into a new floor, and into one that is there.
  for (const plan of [full, { ...full, floors: [...full.floors, byHand('hand', 1, 3.2)] }]) {
    const { parts } = lay(file(...HALL), [0, 1], plan);
    expect(parts.map(({ preview }) => [preview!.rooms.length, preview!.rejected.map(({ reason }) => reason)])).toEqual([[1, []], [0, ['budget']]]);
  }
  const twice = lay(file(room(0, 0, 'Hall'), room(0, 1, 'Hall')), [0, 1]);
  expect(twice.parts.map(({ preview }) => preview!.rejected.map(({ reason }) => reason))).toEqual([['unidentified'], ['unidentified']]);
  expect(roomKeys(twice.plan)).toEqual([]);
});

it('finds the same floors again, whatever they are called now, and one drawn by hand by its height', () => {
  const before = reopened(lay(file(...HALL), [0, 1]).plan);
  Object.assign(before.floors[1], { name: 'Offices', z: 3.5 });
  const again = lay(file(...HALL), [0, 1], before);
  expect(again.plan).toEqual(before);
  expect(again.parts.map(({ isNew, preview }) => [isNew, preview!.unchanged])).toEqual([[false, 1], [false, 1]]);
  const drawn = { ...EMPTY, schemaVersion: 2 as const, floors: [...EMPTY.floors, byHand('hand', 1, 3.2)] };
  expect(floorOf(file(), 0, 1, drawn)).toMatchObject({ key: 'hand' });
  expect(floorOf(file(), 0, 3, drawn)).toBeUndefined();
  expect(lay(file(...HALL), [0, 1], drawn).plan.floors.map(({ key, rooms }) => [key, rooms.length])).toEqual([['ground', 1], ['hand', 1]]);
});

it('says on both floors that a room moved to another storey, and never has it twice', () => {
  const before = reopened(lay(file(...HALL), [0, 1]).plan);
  for (const [moved, from, to] of [[1, 1, 0], [0, 0, 1]]) {
    const spaces = HALL.map((space, i) => (i === moved ? { ...space, storey: to, outline: square(20, 0) } : space));
    const { plan, parts } = lay(file(...spaces), [0, 1], before);
    const at = (storey: number) => parts.find((part) => part.storey === storey)!.preview!;
    expect(at(to)).toMatchObject({ rooms: [], rejected: [{ space: moved, reason: 'known' }] });
    expect(at(from).unresolved).toMatchObject([{ room: { name: HALL[moved].name }, reason: 'elsewhere' }]);
    expect(plan).toEqual(before);
  }
});

it('is not ready while a storey has no landmarks, and says when a floor does not fit', () => {
  expect(lay(file(...HALL), [0, 1], EMPTY, { 1: { marks: null } }).parts.map(({ preview }) => !!preview)).toEqual([true, false]);
  const { problem } = lay(file(...HALL), [0, 1], { ...EMPTY, floors: [{ ...EMPTY.floors[0], height: 4 }] });
  expect([problem?.floor.name, problem?.over?.name]).toEqual(['First', 'Ground']);
});

it('takes only storeys with a height and an ID of their own in the same building', () => {
  const storeys = [...STOREYS, level(4, 'Roof', null), level(5, 'Annex', 103.2, '0ccccccccccccccccccccc'), level(6, 'Twin', 110), level(6, 'Twin', 114), { ...level(7, 'Loft', 118), id: null }];
  expect(storeys.map((_, i) => mayTake(storeys, 0, i))).toEqual([true, true, true, true, false, false, false, false, false]);
});

const TWO = { ...EMPTY, schemaVersion: 2 as const };
const more = [...HALL, room(3, 1, 'Studio', { outline: square(4, 0) })];

it('knows a floor drawn by hand by the rooms the storey made there, wherever it lies now', () => {
  const before = reopened(lay(file(...HALL), [0, 1], { ...TWO, floors: [...EMPTY.floors, byHand('hand', 1, 3.2)] }).plan);
  before.floors[1].z = 6;
  // Another floor lies where the storey was. It is not taken for it.
  for (const plan of [before, { ...before, floors: [...before.floors, byHand('other', 2, 3.2)] }]) {
    const { plan: after, parts } = lay(file(...more), [0, 1], plan);
    expect(parts[1]).toMatchObject({ floor: 'hand', isNew: false });
    expect(after.floors.map(({ rooms }) => rooms.length)).toEqual([1, 2, 0].slice(0, plan.floors.length));
  }
  // Nor does another storey get it because it lies at that one's height now.
  before.floors[1].z = 6.4;
  expect(floorOf(file(...more), 0, 3, before)).toBeUndefined();
});

it('does not guess for a storey whose rooms are on several floors, or on one with those of another storey', () => {
  const made = lay(file(...more), [0, 1]).plan.floors[1].rooms;
  const split = { ...TWO, floors: [...EMPTY.floors, byHand('a', 1, 3.2, [made[0]]), byHand('b', 2, 7, [made[1]])] };
  expect(floorOf(file(...more), 0, 1, split)).toBe('split');
  const { parts, plan } = lay(file(...more), [0, 1], split);
  expect(parts[1]).toMatchObject({ isSplit: true, preview: null });
  expect(plan.floors.slice(1)).toEqual(split.floors.slice(1));
  // One room is said to be on the second storey now: the height tells whose floor it is, else nothing does.
  const moved = more.map((space, i) => (i === 3 ? { ...space, storey: 3 } : space));
  const both = (z: number) => ({ ...TWO, floors: [...EMPTY.floors, byHand('a', 1, z, made)] });
  expect([1, 3].map((storey) => floorOf(file(...moved), 0, storey, both(3.2)))).toMatchObject([{ key: 'a' }, undefined]);
  expect([1, 3].map((storey) => floorOf(file(...moved), 0, storey, both(5)))).toEqual(['split', 'split']);
});

it('says which limit of the server the whole plan would be over', () => {
  const floors = (count: number) => ({ ...TWO, floors: [...EMPTY.floors, ...Array.from({ length: count }, (_, i) => byHand(`f${i}`, i + 1, 20 + i * 3))] });
  expect(lay(file(...HALL), [0, 1], floors(58)).over).toBeNull();
  expect(lay(file(...HALL), [0, 1], floors(59)).over).toBe('floors');
  const many = (count: number, name = 'R') => Array.from({ length: count }, (_, i) => ({ key: `r${i}`, name, kind: 'ROOM' as const, polygon: square(i * 5, 0) }));
  expect(lay(file(), [0], { ...TWO, floors: [...EMPTY.floors, byHand('top', 1, 20, many(2001))] }).over).toBe('rooms');
  // Nearly full, and then floors without rooms: no room is refused, and still it is too much.
  const size = (plan: PlanDocument) => new TextEncoder().encode(JSON.stringify(plan)).length;
  const base = { ...TWO, floors: [...EMPTY.floors, byHand('top', 1, 500, many(1900, 'x'.repeat(128)))] };
  base.floors[1].rooms = base.floors[1].rooms.map((of, i) => ({ ...of, name: '&'.repeat(i < 1100 ? 128 : 1) }));
  const room4k = 1_048_576 - 3000 - size(base) - 1100 * 128 * 5 - 800 * 5;
  base.floors[1].rooms[1899].name = 'y'.repeat(room4k);
  const levels = { schema: 'IFC4' as const, spaces: [], storeys: [STOREYS[0], ...Array.from({ length: 40 }, (_, i) => level(i + 1, 'L', 103 + i * 3))] };
  expect(lay(levels, [0, 1], base)).toMatchObject({ over: null, problem: null });
  expect(lay(levels, Array.from({ length: 41 }, (_, i) => i), base)).toMatchObject({ over: 'bytes', problem: null });
});

it('goes through the file once, not once more for each storey and each change', () => {
  let reads = 0;
  const spaces = Array.from({ length: 400 }, (_, i) => {
    const { id, ...of } = room(i, i % 40, 'R', { outline: square(i * 5, 0) });
    return Object.defineProperty({ ...of } as Space, 'id', { enumerable: true, get: () => { reads += 1; return id; } });
  });
  const answer: FileAnswer = { schema: 'IFC4', spaces, storeys: Array.from({ length: 40 }, (_, i) => level(i, 'L', i * 3)) };
  const all = Array.from({ length: 40 }, (_, i) => i);
  expect(lay(answer, all).parts.reduce((sum, { preview }) => sum + preview!.rooms.length, 0)).toBe(400);
  lay(answer, all, EMPTY, { 0: { taken: {} } });
  expect(reads).toBeLessThan(400 * 20);
});
