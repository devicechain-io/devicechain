// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Where everything in the stacked building goes, without three.js, so that it can be tested without a
// screen. The plan is in metres with z up; three.js has y up. `toWorld` is the one place that turns one
// into the other.
import type { DeviceState } from '../live';
import { holds } from '../rings';
import type { Point } from '../transform';
import type { Wall } from './walls';

export type Corner = { x: number; y: number };

/** What the drawing needs of a floor. A published floor fits. */
export interface StackFloor {
  key: string;
  name: string;
  short: string;
  order: number;
  /** Metres above the ground floor. */
  z: number;
  height: number;
  rooms: readonly { key: string; name: string; polygon: readonly Corner[] }[];
}

/** `stack`: flat floors pulled apart. `full`: floors where they really are, the ones above the chosen one taken off. */
export type StackKind = 'stack' | 'full';
export type World = readonly [number, number, number];

export interface Extent {
  centre: Point;
  width: number;
  depth: number;
}

export function extentOf(floors: readonly StackFloor[]): Extent {
  let [left, right, near, far] = [Infinity, -Infinity, Infinity, -Infinity];
  for (const { rooms } of floors) for (const { polygon } of rooms) for (const { x, y } of polygon) {
    left = Math.min(left, x); right = Math.max(right, x); near = Math.min(near, y); far = Math.max(far, y);
  }
  if (left > right) return { centre: [0, 0], width: 10, depth: 10 };
  return { centre: [(left + right) / 2, (near + far) / 2], width: right - left, depth: far - near };
}

export const toWorld = ([x, y]: Point, up: number, { centre }: Extent): World => [x - centre[0], up, centre[1] - y];
const toPlan = ([x, , z]: World, { centre }: Extent): Point => [x + centre[0], centre[1] - z];

/** The height at which each floor is drawn. `floors` go from the lowest up. */
export function levelsOf(floors: readonly StackFloor[], kind: StackKind, chosen: number, { width, depth }: Extent): number[] {
  if (kind === 'full') return floors.map(({ z }) => z);
  const side = Math.sqrt(width * depth);
  // A tower would become a thin line: its floors lie closer. The chosen one is always laid open.
  const gap = Math.min(side * 0.5, (side * 3) / floors.length);
  return floors.map((_, i) => i * gap + (i > chosen ? side * 0.8 - gap : 0));
}

/** Whether a floor is drawn at all. */
export const isShown = (index: number, kind: StackKind, chosen: number) => kind === 'stack' || index <= chosen;

// ---- Shapes ---------------------------------------------------------------

/** Triangles without an index: three numbers of `position` and one of `shade` for a corner. */
export interface Shape {
  position: Float32Array;
  /** How bright a corner is, 1 for a face that looks up. The colours of the theme are multiplied by it. */
  shade: Float32Array;
}

export interface FloorShape {
  /** The rooms, then the edge of the slab from `edge` on. */
  ground: Shape;
  edge: number;
  /** Which corners of `ground` belong to which room, in the order of the rooms. */
  rooms: { key: string; start: number; count: number }[];
  /** One metre high, to be stretched. The outer ones first. */
  walls: Shape;
  outerWalls: number;
}

/** Metres of floor under a room, seen from the side. */
export const SLAB = 0.3;
const WALL = 0.14;
/** Light from the front left: how bright a side is that looks along (x, y) of the plan. */
const lit = (x: number, y: number) => 0.68 + 0.12 * -y + 0.06 * -x;

class Builder {
  position: number[] = [];
  shade: number[] = [];
  get count() { return this.shade.length; }
  triangle(shade: number, a: World, b: World, c: World) {
    this.position.push(a[0], a[1], a[2], b[0], b[1], b[2], c[0], c[1], c[2]);
    this.shade.push(shade, shade, shade);
  }
  quad(shade: number, a: World, b: World, c: World, d: World) {
    this.triangle(shade, a, b, c);
    this.triangle(shade, a, c, d);
  }
  done = (): Shape => ({ position: new Float32Array(this.position), shade: new Float32Array(this.shade) });
}

