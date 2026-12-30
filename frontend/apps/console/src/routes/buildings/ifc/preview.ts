// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the reader found, laid into a building's frame for someone to look at before anything is saved:
// the rooms of the storey chosen as ground, and those of it that cannot be rooms, each with the reason.
// Outlines are never repaired: a room that cannot stay as the file has it is left out.
import { groundOf } from '../floor-selection';
import { NO_PICTURE_YET, hasPicture, lieOf, withFloor, type Floor, type PlanDocument } from '../plan-document';
import { isBlank, ringProblem, type Ring } from '../rings';
import { mm, reachesOutside, type Point } from '../transform';
import type { TracedRoom } from '../RoomTracer';
import type { FileAnswer, Storey, Unread } from './read-file';

/** A place in the file and the same place in the building's frame, both in metres. */
export type Landmark = { file: Point; plan: Point };
export type Refused = Unread | 'storey' | 'unnamed' | 'outside' | 'few' | 'many' | 'crosses' | 'overlaps' | 'blank' | 'budget' | 'unidentified' | 'known';

export interface Preview {
  /** `space` indexes the answer's spaces. The key says which room of which building it is in the file. */
  rooms: { space: number; key: string; name: string; polygon: Point[] }[];
  /** The rooms of the ground storey that are left out, and those no one storey can be told for. */
  rejected: { space: number; reason: Refused }[];
  backdrop: Floor['backdrop'];
  /** The highest of the rooms, for a plan nobody has begun. Null where the floor keeps the height it has. */
  height: number | null;
  /** By how many metres the two landmarks are further apart in the one than in the other. */
  misfit: number;
}

// The server's limits.
const MOST_ROOMS = 2000;
const FURTHEST = 10_000; // metres from the origin
const MOST_PIXELS = 39_000_000; // below the server's 40 million, to have room to round up
/** Of the whole plan as UTF-8. The server takes 1 MiB, and may write a few characters longer. */
const MOST_TEXT = 1_000_000;
const MOST_NAME = 128;

const DIGITS = '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_$';
/** An ID of the file, in the digits a room key may have. It can be turned back into the ID. */
const hex = (id: string) => [...id].reduce((all, digit) => all * 64n + BigInt(DIGITS.indexOf(digit)), 0n).toString(16).padStart(32, '0');

/** Nothing was drawn or placed on any floor yet, so the file may say where the plan's zero point is. */
export const isEmpty = (plan: PlanDocument) => plan.floors.every((floor) => !hasPicture(floor) && floor.rooms.length === 0);

/** For each storey its height in metres above the ground; null where the file does not say. */
export const heightsFrom = (storeys: readonly Storey[], ground: number) => storeys.map(({ elevation }) => {
  const base = storeys[ground].elevation;
  return elevation === null || base === null ? null : mm(elevation - base);
});

/** Landmarks that put the lower left corner of these outlines on the zero point and turn nothing. */
export function plainLandmarks(outlines: readonly (readonly Point[])[]): [Landmark, Landmark] {
  let [left, right, bottom] = [Infinity, -Infinity, Infinity];
  for (const [x, y] of outlines.flat()) [left, right, bottom] = [Math.min(left, x), Math.max(right, x), Math.min(bottom, y)];
  if (left > right) [left, right, bottom] = [0, 0, 0];
  const [from, along] = [[mm(left), mm(bottom)] as Point, mm(Math.max(1, right - left))];
  return [{ file: from, plan: [0, 0] }, { file: [mm(from[0] + along), from[1]], plan: [along, 0] }];
}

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

