// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the reader found, laid into a building's frame for someone to look at before anything is saved:
// the rooms of the storey chosen as ground, and those of it that cannot be rooms, each with the reason.
// Outlines are never repaired: a room that cannot stay as the file has it is left out.
import { NO_PICTURE_YET, type Floor } from '../plan-document';
import { ringProblem } from '../rings';
import { mm, reachesOutside, type Point } from '../transform';
import type { FileAnswer, Unread } from './read-file';

/** A place in the file and the same place in the building's frame, both in metres. */
export type Landmark = { file: Point; plan: Point };
export type Refused = Unread | 'storey' | 'unnamed' | 'outside' | 'few' | 'many' | 'crosses' | 'overlaps' | 'blank' | 'budget';

export interface Preview {
  /** For each storey of the file, its height in metres above the chosen ground; null where the file does not say. */
  storeys: (number | null)[];
  /** `space` indexes the answer's spaces. */
  rooms: { space: number; name: string; polygon: Point[] }[];
  /** The rooms of the ground storey that are left out, and those no one storey can be told for. */
  rejected: { space: number; reason: Refused }[];
  backdrop: Floor['backdrop'];
  /** The highest of the rooms, for the floor's height. */
  height: number;
  /** By how many metres the two landmarks are further apart in the one than in the other. */
  misfit: number;
}

// The server's limits.
const MOST_ROOMS = 2000;
const FURTHEST = 10_000; // metres from the origin
const MOST_PIXELS = 39_000_000; // below the server's 40 million, to have room to round up
/** Of the rooms as text: the plan may be 1 MiB with everything else in it. */
const MOST_TEXT = 1_000_000;

/** Turns and moves the file's metres so that the first landmark lands on its place and the second in its direction. */
function laid([one, two]: readonly [Landmark, Landmark]) {
  const [run, drawn] = (['file', 'plan'] as const).map((side) => [two[side][0] - one[side][0], two[side][1] - one[side][1]]);
  const [far, near] = [Math.hypot(...run), Math.hypot(...drawn)];
  if (![...one.plan, ...one.file, far, near].every(Number.isFinite) || far < 0.1 || near < 0.1) return null;
  const turn = Math.atan2(drawn[1], drawn[0]) - Math.atan2(run[1], run[0]);
  const [cos, sin] = [Math.cos(turn), Math.sin(turn)];
  return {
    misfit: Math.abs(near - far),
    // Rounded here, once: everything after looks at the numbers that would be saved.
    place: ([x, y]: Point): Point => {
      const [a, b] = [x - one.file[0], y - one.file[1]];
      return [mm(one.plan[0] + a * cos - b * sin), mm(one.plan[1] + a * sin + b * cos)];
    },
  };
}

/** A backdrop without a picture that covers the origin and these points with a metre to spare. */
function paper(points: readonly Point[]): Floor['backdrop'] {
  let [left, right, bottom, top] = [0, 0, 0, 0];
  for (const [x, y] of points) {
    [left, right, bottom, top] = [Math.min(left, x), Math.max(right, x), Math.min(bottom, y), Math.max(top, y)];
  }
  [left, right, bottom, top] = [left - 1, right + 1, bottom - 1, top + 1];
  const scale = Math.ceil(Math.max(0.01, Math.sqrt(((right - left) * (top - bottom)) / MOST_PIXELS)) * 10_000) / 10_000;
  return {
    pictureToken: NO_PICTURE_YET, widthPx: Math.ceil((right - left) / scale), heightPx: Math.ceil((top - bottom) / scale),
    origin: [-left / scale, top / scale], metresPerPixel: scale, turnDegrees: 0,
  };
}

/**
 * Null when the landmarks give no direction or `ground` is no storey of the file. `drawn` is the backdrop
 * of a floor that has a picture: it stays as it is, and rooms have to lie on it.
 */
export function previewOf({ storeys, spaces }: FileAnswer, ground: number, marks: readonly [Landmark, Landmark], drawn?: Floor['backdrop']): Preview | null {
  const to = laid(marks);
  if (!to || !storeys[ground]) return null;
  const base = storeys[ground].elevation;
  const rooms: Preview['rooms'] = [];
  const boxes: number[][] = [];
  const rejected: Preview['rejected'] = [];
  let height = 0;
  let text = 0;
  spaces.forEach((space, index) => {
    const refuse = (reason: Refused) => rejected.push({ space: index, reason });
    if (space.storey === null) return refuse('storey');
    if (space.storey !== ground) return;
    if (!space.outline) return refuse(space.problem!);
    const name = (space.name?.trim() || space.number?.trim() || '').split('\0').join('');
    if (!name) return refuse('unnamed');
    const polygon = space.outline.map(to.place);
    if (polygon.some((point) => !(Math.hypot(...point) <= FURTHEST))) return refuse('outside');
    const across = polygon.map(([x]) => x);
    const up = polygon.map(([, y]) => y);
    const box = [Math.min(...across), Math.max(...across), Math.min(...up), Math.max(...up)];
    // Only rooms whose bounds cross this one's can overlap it.
    const near = rooms.filter((_, i) => boxes[i][0] < box[1] && box[0] < boxes[i][1] && boxes[i][2] < box[3] && box[2] < boxes[i][3]);
    const problem = ringProblem(polygon, near.map((room) => room.polygon));
    if (problem) return refuse(problem);
    const lie = drawn && { originX: drawn.origin[0], originY: drawn.origin[1], metresPerPixel: drawn.metresPerPixel, turnDegrees: drawn.turnDegrees };
    if (lie && reachesOutside(polygon, lie, drawn)) return refuse('outside');
    const size = JSON.stringify([name, polygon]).length;
    if (rooms.length >= MOST_ROOMS || text + size > MOST_TEXT) return refuse('budget');
    text += size;
    height = Math.max(height, space.height!);
    rooms.push({ space: index, name, polygon });
    boxes.push(box);
  });
  return {
    storeys: storeys.map(({ elevation }) => (elevation === null || base === null ? null : mm(elevation - base))),
    rooms,
    rejected,
    backdrop: drawn ?? paper(rooms.flatMap((room) => room.polygon)),
    // The server takes a floor from 0.1 metres high.
    height: height >= 0.1 ? mm(height) : 3,
    misfit: to.misfit,
  };
}
