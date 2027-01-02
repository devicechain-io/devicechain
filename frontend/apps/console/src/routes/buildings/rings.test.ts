// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';
import { holds, ringProblem, snapped, type Ring } from './rings';

const box = (x0: number, y0: number, x1: number, y1: number): Ring => [[x0, y0], [x1, y0], [x1, y1], [x0, y1]];
const plant = box(0, 0, 10, 8);
const slanted: Ring = [[0, 0], [7, 3], [7, 9], [0, 9]];

it.each<[string, Ring, Ring[], string | null]>([
  ['two corners', [[0, 0], [1, 0]], [], 'few'],
  ['65 corners', Array.from({ length: 65 }, (_, i) => [Math.cos(i / 10.35) * 50, Math.sin(i / 10.35) * 50]), [], 'many'],
  ['a square', plant, [], null],
  ['an L', [[0, 0], [4, 0], [4, 2], [2, 2], [2, 4], [0, 4]], [], null],
  ['a bow tie', [[0, 0], [4, 4], [4, 0], [0, 4]], [], 'crosses'],
  ['a wall that doubles back', [[0, 0], [4, 0], [2, 0], [2, 3]], [], 'crosses'],
  ['no area', [[0, 0], [2, 0], [4, 0]], [], 'crosses'],
  ['a corner on another wall', [[0, 0], [4, 0], [4, 4], [2, 0], [0, 4]], [], 'crosses'],
  ['a shared wall', box(10, 0, 18, 8), [plant], null],
  ['part of a shared wall', box(10, 3, 18, 12), [plant], null],
  ['drawn the other way round', [...box(10, 0, 18, 8)].reverse(), [plant], null],
  ['a millimetre over the wall', box(9.999, 0, 18, 8), [plant], 'overlaps'],
  ['inside the other', box(2, 2, 3, 3), [plant], 'overlaps'],
  ['around the other', box(-2, -2, 30, 30), [plant], 'overlaps'],
  ['the same room twice', plant, [plant], 'overlaps'],
  ['across it, corners all outside', box(-2, 3, 12, 5), [plant], 'overlaps'],
  // No corner and no middle of a wall is inside the other: each wall crosses at a corner.
  ['across it through its corners', [[2, -4], [4, -4], [4, -1], [4, 4], [2, 4], [2, 1]], [[[-6, -1], [2, -1], [8, -1], [8, 1], [4, 1], [-6, 1]]], 'overlaps'],
  ['in the notch of an L', box(2, 2, 4, 4), [[[0, 0], [4, 0], [4, 2], [2, 2], [2, 4], [0, 4]]], null],
])('%s', (_, ring, others, problem) => expect(ringProblem(ring, others)).toBe(problem));

it('a point near another room goes to its corner, then to its wall, then in line with the corner beside it', () => {
  expect(snapped([10.1, 7.95], [plant], [], 0.2)).toEqual([10, 8]);
  expect(snapped([10.1, 4], [plant], [], 0.2)).toEqual([10, 4]);
  expect(snapped([15, 3.1], [plant], [[12, 3]], 0.2)).toEqual([15, 3]);
  expect(snapped([15, 3.5], [plant], [[12, 3]], 0.2)).toEqual([15, 3.5]);
});

it('a room along a slanted wall never cuts into it by rounding', () => {
  for (let x = 0.5; x < 6.5; x += 0.37) {
    const corner = snapped([x, (x * 3) / 7 - 0.05], [slanted], [], 0.2);
    expect(ringProblem([[0, 0], [7, -5], [7, 3], corner], [slanted])).toBeNull();
  }
});

it('a wall belongs to its room', () => {
  expect(holds(plant, [10, 4])).toBe(true);
  expect(holds(plant, [10.001, 4])).toBe(false);
});