/** A backdrop without a picture that covers these points and `from` with a metre to spare. */
export function paper(points: readonly Point[], from: Point = [0, 0]): Floor['backdrop'] {
  let [left, right, bottom, top] = [from[0], from[0], from[1], from[1]];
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
 * Null when the landmarks give no direction or `ground` is no storey of the file. The rooms are for the
 * ground floor of `plan`: what is there stays as it is. If it has a picture, rooms have to lie on it.
 */
export function previewOf({ storeys, spaces }: FileAnswer, ground: number, marks: readonly [Landmark, Landmark], plan: PlanDocument): Preview | null {
  const to = laid(marks);
  if (!to || !storeys[ground]) return null;
  const floor = groundOf(plan.floors);
  const size = (what: unknown) => new TextEncoder().encode(JSON.stringify(what)).length;
  const boxOf = (ring: Ring) => {
    const [across, up] = [ring.map(([x]) => x), ring.map(([, y]) => y)];
    return [Math.min(...across), Math.max(...across), Math.min(...up), Math.max(...up)];
  };
  const keys = spaces.map(({ id, storey }) => {
    const building = storey === null ? null : storeys[storey].building;
    return id && building && `ifc-${hex(building)}-${hex(id)}`;
  });
  const times = new Map<string | null, number>();
  for (const key of keys) times.set(key, (times.get(key) ?? 0) + 1);
  const known = new Set(plan.floors.flatMap((of) => of.rooms.map(({ key }) => key)));
  const rooms: Preview['rooms'] = [];
  /** The rooms that are there, then those that come in. */
  const taken = floor.rooms.map(({ polygon }) => ({ polygon, box: boxOf(polygon) }));
  const rejected: Preview['rejected'] = [];
  let height = 0;
  let text = size(plan);
  spaces.forEach((space, index) => {
    const refuse = (reason: Refused) => rejected.push({ space: index, reason });
    if (space.storey === null) return refuse('storey');
    if (space.storey !== ground) return;
    if (!space.outline) return refuse(space.problem!);
    const name = (space.name?.trim() || space.number?.trim() || '').split('\0').join('');
    if (!name || [...name].length > MOST_NAME) return refuse('unnamed');
    const key = keys[index];
    if (!key || times.get(key)! > 1) return refuse('unidentified');
    if (known.has(key)) return refuse('known');
    const polygon = space.outline.map(to.place);
    if (polygon.some((point) => !(Math.hypot(...point) <= FURTHEST))) return refuse('outside');
    const box = boxOf(polygon);
    // Only rooms whose bounds cross this one's can overlap it.
    const near = taken.filter(({ box: other }) => other[0] < box[1] && box[0] < other[1] && other[2] < box[3] && box[2] < other[3]);
    const problem = ringProblem(polygon, near.map((room) => room.polygon));
    if (problem) return refuse(problem);
    if (hasPicture(floor) && reachesOutside(polygon, lieOf(floor), floor.backdrop)) return refuse('outside');
    const more = size(asRoom({ key, name, polygon })) + 1;
    if (known.size + rooms.length >= MOST_ROOMS || text + more > MOST_TEXT) return refuse('budget');
    text += more;
    height = Math.max(height, space.height!);
    rooms.push({ space: index, key, name, polygon });
    taken.push({ polygon, box });
  });
  return {
    rooms,
    rejected,
    backdrop: hasPicture(floor) ? floor.backdrop : paper(taken.flatMap(({ polygon }) => polygon.filter((corner) => !isBlank(corner)))),
    // The server takes a floor from 0.1 metres high.
    height: plan.floors.length > 1 || !isEmpty(plan) ? null : height >= 0.1 ? mm(height) : 3,
    misfit: to.misfit,
  };
}

const asRoom = ({ key, name, polygon }: Omit<Preview['rooms'][number], 'space'>): TracedRoom => ({ key, name, kind: 'ROOM', polygon });

/** The plan with these rooms on its ground floor, after the ones that are there. */
export function withRooms(plan: PlanDocument, { rooms, backdrop, height }: Preview): PlanDocument {
  const floor = groundOf(plan.floors);
  return withFloor(plan, floor.key, { backdrop, height: height ?? floor.height, rooms: [...floor.rooms, ...rooms.map(asRoom)] });
}
