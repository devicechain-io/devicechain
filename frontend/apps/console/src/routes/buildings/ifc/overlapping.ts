// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Which of many rooms overlap, as the server decides it. The room tracer looks at one room beside the
// others (rings.ts); an import brings a whole storey at once.
import type { Ring } from '../rings';
import type { Point } from '../transform';

const whole = ([x, y]: Point): Point => [Math.round(x * 1000), Math.round(y * 1000)];
const side = (a: Point, b: Point, p: Point) => (b[0] - a[0]) * (p[1] - a[1]) - (b[1] - a[1]) * (p[0] - a[0]);
const edges = (ring: Ring) => ring.map((a, i) => [a, ring[(i + 1) % ring.length]] as const);

type Wall = { lo: Point; hi: Point; enter: boolean; room: number };

/** The walls of a ring in millimetres that have a height, saying whether the room is entered there from the left. */
function walls(ring: Ring, room: number): Wall[] {
  const clockwise = edges(ring).reduce((sum, [a, b]) => sum + side([0, 0], a, b), 0) < 0;
  return edges(ring).flatMap(([a, b]) => {
    const [from, to] = clockwise ? [b, a] : [a, b];
    if (from[1] === to[1]) return [];
    const enter = from[1] > to[1];
    return [{ lo: enter ? to : from, hi: enter ? from : to, enter, room }];
  });
}

/** Which of two walls is further left where both are there; of walls on one line, the one that leaves. */
function wallOrder(a: Wall, b: Wall): number {
  if (a.lo[1] > b.lo[1]) return -wallOrder(b, a);
  return Math.sign(side(a.lo, a.hi, b.lo)) || Math.sign(side(a.lo, a.hi, b.hi)) || Number(a.enter) - Number(b.enter) || a.room - b.room;
}

/**
 * The server's sweep from the bottom up, along which walls have to enter and leave rooms in turn: whether
 * no two of the rooms these walls belong to overlap.
 */
function disjoint(all: readonly Wall[]): boolean {
  const starts = [...all].sort((a, b) => a.lo[1] - b.lo[1]);
  const ends = [...all].sort((a, b) => a.hi[1] - b.hi[1]);
  const active: Wall[] = [];
  const lowest = (wall: Wall) => {
    let [from, to] = [0, active.length];
    while (from < to) {
      const half = (from + to) >> 1;
      if (wallOrder(active[half], wall) < 0) from = half + 1;
      else to = half;
    }
    return from;
  };
  const crosses = (i: number) => {
    const [a, b] = [active[i - 1], active[i]];
    return !!a && !!b && side(a.lo, a.hi, b.hi) > 0 && side(b.lo, b.hi, a.hi) < 0;
  };
  for (let started = 0, ended = 0; ended < ends.length;) {
    // Stop at every end too: a notch can close over another room there.
    const y = Math.min(ends[ended].hi[1], starts[started]?.lo[1] ?? Infinity);
    /** Walls with a new neighbour. */
    const changed: (Wall | undefined)[] = [];
    for (; ended < ends.length && ends[ended].hi[1] <= y; ended++) {
      const i = lowest(ends[ended]);
      if (active[i] !== ends[ended]) return false; // out of order, which only an overlap does
      active.splice(i, 1);
      if (crosses(i)) return false;
      changed.push(active[i - 1]);
    }
    for (; started < starts.length && starts[started].lo[1] === y; started++) {
      const i = lowest(starts[started]);
      active.splice(i, 0, starts[started]);
      changed.push(starts[started]);
      if (crosses(i) || crosses(i + 1)) return false;
    }
    for (const wall of changed) {
      if (!wall || wall.hi[1] <= y) continue;
      const i = lowest(wall);
      if (active[i - 1]?.enter === wall.enter || active[i + 1]?.enter === wall.enter) return false;
    }
  }
  return true;
}

/** The smallest box, as [left, right, bottom, top], around these. */
const around = (boxes: readonly number[][]) => boxes.reduce((a, b) => [Math.min(a[0], b[0]), Math.max(a[1], b[1]), Math.min(a[2], b[2]), Math.max(a[3], b[3])]);
const boxed = (ring: Ring) => around(ring.map(([x, y]) => [x, x, y, y]));
const meet = (a: readonly number[], b: readonly number[]) => a[0] < b[1] && b[0] < a[1] && a[2] < b[3] && b[2] < a[3];

/** Walls looked at, over all sweeps: about a second. Rooms that do not overlap take a sweep or two of 64,000 at most. */
const MOST_WALLS = 2_000_000;

/**
 * The rings, in metres, that overlap an earlier one that stays: without them no two overlap. A whole run of
 * rings is looked at in one sweep, and halved only where that finds something. Where that goes on without
 * end, the rest is left unchecked.
 */
export function overlapping(rings: readonly Ring[]): Map<number, 'overlaps' | 'unchecked'> {
  const all = rings.map((ring) => ring.map(whole));
  const sides = all.map(walls);
  const boxes = all.map(boxed);
  const kept: number[] = [];
  const out = new Map<number, 'overlaps' | 'unchecked'>();
  let work = 0;
  function decide(from: number, to: number) {
    const box = around(boxes.slice(from, to));
    const run = Array.from({ length: to - from }, (_, i) => from + i);
    if (work > MOST_WALLS) return run.forEach((i) => out.set(i, 'unchecked'));
    // Those kept are apart from each other; only those near this run can matter.
    const walls = [...kept.filter((i) => meet(boxes[i], box)), ...run].flatMap((i) => sides[i]);
    work += walls.length;
    if (disjoint(walls)) kept.push(...run);
    else if (run.length === 1) out.set(from, 'overlaps');
    else {
      const half = (from + to) >> 1;
      decide(from, half);
      decide(half, to);
    }
  }
  if (all.length > 0) decide(0, all.length);
  return out;
}
