// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the reader found, laid into a building's frame for someone to look at before anything is saved:
// the rooms of the storey chosen as ground, and those of it that cannot be rooms, each with the reason.
// Outlines are never repaired: a room that cannot stay as the file has it is left out.
import { groundOf } from '../floor-selection';
import { NEW_HEIGHT, NO_PICTURE_YET, hasPicture, lieOf, withFloor, type Floor, type PlanDocument } from '../plan-document';
import { isBlank, ringProblem } from '../rings';
import { mm, reachesOutside, type Point } from '../transform';
import type { TracedRoom } from '../RoomTracer';
import { changeOf, tookOf, withChange, type Changed, type Taken } from './compare';
import { overlapping } from './overlapping';
import type { FileAnswer, Storey, Unread } from './read-file';

/** A place in the file and the same place in the building's frame, both in metres. */
export type Landmark = { file: Point; plan: Point };
export type Refused = Unread | 'storey' | 'unnamed' | 'outside' | 'few' | 'many' | 'crosses' | 'overlaps' | 'blank' | 'budget' | 'unidentified' | 'known' | 'unchecked' | 'elsewhere';

export interface Preview {
  /** `space` indexes the answer's spaces. The key says which room of which building it is in the file. */
  rooms: { space: number; key: string; name: string; polygon: Point[] }[];
  /** The rooms of the storey that are left out, and those no one storey can be told for. */
  rejected: { space: number; reason: Refused }[];
  /** Rooms of the plan's floor that came from this building: what the file says about them now. */
  changed: Changed<Refused>[];
  unchanged: number;
  /** The file does not have them any more, as far as that can be told. */
  missing: { room: TracedRoom; took: boolean }[];
  /** The file has them, but not as something that can be a room of this floor. They stay as they are. */
  unresolved: { room: TracedRoom; reason: Refused }[];
  /** The file has rooms without an ID of their own. Any of them may be a missing one, so none of those can be removed. */
  unsure: boolean;
  /** The file does not say which building this is, so nothing was compared. */
  unclear: boolean;
  /** How many rooms came from another building's file. Nothing is said about them. */
  foreign: number;
  /** All of them lie differently, so probably the landmarks do. */
  shifted: boolean;
  /** The rooms that were there, with what was taken for them. */
  kept: TracedRoom[];
  backdrop: Floor['backdrop'];
  /** The highest of the rooms, for a plan nobody has begun. Null where the floor keeps the height it has: it was chosen, or theirs is too low for a floor. */
  height: number | null;
  /** The highest of the rooms, zero without any. */
  highest: number;
  /** The floor of the plan they are for. */
  floor: string;
  /** By how many metres the two landmarks are further apart in the one than in the other. */
  misfit: number;
}

// The server's limits.
export const MOST_ROOMS = 2000;
const FURTHEST = 10_000; // metres from the origin
const MOST_PIXELS = 39_000_000; // below the server's 40 million, to have room to round up
export const LOWEST = 0.1; // metres, a floor
const HIGHEST = 10_000; // metres, a floor on the ground
/** The server writes a plan of 1 MiB at most. What else changes with the rooms, the backdrop above all, takes less than the rest. */
export const MOST_BYTES = 1_048_576;
const MOST_TEXT = MOST_BYTES - 4096;
/** The bytes of this as the server writes it, which spells these five characters in six. */
const written = (what: unknown) => new TextEncoder().encode(JSON.stringify(what).replace(/[<>&\u2028\u2029]/g, '\\u0000')).length;

const sizes = new WeakMap<TracedRoom, number>();
/** The bytes of a plan. Most of them are its rooms, and those are counted once each. */
export function sizeOf(plan: PlanDocument): number {
  let size = written({ ...plan, floors: plan.floors.map((floor) => ({ ...floor, rooms: [] })) });
  for (const { rooms } of plan.floors) {
    for (const room of rooms) {
      const own = sizes.get(room) ?? written(room);
      sizes.set(room, own);
      size += own + 1;
    }
    if (rooms.length > 0) size -= 1; // no comma after the last
  }
  return size;
}

const DIGITS = '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_$';
/** An ID of the file, in the digits a room key may have. It can be turned back into the ID. */
const hex = (id: string) => [...id].reduce((all, digit) => all * 64n + BigInt(DIGITS.indexOf(digit)), 0n).toString(16).padStart(32, '0');

