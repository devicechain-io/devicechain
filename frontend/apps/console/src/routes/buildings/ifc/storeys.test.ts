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
  expect(floorOf(file(), 0, 1, drawn)?.key).toBe('hand');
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
