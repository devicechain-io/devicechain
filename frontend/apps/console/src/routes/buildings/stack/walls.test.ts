// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { wallsOf, type Wall } from './walls';

const room = (...corners: [number, number][]) => ({ polygon: corners.map(([x, y]) => ({ x, y })) });
const mm = (n: number) => Math.round(n * 1000) / 1000 + 0;
const said = (walls: Wall[]) => walls.map(({ from, to, outer }) => `${outer ? 'outer' : 'inner'} ${[from, to].map((p) => p.map(mm).join(',')).sort().join(' ')}`).sort();
const metres = (walls: Wall[], outer?: boolean) => walls.filter((w) => outer === undefined || w.outer === outer)
  .reduce((sum, { from, to }) => sum + Math.hypot(to[0] - from[0], to[1] - from[1]), 0);

describe('the walls between rooms', () => {
  it('builds a wall two rooms share once', () => {
    expect(said(wallsOf([room([0, 0], [4, 0], [4, 3], [0, 3]), room([4, 0], [6, 0], [6, 3], [4, 3])]))).toEqual([
      'inner 4,0 4,3', 'outer 0,0 0,3', 'outer 0,0 4,0', 'outer 0,3 4,3', 'outer 4,0 6,0', 'outer 4,3 6,3', 'outer 6,0 6,3',
    ]);
  });

  it('splits a wall where the neighbour ends', () => {
    const walls = wallsOf([room([0, 0], [4, 0], [4, 6], [0, 6]), room([4, 2], [7, 2], [7, 5], [4, 5])]);
    expect(said(walls).filter((w) => /4,\d 4,\d/.test(w))).toEqual(['inner 4,2 4,5', 'outer 4,0 4,2', 'outer 4,5 4,6']);
  });

  it('splits a slanted wall that is shared in part and drawn the other way round', () => {
    // The wall from 0,0 to 8,6 is 10 long; the neighbour has 2.5 to 7.5 of it.
    const walls = wallsOf([room([0, 0], [8, 6], [0, 6]), room([6, 4.5], [2, 1.5], [6, 1.5])]);
    expect(said(walls).filter((w) => w.startsWith('inner'))).toEqual(['inner 2,1.5 6,4.5']);
    expect(metres(walls, false)).toBeCloseTo(5);
    expect(metres(walls)).toBeCloseTo(8 + 6 + 10 + 4 + 3);
  });

  it('takes a corner that was rounded to the millimetre as on the slanted wall', () => {
    const third: [number, number] = [3.333, 2.381];
    const walls = wallsOf([room([0, 0], [7, 5], [0, 5]), room([0, 0], [4, 0], third)]);
    expect(metres(walls, false)).toBeCloseTo(Math.hypot(...third), 2);
    expect(metres(walls)).toBeCloseTo(7 + 5 + Math.hypot(7, 5) + 4 + Math.hypot(4 - third[0], third[1]), 2);
  });

  it('gives a long wall with many rooms on both sides once', () => {
    const above = Array.from({ length: 30 }, (_, i) => room([i * 4, 0], [i * 4 + 4, 0], [i * 4 + 4, 3], [i * 4, 3]));
    const below = Array.from({ length: 24 }, (_, i) => room([i * 5, -3], [i * 5 + 5, -3], [i * 5 + 5, 0], [i * 5, 0]));
    const walls = wallsOf([...above, ...below]);
    expect(metres(walls.filter((w) => w.from[1] === 0 && w.to[1] === 0))).toBeCloseTo(120);
    expect(metres(walls)).toBeCloseTo(3 * 120 + 31 * 3 + 25 * 3);
  });

  it('keeps rooms beside each other with a gap, and walls that only touch or cross at a corner, apart', () => {
    expect(metres(wallsOf([room([0, 0], [4, 0], [4, 3], [0, 3]), room([4.05, 0], [6, 0], [6, 3], [4.05, 3])]), false)).toBe(0);
    expect(metres(wallsOf([room([0, 0], [4, 0], [4, 3], [0, 3]), room([4, 3], [6, 3], [6, 5], [4, 5])]), false)).toBe(0);
  });

  it('answers for a floor without rooms and for one at the limits in time', () => {
    expect(wallsOf([])).toEqual([]);
    const many = Array.from({ length: 2000 }, (_, i) => {
      const [x, y] = [(i % 50) * 5, Math.floor(i / 50) * 5];
      return room([x, y], [x + 5, y], [x + 5, y + 5], [x, y + 5]);
    });
    expect(metres(wallsOf(many))).toBeCloseTo(41 * 250 + 51 * 200);
  });
});