export const IMPORTED = /^ifc-[0-9a-f]{32}-[0-9a-f]{32}$/;

/** The key of what has this ID in this building of the file, a room or a storey. */
export const scoped = (building: string, id: string) => `ifc-${hex(building)}-${hex(id)}`;

interface FileIndex {
  /** By room: its key in a plan, null without an ID or a building, and its ID as a key spells it. */
  keys: (string | null)[];
  ids: (string | null)[];
  /** By room: no other room can be meant by its ID. */
  own: boolean[];
  /** By storey: its rooms and those on none, in the order of the file. */
  byStorey: number[][];
  /** Where an ID is first, and the IDs that are there more than once. */
  first: Map<string, number>;
  twice: Set<string>;
  /** The buildings that have rooms without an ID of their own; null for those that no building can be told for. */
  doubts: Set<string | null>;
}
const indexes = new WeakMap<FileAnswer, FileIndex>();

/** What is asked of the whole file for every storey and after every change, found once. */
export function indexOf(answer: FileAnswer): FileIndex {
  const known = indexes.get(answer);
  if (known) return known;
  const { storeys, spaces } = answer;
  const buildings = spaces.map(({ storey }) => (storey === null ? null : storeys[storey].building));
  const names = buildings.map((building) => building && `ifc-${hex(building)}-`);
  const ids = spaces.map(({ id }) => id && hex(id));
  const keys = ids.map((id, i) => id && names[i] && names[i] + id);
  const count = (all: readonly (string | null)[]) => all.reduce((times, one) => (one ? times.set(one, (times.get(one) ?? 0) + 1) : times), new Map<string, number>());
  const [inAll, inOne] = [count(ids), count(keys)];
  // The ID of a room that no building can be told for counts in every building.
  const loose = count(ids.map((id, i) => (keys[i] ? null : id)));
  const own = ids.map((id, i) => !!id && (keys[i] ? inOne.get(keys[i]) === 1 && !loose.has(id) : inAll.get(id) === 1));
  const byStorey: number[][] = storeys.map(() => []);
  spaces.forEach(({ storey }, i) => (storey === null ? byStorey : [byStorey[storey]]).forEach((rooms) => rooms.push(i)));
  const first = new Map<string, number>();
  ids.forEach((id, i) => { if (id && !first.has(id)) first.set(id, i); });
  const index = { keys, ids, own, byStorey, first, twice: new Set([...inAll].flatMap(([id, times]) => (times > 1 ? [id] : []))), doubts: new Set(buildings.filter((_, i) => !own[i])) };
  indexes.set(answer, index);
  return index;
}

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
 * Null when the landmarks give no direction or `storey` is none of the file's. The rooms are for the
 * floor `key` of `plan`, the ground floor unless said: what is there stays as it is, except for what is `taken`. If it has a picture,
 * rooms have to lie on it.
 */
