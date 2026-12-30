// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Several storeys of a file laid into one plan, one after the other. Each is looked at in the plan as the
// ones before it would leave it, so the limits and the keys count for the whole building. It is one new
// plan or none: nothing is taken storey by storey.
import { byElevation, groundOf } from '../floor-selection';
import { MAX_FLOORS, NEW_HEIGHT, floorProblem, noPicture, withFloor, withFloors, type Floor, type PlanDocument } from '../plan-document';
import { mm } from '../transform';
import type { Taken } from './compare';
import { IMPORTED, LOWEST, MOST_BYTES, MOST_ROOMS, heightsFrom, indexOf, previewOf, scoped, sizeOf, withRooms, type Landmark, type Preview } from './preview';
import type { FileAnswer, Storey } from './read-file';

const LEVEL = 0.0101; // metres between two floors that are one

/** Whether a storey can be a floor beside the ground floor: it needs a height, and an ID of its own to be known by next time. */
export const mayTake = (storeys: readonly Storey[], ground: number, storey: number) => {
  const { id, building, elevation } = storeys[storey];
  return !!id && !!building && building === storeys[ground].building && elevation !== null && storeys[ground].elevation !== null && storeys.filter((other) => other.id === id).length === 1;
};

type Home = Floor | 'split' | undefined;
let last: { answer: FileAnswer; ground: number; plan: PlanDocument; homes: Home[] } | undefined;

/**
 * The floor each storey goes into: the one it made before, else the one where its rooms are, else one drawn
 * by hand at the same height. `split` where its rooms do not tell: they are on several floors, or on one with
 * those of another storey that the height does not tell apart either.
 */
function homesOf(answer: FileAnswer, ground: number, plan: PlanDocument): Home[] {
  if (last?.answer === answer && last.ground === ground && last.plan === plan) return last.homes;
  const { storeys, spaces } = answer;
  const { keys, own } = indexOf(answer);
  const heights = heightsFrom(storeys, ground);
  const byKey = new Map(plan.floors.map((floor) => [floor.key, floor]));
  const drawn = plan.floors.filter(({ key, order }) => order !== 0 && !IMPORTED.test(key));
  const level = (floor: Floor, i: number) => heights[i] !== null && Math.abs(floor.z - heights[i]) < LEVEL;
  const made = storeys.map(({ id, building }) => (id && building ? byKey.get(scoped(building, id)) : undefined));
  const roomAt = new Map(drawn.flatMap((floor) => floor.rooms.map(({ key }) => [key, floor] as const)));
  const lived = storeys.map(() => new Set<Floor>());
  spaces.forEach(({ storey }, i) => {
    const floor = storey !== null && storey !== ground && !made[storey] && own[i] && roomAt.get(keys[i]!);
    if (floor) lived[storey].add(floor);
  });
  const homes = storeys.map((_, i): Home => {
    if (i === ground) return groundOf(plan.floors);
    if (made[i] && made[i].order !== 0) return made[i];
    if (lived[i].size > 1) return 'split';
    for (const floor of lived[i]) {
      const both = storeys.flatMap((_, n) => (lived[n].has(floor) ? [n] : []));
      if (both.length === 1) return floor;
      const right = both.filter((n) => level(floor, n));
      if (right.length !== 1) return 'split';
      if (right[0] === i) return floor;
    }
    // One with rooms of another storey is not free, wherever it lies.
    return drawn.find((floor) => level(floor, i) && !lived.some((floors) => floors.has(floor)));
  });
  last = { answer, ground, plan, homes };
  return homes;
}
export const floorOf = (answer: FileAnswer, ground: number, storey: number, plan: PlanDocument): Home => homesOf(answer, ground, plan)[storey];

export interface Part {
  storey: number;
  marks: readonly [Landmark, Landmark] | null;
  taken?: Taken;
}

export interface Staged {
  plan: PlanDocument;
  /** Per part, the ground floor first. The preview is null while its landmarks are not set. */
  parts: { storey: number; floor: string; isNew: boolean; isSplit?: boolean; preview: Preview | null }[];
  /** New floors do not fit between the others. */
  problem: ReturnType<typeof floorProblem>;
  /** The limit of the server that the whole plan is over. */
  over: 'floors' | 'rooms' | 'bytes' | null;
}

function limitOf(plan: PlanDocument): Staged['over'] {
  if (plan.floors.length > MAX_FLOORS) return 'floors';
  if (plan.floors.reduce((sum, { rooms }) => sum + rooms.length, 0) > MOST_ROOMS) return 'rooms';
  return sizeOf(plan) > MOST_BYTES ? 'bytes' : null;
}

/** The plan with these storeys. `parts` has the ground floor first. */
export function staged(answer: FileAnswer, ground: number, parts: readonly Part[], plan: PlanDocument, nameOf: (order: number) => string): Staged {
  const heights = heightsFrom(answer.storeys, ground);
  /** The floors whose height is the file's. */
  const measured = new Set<string>();
  const used = new Set<string>();
  let next = plan;
  const done = parts.map(({ storey, marks, taken }) => {
    const known = floorOf(answer, ground, storey, plan);
    if (known === 'split') return { storey, floor: '', isNew: false, isSplit: true, preview: null };
    const isNew = !known || used.has(known.key);
    const { id, building, name } = answer.storeys[storey];
    const key = isNew ? scoped(building!, id!) : known.key;
    if (isNew) next = withFloors(next, [...next.floors, { key, name: name?.trim() ?? '', short: '', order: 1, z: heights[storey]!, height: NEW_HEIGHT, backdrop: noPicture(), rooms: [] }]);
    used.add(key);
    const preview = marks && previewOf(answer, storey, marks, next, taken, key);
    if (preview) next = withRooms(next, preview);
    if (preview && isNew && preview.highest >= LOWEST) next = withFloor(next, key, { height: mm(preview.highest) });
    if (isNew || (preview && preview.height !== null)) measured.add(key);
    return { storey, floor: key, isNew, preview };
  });
  const added = new Set(done.filter(({ isNew }) => isNew).map(({ floor }) => floor));
  if (added.size === 0) return { plan: next, parts: done, problem: null, over: limitOf(next) };

  const up = byElevation(next.floors);
  const zero = up.indexOf(groundOf(next.floors));
  const shorts = new Set(plan.floors.map(({ short }) => short.trim()));
  const floors = new Map(up.map((floor, i) => {
    const order = i - zero;
    const change: Partial<Floor> = { order };
    // A room may be higher than its storey, a floor may not.
    const above = up[i + 1] && mm(mm(up[i + 1].z) - mm(floor.z));
    if (measured.has(floor.key) && above >= LOWEST && above < floor.height) change.height = above;
    if (added.has(floor.key)) {
      let number = order;
      while (shorts.has(String(number))) number += order < 0 ? -1 : 1;
      shorts.add(String(number));
      Object.assign(change, { short: String(number), name: floor.name || nameOf(number) });
    }
    return [floor.key, { ...floor, ...change }];
  }));
  next = { ...next, floors: next.floors.map(({ key }) => floors.get(key)!) };
  return { plan: next, parts: done, problem: floorProblem(next.floors), over: limitOf(next) };
}