/** The shape of one floor at height 0. `triangulate` answers corner numbers, three for a triangle. */
export function shapeOf({ rooms }: StackFloor, walls: readonly Wall[], extent: Extent, triangulate: (ring: readonly Corner[]) => number[][]): FloorShape {
  const ground = new Builder();
  const parts = rooms.map(({ key, polygon }) => {
    const start = ground.count;
    for (const triangle of triangulate(polygon)) {
      const [a, b, c] = triangle.map((i) => toWorld([polygon[i].x, polygon[i].y], 0, extent));
      ground.triangle(1, a, b, c);
    }
    return { key, start, count: ground.count - start };
  });
  const edge = ground.count;
  const raised = new Builder();
  let outerWalls = 0;
  for (const { from, to, outer } of [...walls.filter((w) => w.outer), ...walls.filter((w) => !w.outer)]) {
    const length = Math.hypot(to[0] - from[0], to[1] - from[1]);
    const [ux, uy] = [((to[0] - from[0]) / length) * (WALL / 2), ((to[1] - from[1]) / length) * (WALL / 2)];
    // Half its thickness longer at both ends, so that two walls close their corner.
    const foot: Point[] = [
      [from[0] - ux - uy, from[1] - uy + ux], [to[0] + ux - uy, to[1] + uy + ux],
      [to[0] + ux + uy, to[1] + uy - ux], [from[0] - ux + uy, from[1] - uy - ux],
    ];
    const [low, high] = [0, 1].map((up) => foot.map((corner) => toWorld(corner, up, extent)));
    raised.quad(1, high[0], high[1], high[2], high[3]);
    [[-uy, ux], [ux, uy], [uy, -ux], [-ux, -uy]].forEach(([x, y], i) => {
      const shade = lit(x / (WALL / 2), y / (WALL / 2));
      raised.quad(shade, low[i], low[(i + 1) % 4], high[(i + 1) % 4], high[i]);
      if (!outer || i !== 2) return;
      // A little outside the wall below it, or the two would flicker.
      const side = (corner: number, up: number) => toWorld([foot[corner][0] + x / 7, foot[corner][1] + y / 7], up, extent);
      ground.quad(shade, side(2, -SLAB), side(3, -SLAB), side(3, 0), side(2, 0));
    });
    if (outer) outerWalls = raised.count;
  }
  return { ground: ground.done(), edge, rooms: parts, walls: raised.done(), outerWalls };
}

// ---- How much is drawn ----------------------------------------------------

export interface Limits {
  triangles: number;
  /** Buttons over the drawing: more would be slow to move and hard to hit. */
  pins: number;
  /** Whether floors other than the chosen one have their inner walls and small dots. */
  everywhere: boolean;
  maxPixelRatio: number;
}

export const DESKTOP: Limits = { triangles: 1_000_000, pins: 150, everywhere: true, maxPixelRatio: 2 };
export const PHONE: Limits = { triangles: 150_000, pins: 40, everywhere: false, maxPixelRatio: 1.5 };

/** `rooms`: the coloured shapes alone. `outline`: with the edge of the slab and the outer walls. `all`: with every wall. */
export type Detail = 'hidden' | 'rooms' | 'outline' | 'all';

/** What to draw of each floor. The chosen one comes first and then its neighbours, until the triangles are used up. */
export function detailsOf(shapes: readonly Pick<FloorShape, 'ground' | 'edge' | 'walls' | 'outerWalls'>[], kind: StackKind, chosen: number, limits: Limits): Detail[] {
  const details = shapes.map((_, i): Detail => (isShown(i, kind, chosen) ? 'rooms' : 'hidden'));
  let left = limits.triangles - shapes.reduce((sum, { edge }, i) => sum + (details[i] === 'hidden' ? 0 : edge / 3), 0);
  const order = shapes.map((_, i) => i).filter((i) => details[i] !== 'hidden').sort((a, b) => Math.abs(a - chosen) - Math.abs(b - chosen));
  for (const i of order) {
    const { ground, edge, walls, outerWalls } = shapes[i];
    const slab = (ground.shade.length - edge) / 3;
    const options: [Detail, number][] = [['outline', slab + outerWalls / 3]];
    if (limits.everywhere || i === chosen) options.unshift(['all', slab + walls.shade.length / 3]);
    const best = options.find(([, triangles]) => triangles <= left);
    if (!best) continue;
    details[i] = best[0];
    left -= best[1];
  }
  return details;
}

export interface Marked {
  token: string;
  floor: string | null;
  room: string | null;
  /** Up from the floor the device is on. */
  point: { x: number; y: number; z: number } | null;
  state: DeviceState;
}

const URGENT: Record<DeviceState, number> = { alarm: 0, warning: 1, reporting: 2, silent: 2 };