export function previewOf(answer: FileAnswer, at: number, marks: readonly [Landmark, Landmark], plan: PlanDocument, taken: Taken = {}, key = groundOf(plan.floors).key): Preview | null {
  const { storeys, spaces } = answer;
  const to = laid(marks);
  const floor = plan.floors.find((of) => of.key === key);
  if (!to || !storeys[at] || !floor) return null;
  const { keys, ids, own, byStorey, first, twice, doubts } = indexOf(answer);
  const known = new Set(plan.floors.flatMap((of) => (of === floor ? [] : of.rooms.map(({ key }) => key))));
  const fit: (Preview['rooms'][number] & { height: number })[] = [];
  let rejected: Preview['rejected'] = [];
  for (const index of byStorey[at]) {
    const space = spaces[index];
    const refuse = (reason: Refused) => rejected.push({ space: index, reason });
    if (space.storey === null) { refuse('storey'); continue; }
    if (!space.outline) { refuse(space.problem!); continue; }
    const name = (space.name?.trim() || space.number?.trim() || '').split('\0').join('');
    if (!name) { refuse('unnamed'); continue; }
    const key = keys[index];
    if (!key || !own[index]) { refuse('unidentified'); continue; }
    if (known.has(key)) { refuse('known'); continue; }
    const polygon = space.outline.map(to.place);
    if (polygon.some((point) => !(Math.hypot(...point) <= FURTHEST)) || mm(space.height!) > HIGHEST) { refuse('outside'); continue; }
    const problem = ringProblem(polygon, []);
    if (problem) { refuse(problem); continue; }
    if (hasPicture(floor) && reachesOutside(polygon, lieOf(floor), floor.backdrop)) { refuse('outside'); continue; }
    fit.push({ space: index, key, name, polygon, height: space.height! });
  }

  // The rooms that came from this building before. A room that is only hard to read is not one that is gone.
  const from = storeys[at].building && `ifc-${hex(storeys[at].building)}-`;
  const unsure = doubts.has(null) || doubts.has(storeys[at].building);
  const [changed, missing, unresolved]: [Preview['changed'], Preview['missing'], Preview['unresolved']] = [[], [], []];
  const stuck = new Set<string | null>();
  let [unchanged, foreign] = [0, 0];
  for (const room of floor.rooms) {
    if (!IMPORTED.test(room.key)) continue;
    if (from === null) continue;
    if (!room.key.startsWith(from)) { foreign += 1; continue; }
    const hit = fit.findIndex(({ key }) => key === room.key);
    const id = room.key.slice(from.length);
    if (hit >= 0) {
      const [found] = fit.splice(hit, 1);
      const change = changeOf(room, found, taken);
      if (change) changed.push(change);
      else unchanged += 1;
    } else if (!first.has(id)) missing.push({ room, took: !unsure && !!tookOf(taken, room).gone });
    else {
      stuck.add(id);
      unresolved.push({ room, reason: twice.has(id) ? 'unidentified' : rejected.find((one) => ids[one.space] === id)?.reason ?? 'elsewhere' });
    }
  }
  rejected = rejected.filter(({ space }) => !stuck.has(ids[space]));
  const gone = new Set(missing.filter(({ took }) => took).map(({ room }) => room));
  const changes = new Map(changed.map((change) => [change.room, change]));
  const kept = floor.rooms.filter((room) => !gone.has(room)).map((room) => (changes.has(room) ? withChange(changes.get(room)!) : room));

  // Looked at together, once, when it is clear which rooms could be there at all. Those that stay come first, then what was taken for others.
  const redrawn = changed.filter(({ took }) => took.outline);
  const moved = new Set(redrawn.map(({ room }) => room.key));
  const there = [...kept.filter(({ key, polygon }) => !moved.has(key) && polygon.length > 2 && !polygon.some(isBlank)).map(({ polygon }) => polygon), ...redrawn.map(({ polygon }) => polygon!)];
  const crossed = overlapping([...there, ...fit.map(({ polygon }) => polygon)]);
  redrawn.forEach((change, i) => { change.problem = crossed.get(there.length - redrawn.length + i); });
  const rooms: Preview['rooms'] = [];
  let height = 0;
  let text = sizeOf(withFloor(plan, floor.key, { rooms: kept }));
  if (text > MOST_TEXT && text > sizeOf(plan)) for (const change of changed) if (change.took.name || change.took.outline) change.problem ??= 'budget';
  const before = known.size + kept.length;
  fit.forEach(({ height: high, ...room }, i) => {
    const size = written(asRoom(room)) + 1;
    const reason = crossed.get(there.length + i) ?? (before + rooms.length >= MOST_ROOMS || text + size > MOST_TEXT ? 'budget' : null);
    if (reason) return void rejected.push({ space: room.space, reason });
    text += size;
    height = Math.max(height, high);
    rooms.push(room);
  });
  rejected.sort((a, b) => a.space - b.space);
  return {
    rooms, rejected, changed, unchanged, missing, unresolved, unsure, unclear: from === null, foreign, kept,
    shifted: changed.length > 1 && unchanged === 0 && changed.every(({ polygon }) => polygon),
    backdrop: hasPicture(floor) ? floor.backdrop : paper([...there, ...rooms.map(({ polygon }) => polygon)].flat()),
    height: plan.floors.length === 1 && isEmpty(plan) && floor.height === NEW_HEIGHT && height >= LOWEST ? mm(height) : null,
    highest: height, floor: key,
    misfit: to.misfit,
  };
}

const asRoom = ({ key, name, polygon }: Omit<Preview['rooms'][number], 'space'>): TracedRoom => ({ key, name, kind: 'ROOM', polygon });

/** The plan with these rooms on their floor, after the ones that were there. */
export function withRooms(plan: PlanDocument, { floor, rooms, kept, backdrop, height }: Preview): PlanDocument {
  return withFloor(plan, floor, { backdrop, ...(height !== null && { height }), rooms: [...kept, ...rooms.map(asRoom)] });
}
