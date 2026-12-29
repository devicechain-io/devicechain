// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The outline of a room while it is drawn: where a point near a wall goes, and what is wrong with a
// ring. The server decides in the end, but it does not say which room it refused. In whole
// millimetres, as there, so that a shared wall is not an overlap.
import { mm, type Point } from './transform';

export type Ring = readonly Point[];
export const MAX_CORNERS = 64;
export type RingProblem = 'blank' | 'few' | 'many' | 'crosses' | 'overlaps';

/** A corner whose number was cleared and not typed again is kept as not a number. It has no place until then. */
export const isBlank = (corner: Point) => corner.some(Number.isNaN);

const whole = ([x, y]: Point): Point => [Math.round(x * 1000), Math.round(y * 1000)];
const side = (a: Point, b: Point, p: Point) => (b[0] - a[0]) * (p[1] - a[1]) - (b[1] - a[1]) * (p[0] - a[0]);
const edges = (ring: Ring) => ring.map((a, i) => [a, ring[(i + 1) % ring.length]] as const);
const onEdge = (a: Point, b: Point, p: Point) => side(a, b, p) === 0
  && Math.min(a[0], b[0]) <= p[0] && p[0] <= Math.max(a[0], b[0]) && Math.min(a[1], b[1]) <= p[1] && p[1] <= Math.max(a[1], b[1]);
const cross = (a: Point, b: Point, c: Point, d: Point) =>
  Math.sign(side(a, b, c)) * Math.sign(side(a, b, d)) < 0 && Math.sign(side(c, d, a)) * Math.sign(side(c, d, b)) < 0;

function within(ring: Ring, p: Point): 'in' | 'wall' | 'out' {
  let inside = false;
  for (const [a, b] of edges(ring)) {
    if (onEdge(a, b, p)) return 'wall';
    if (a[1] > p[1] !== b[1] > p[1] && side(a, b, p) > 0 === b[1] > a[1]) inside = !inside;
  }
  return inside ? 'in' : 'out';
}

/** Whether a point is in a room or on its wall. */
export const holds = (ring: Ring, p: Point) => within(ring.map(whole), whole(p)) !== 'out';

/** Some point well inside, for two rooms with the very same walls. */
function middle(ring: Ring): Point {
  const heights = [...new Set(ring.map(([, y]) => y))].sort((a, b) => a - b);
  const y = (heights[0] + heights[1]) / 2;
  const walls = edges(ring).filter(([a, b]) => a[1] > y !== b[1] > y)
    .map(([a, b]) => a[0] + ((y - a[1]) * (b[0] - a[0])) / (b[1] - a[1])).sort((a, b) => a - b);
  return [(walls[0] + walls[1]) / 2, y];
}

function overlap(one: Ring, two: Ring): boolean {
  for (const axis of [0, 1]) {
    const [a, b] = [one, two].map((ring) => ring.map((p) => p[axis]));
    if (Math.max(...a) <= Math.min(...b) || Math.max(...b) <= Math.min(...a)) return false;
  }
  if (edges(one).some(([a, b]) => edges(two).some(([c, d]) => cross(a, b, c, d)))) return true;
  return [[one, two], [two, one]].some(([of, other]) =>
    [...of, ...edges(of).map(([a, b]): Point => [(a[0] + b[0]) / 2, (a[1] + b[1]) / 2]), middle(of)].some((p) => within(other, p) === 'in'));
}

/** What keeps a closed ring from being a room beside the others. */
export function ringProblem(corners: Ring, others: readonly Ring[]): RingProblem | null {
  if (corners.some(isBlank)) return 'blank';
  if (corners.length < 3) return 'few';
  if (corners.length > MAX_CORNERS) return 'many';
  const ring = corners.map(whole);
  const walls = edges(ring);
  const last = ring.length - 1;
  const crossing = walls.some(([a, b], i) => walls.some(([c, d], j) => {
    if (j <= i) return false;
    // Neighbours share one corner; a wall that runs back over the one before it is as wrong as a crossing.
    if (j === i + 1) return onEdge(a, b, d) || onEdge(c, d, a);
    if (i === 0 && j === last) return onEdge(a, b, c) || onEdge(c, d, b);
    return cross(a, b, c, d) || onEdge(a, b, c) || onEdge(a, b, d) || onEdge(c, d, a) || onEdge(c, d, b);
  }));
  if (crossing) return 'crosses';
  return others.some((other) => !other.some(isBlank) && overlap(ring, other.map(whole))) ? 'overlaps' : null;
}

/** The place meant by a point close to other rooms: their corner, else their wall, else the line of the corners before and after it. */
export function snapped(p: Point, others: readonly Ring[], beside: readonly Point[], reach: number): Point {
  const far = ([x, y]: Point) => Math.hypot(x - p[0], y - p[1]);
  const nearest = (all: Point[]) => all.reduce<Point | null>((best, q) => (far(q) <= reach && (!best || far(q) < far(best)) ? q : best), null);
  const corner = nearest([...others.flat(), ...beside]);
  if (corner) return corner;
  const foot = nearest(others.flatMap((ring) => edges(ring).map(([a, b]): Point => {
    const [dx, dy] = [b[0] - a[0], b[1] - a[1]];
    const along = Math.max(0, Math.min(1, ((p[0] - a[0]) * dx + (p[1] - a[1]) * dy) / (dx * dx + dy * dy || 1)));
    return [a[0] + along * dx, a[1] + along * dy];
  })));
  if (foot) return outside(foot, others);
  const line = (axis: 0 | 1) => beside.find((q) => Math.abs(q[axis] - p[axis]) <= reach)?.[axis] ?? p[axis];
  return [mm(line(0)), mm(line(1))];
}

/** The millimetre next to a wall that is not inside the room: a rounded point on a slanted wall may be. */
function outside(p: Point, others: readonly Ring[]): Point {
  const rings = others.map((ring) => ring.map(whole));
  const [x, y] = whole(p);
  const around = [-1, 0, 1].flatMap((dx) => [-1, 0, 1].map((dy): Point => [x + dx, y + dy]))
    .sort((a, b) => Math.hypot(a[0] - p[0] * 1000, a[1] - p[1] * 1000) - Math.hypot(b[0] - p[0] * 1000, b[1] - p[1] * 1000));
  const free = around.find((q) => rings.every((ring) => within(ring, q) !== 'in')) ?? [x, y];
  return [free[0] / 1000, free[1] / 1000];
}
