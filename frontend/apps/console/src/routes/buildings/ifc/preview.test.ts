// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/// <reference types="node" />

import { readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';
import type { FileAnswer, Space } from './read-file';
import { previewOf, type Landmark } from './preview';
import type { Point } from '../transform';

const STOREYS = [
  { id: null, name: 'Basement', elevation: 96.5, building: null },
  { id: null, name: 'Ground', elevation: 100, building: null },
  { id: null, name: 'First', elevation: 103.2, building: null },
  { id: null, name: 'Roof', elevation: null, building: null },
];
const room = (outline: Point[], change: Partial<Space> = {}): Space => ({
  id: null, number: '101', name: null, storey: 1, place: null, outline, height: 2.7, problem: null, ...change,
});
const square = (x: number, y: number, side = 4): Point[] => [[x, y], [x + side, y], [x + side, y + side], [x, y + side]];
const found = (...spaces: Space[]): FileAnswer => ({ schema: 'IFC4', storeys: STOREYS, spaces });
/** The file's metres are the plan's. */
const SAME: [Landmark, Landmark] = [{ file: [0, 0], plan: [0, 0] }, { file: [10, 0], plan: [10, 0] }];
const preview = (spaces: Space[], marks = SAME) => previewOf(found(...spaces), 1, marks)!;

describe('previewOf', () => {
  it('turns and moves the file onto the two landmarks, and rounds once to millimetres', () => {
    // The file's point (10, 20) is at (1, 2), and its x runs along the plan's y.
    const marks: [Landmark, Landmark] = [{ file: [10, 20], plan: [1, 2] }, { file: [14, 20], plan: [1, 6.25] }];
    const { rooms, misfit } = preview([room([[10, 20], [12.0004, 20], [12.0004, 21.0006]])], marks);
    expect(rooms).toEqual([{ space: 0, name: '101', polygon: [[1, 2], [1, 4], [-0.001, 4]] }]);
    expect(misfit).toBeCloseTo(0.25, 9);
  });

  it.each([
    ['the same place in the file', [{ file: [1, 1], plan: [0, 0] }, { file: [1, 1], plan: [5, 0] }]],
    ['the same place in the plan', [{ file: [0, 0], plan: [1, 1] }, { file: [5, 0], plan: [1, 1] }]],
    ['no number', [{ file: [0, 0], plan: [0, 0] }, { file: [Number.NaN, 0], plan: [5, 0] }]],
  ] as [string, [Landmark, Landmark]][])('is null for landmarks of %s', (_, marks) => {
    expect(previewOf(found(), 1, marks)).toBeNull();
  });

  it('counts each storey from the chosen ground, once', () => {
    expect(preview([]).storeys).toEqual([-3.5, 0, 3.2, null]);
    expect(previewOf(found(), 4, SAME)).toBeNull();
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
      const written = rooms.reduce((all, { polygon }) => all + 128 * bytes + JSON.stringify(polygon).length, 0);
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
    expect(preview([]).height).toBe(3);
  });

  it('keeps the picture a floor already has, and refuses what lies beside it', () => {
    const drawn = { pictureToken: 'pic', widthPx: 100, heightPx: 100, origin: [0, 100] as Point, metresPerPixel: 0.1, turnDegrees: 0 };
    const { backdrop, rooms, rejected } = previewOf(found(room(square(0, 0)), room(square(8, 0))), 1, SAME, drawn)!;
    expect(backdrop).toBe(drawn);
    expect(rooms.map(({ space }) => space)).toEqual([0]);
    expect(rejected).toEqual([{ space: 1, reason: 'outside' }]);
  });

  // The server's model tests decode this very document.
  it('gives a plan the server accepts', () => {
    const { rooms, backdrop, height } = preview([
      room(square(0, 0), { number: 'Hall' }),
      room([[4, 0], [9, 0], [9, 2], [6, 2], [6, 4], [4, 4]], { number: 'Ell' }),
      room([[6, 2], [9, 2], [9, 4], [6, 4]], { number: 'Store' }),
    ], [{ file: [0, 0], plan: [2, 1] }, { file: [10, 0], plan: [10.660254, 6] }]);
    expect(rooms).toHaveLength(3);
    const plan = {
      schemaVersion: 1,
      frame: { token: 'site', id: '91', revision: 2, latitude: 51.1, longitude: -1, elevationMeters: 45.25, yawDegrees: 20 },
      floors: [{
        key: 'g', name: 'Ground', short: 'G', order: 0, z: 0, height, backdrop,
        rooms: rooms.map(({ space, name, polygon }) => ({ key: `r${space}`, name, kind: 'ROOM', polygon })),
      }],
    };
    const fixture = path.resolve(import.meta.dirname, '../../../../../../../backend/services/device-management/model/testdata/ifc-plan.json');
    expect(plan).toEqual(JSON.parse(readFileSync(fixture, 'utf8')));
  });
});