/**
 * Which devices get a marker to press and which a small dot. Devices without a place, or whose place is
 * withheld, get neither, and in the full view only the floor that is looked into has any: the others are
 * inside the building. `unmarked` counts the devices with an alarm that got no marker because there are too
 * many: a wall may hide their dot, so the view has to say it. The markers are in the order of the floors and rooms, for the keyboard.
 */
export function marksOf<D extends Marked>(devices: readonly D[], floors: readonly StackFloor[], kind: StackKind, chosen: { floor: string; device?: string }, limits: Limits): { pins: D[]; dots: D[]; unmarked: number } {
  const index = new Map(floors.map(({ key }, i) => [key, i]));
  const place = new Map(floors.flatMap(({ rooms }) => rooms).map(({ key }, i) => [key, i]));
  const drawn = devices.filter(({ point, room, floor }) => point && room !== null && floor !== null && index.has(floor) && (kind === 'stack' || floor === chosen.floor));
  const wanted = drawn.filter((d) => d.token === chosen.device || d.floor === chosen.floor || URGENT[d.state] < 2)
    .sort((a, b) => Number(b.token === chosen.device) - Number(a.token === chosen.device) || URGENT[a.state] - URGENT[b.state] || Number(b.floor === chosen.floor) - Number(a.floor === chosen.floor))
    .slice(0, limits.pins);
  const pinned = new Set(wanted);
  const dots = drawn.filter((d) => !pinned.has(d) && (limits.everywhere || d.floor === chosen.floor || URGENT[d.state] < 2));
  return {
    pins: wanted.sort((a, b) => place.get(a.room!)! - place.get(b.room!)!),
    dots, unmarked: dots.filter((d) => URGENT[d.state] < 2).length,
  };
}

// ---- The camera -----------------------------------------------------------

/** Where the camera looks at, from where, and how much it sees: `size` is half the height of the picture in metres. */
export interface Aim {
  x: number;
  y: number;
  z: number;
  /** Turn around the building and tilt, in radians. */
  yaw: number;
  pitch: number;
  /** Opening of the lens in degrees. A very narrow one keeps parallel edges parallel. */
  lens: number;
  size: number;
}

/** What someone did to the camera: turned, tilted, zoomed, and moved by metres on the screen. */
export interface Hand { yaw: number; pitch: number; zoom: number; right: number; up: number }
export const STILL: Hand = { yaw: 0, pitch: 0, zoom: 1, right: 0, up: 0 };

const dot = (a: World, b: World) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2];

/** The camera's own directions: towards it, right and up on the screen. */
export function axesOf({ yaw, pitch }: Pick<Aim, 'yaw' | 'pitch'>): { towards: World; right: World; up: World } {
  const [sy, cy, sp, cp] = [Math.sin(yaw), Math.cos(yaw), Math.sin(pitch), Math.cos(pitch)];
  return { towards: [sy * cp, sp, cy * cp], right: [cy, 0, -sy], up: [-sy * sp, cp, -cy * sp] };
}

export const distanceOf = ({ size, lens }: Pick<Aim, 'size' | 'lens'>) => size / Math.tan((lens * Math.PI) / 360);

/** The points the camera has to show: the whole stack, the chosen floor, or in the full view the chosen room. */
export function subjectOf(floors: readonly StackFloor[], levels: readonly number[], kind: StackKind, chosen: { floor: string; room?: string }, extent: Extent): World[] {
  const { centre: [cx, cy], width, depth } = extent;
  let [left, right, near, far] = [cx - width / 2, cx + width / 2, cy - depth / 2, cy + depth / 2];
  const index = Math.max(0, floors.findIndex(({ key }) => key === chosen.floor));
  let [low, high] = [Math.min(...levels), Math.max(...levels)];
  if (kind === 'full') {
    const room = floors[index]?.rooms.find(({ key }) => key === chosen.room);
    low = levels[index];
    high = low + (room ? floors[index].height / 2 : floors[index].height);
    if (room) {
      const aside = Math.max(2, Math.max(width, depth) * 0.08);
      const [xs, ys] = [room.polygon.map(({ x }) => x), room.polygon.map(({ y }) => y)];
      [left, right, near, far] = [Math.max(left, Math.min(...xs) - aside), Math.min(right, Math.max(...xs) + aside), Math.max(near, Math.min(...ys) - aside), Math.min(far, Math.max(...ys) + aside)];
    }
  }
  return [low, high].flatMap((up) => [[left, near], [right, near], [right, far], [left, far]].map(([x, y]) => toWorld([x, y], up, extent)));
}

const VIEW: Record<StackKind, Pick<Aim, 'yaw' | 'pitch' | 'lens'>> = {
  stack: { yaw: -0.62, pitch: 0.56, lens: 2.5 },
  full: { yaw: -0.5, pitch: 0.9, lens: 30 },
};

/** The camera that shows all the points, as large as the picture allows, changed by hand. */
export function aimAt(points: readonly World[], kind: StackKind, aspect: number, hand: Hand): Aim {
  const { lens, ...from } = VIEW[kind];
  const yaw = from.yaw + hand.yaw;
  const pitch = Math.min(1.5, Math.max(0.12, from.pitch + hand.pitch));
  const { towards, right, up } = axesOf({ yaw, pitch });
  const seen = points.map((p) => [dot(p, right), dot(p, up), dot(p, towards)]);
  const middle = [0, 1, 2].map((i) => (Math.min(...seen.map((q) => q[i])) + Math.max(...seen.map((q) => q[i]))) / 2);
  const slope = Math.tan((lens * Math.PI) / 360);
  const fill = 0.86;
  let distance = 1;
  // What is near looks larger, so the middle of the points is not the middle of the picture. A few steps find it.
  for (let step = 0; step < 6; step++) {
    distance = Math.max(1, ...seen.map((q) => Math.max(Math.abs(q[1] - middle[1]), Math.abs(q[0] - middle[0]) / aspect) / (slope * fill) + q[2] - middle[2]));
    for (const i of [0, 1]) {
      const across = seen.map((q) => (q[i] - middle[i]) / (distance - q[2] + middle[2]));
      middle[i] += ((Math.min(...across) + Math.max(...across)) / 2) * distance;
    }
  }
  const at = [middle[0] - hand.right, middle[1] - hand.up, middle[2]];
  const [x, y, z] = [0, 1, 2].map((i) => right[i] * at[0] + up[i] * at[1] + towards[i] * at[2]);
  return { x, y, z, yaw, pitch, lens, size: (distance * slope) / hand.zoom };
}

/** Whether a higher floor may lie between this place and the eye. Goes by the building's outline, not by each room. */
export function isCovered(place: World, towards: World, floor: number, shown: number, level: (floor: number) => number, { width, depth }: Extent): boolean {
  for (let i = floor + 1; i < shown; i++) {
    const far = (level(i) - place[1]) / towards[1];
    if (far > 0 && Math.abs(place[0] + towards[0] * far) < width / 2 && Math.abs(place[2] + towards[2] * far) < depth / 2) return true;
  }
  return false;
}

/** The middle of a room, for its name. None when that lies outside, as in a corner-shaped room. */
export function middleOf(polygon: readonly Corner[]): Point | null {
  let [area, x, y] = [0, 0, 0];
  polygon.forEach((a, i) => {
    const b = polygon[(i + 1) % polygon.length];
    const twice = a.x * b.y - b.x * a.y;
    area += twice; x += (a.x + b.x) * twice; y += (a.y + b.y) * twice;
  });
  const middle: Point = [x / (3 * area), y / (3 * area)];
  return area !== 0 && holds(polygon.map((p): Point => [p.x, p.y]), middle) ? middle : null;
}

// ---- What was pressed -----------------------------------------------------

export interface Hit { floor: string; room?: string }

/**
 * The room a line of sight meets first. Beside every room it is the floor whose place it crosses, so
 * that a gap between rooms still answers.
 */
export function pickAt(from: World, way: World, floors: readonly StackFloor[], levels: readonly number[], kind: StackKind, chosen: number, extent: Extent): Hit | null {
  const hits = floors.flatMap((floor, i) => {
    const far = (levels[i] - from[1]) / way[1];
    if (!isShown(i, kind, chosen) || !(far > 0) || !Number.isFinite(far)) return [];
    return [{ floor, far, at: toPlan([from[0] + way[0] * far, levels[i], from[2] + way[2] * far], extent) }];
  }).sort((a, b) => a.far - b.far);
  for (const { floor, at } of hits) {
    const room = floor.rooms.find(({ polygon }) => holds(polygon.map(({ x, y }): Point => [x, y]), at));
    if (room) return { floor: floor.key, room: room.key };
  }
  const { centre, width, depth } = extent;
  const beside = hits.find(({ at }) => Math.abs(at[0] - centre[0]) <= width / 2 && Math.abs(at[1] - centre[1]) <= depth / 2);
  return beside ? { floor: beside.floor.key } : null;
}
