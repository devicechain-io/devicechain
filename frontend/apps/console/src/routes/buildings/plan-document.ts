// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The plan as it is edited and saved, and the unsaved work on one. The server checks every field and
// refuses unknown ones, so the document is kept whole and only what was changed is replaced.
//
// Unsaved work lives in memory only: someone can follow a link and come back to it. It belongs to the
// session it was made in, so after a sign-out or a tenant switch there is nothing to come back to.
import type { Building, BuildingPlan, Session, StoredPicture } from '@/lib/api/buildings';
import type { LocalFrame } from '@/lib/api/local-frames';
import { roomProblems, type TracedRoom, type Under } from './RoomTracer';
import type { Taken } from './ifc/compare';
import type { FileAnswer } from './ifc/read-file';
import type { OpenPlace } from './PointFields';
import { byElevation, groundOf } from './floor-selection';
import { settledBody, settledPipe, type Equipment, type Pipe } from './equipment';
import { holds, isBlank } from './rings';
import { mm, type Backdrop, type Point } from './transform';

export interface PlanDocument {
  /** 1 with one floor, 2 with several, 3 with equipment. */
  schemaVersion: 1 | 2 | 3;
  frame: { id: string; token: string; revision: number; latitude: number; longitude: number; elevationMeters: number; yawDegrees: number };
  /** In the order they were added. The ground floor has order 0 and is always there. */
  floors: Floor[];
  /** There in version 3 alone, even when empty. */
  equipment?: Equipment[];
  pipes?: Pipe[];
}

export interface Floor {
  key: string;
  name: string;
  short: string;
  order: number;
  /** Metres above the ground floor. Not a number while its field is empty. */
  z: number;
  /** Not a number while its field is empty: such a plan is not saved. */
  height: number;
  backdrop: { pictureToken: string; widthPx: number; heightPx: number; origin: Point; metresPerPixel: number; turnDegrees: number };
  rooms: TracedRoom[];
}

/** A building is created before it can hold a picture, and its plan has to name one. */
export const NO_PICTURE_YET = 'no-picture';
/** Of a floor nobody has given a height. */
export const NEW_HEIGHT = 3;

export const noPicture = (): Floor['backdrop'] => ({ pictureToken: NO_PICTURE_YET, widthPx: 1, heightPx: 1, origin: [0, 0], metresPerPixel: 1, turnDegrees: 0 });
export const hasPicture = ({ backdrop }: Floor) => backdrop.pictureToken !== NO_PICTURE_YET;
/** Rooms can be drawn: over a picture, or on the empty paper that rooms from a building file brought along. */
export const hasPaper = (floor: Floor) => hasPicture(floor) || floor.backdrop.widthPx > 1;

/** What a new building starts with: one floor in the frame someone chose, without rooms. */
export function newPlan({ id, token, revision, latitude, longitude, elevationMeters, yawDegrees }: LocalFrame, floor: string): PlanDocument {
  return {
    schemaVersion: 1,
    frame: { id, token, revision, latitude, longitude, elevationMeters, yawDegrees },
    floors: [{
      key: 'ground', name: floor, short: '0', order: 0, z: 0, height: NEW_HEIGHT,
      backdrop: noPicture(), rooms: [],
    }],
  };
}

/**
 * The plan as the server stores it, names without spaces around them and heights in whole millimetres, so
 * that what was sent can be recognised again. The order follows the elevation: it is counted anew only
 * when someone moved a floor past another. What stands on no floor of the plan is left out: nobody could
 * see it, and the server would refuse the whole plan for it.
 */
export function trimmed(plan: PlanDocument): PlanDocument {
  const up = byElevation(plan.floors);
  const inOrder = up.every((floor, i) => i === 0 || up[i - 1].order < floor.order);
  const ground = up.indexOf(groundOf(up));
  const floorOf = ({ floorKey }: Equipment | Pipe) => plan.floors.find(({ key }) => key === floorKey);
  return { ...plan, floors: plan.floors.map((floor) => ({
    ...floor, name: floor.name.trim(), short: floor.short.trim(), z: mm(floor.z), height: mm(floor.height), order: inOrder ? floor.order : up.indexOf(floor) - ground,
    rooms: floor.rooms.map((room) => ({ ...room, name: room.name.trim() })),
  })), ...(plan.equipment && { equipment: plan.equipment.flatMap((body) => { const of = floorOf(body); return of ? settledBody(body, of) : []; }) }),
  ...(plan.pipes && { pipes: plan.pipes.filter(floorOf).map(settledPipe) }) };
}

const byKey = (_: string, value: unknown) => (value && typeof value === 'object' && !Array.isArray(value)
  ? Object.fromEntries(Object.entries(value).sort(([a], [b]) => (a < b ? -1 : 1))) : value);

/** Compares what the plans say. The server gives a stored plan back with its fields in another order. */
export const samePlan = <T extends PlanDocument | TracedRoom>(a: T, b: T) => JSON.stringify(a, byKey) === JSON.stringify(b, byKey);

/** Null for a plan this console does not know how to edit. */
export function parsePlan(text: string): PlanDocument | null {
  const plan = JSON.parse(text) as PlanDocument;
  return (plan.schemaVersion === 1 && plan.floors.length === 1) || plan.schemaVersion === 2 || plan.schemaVersion === 3 ? plan : null;
}

export function lieOf({ backdrop: { origin, metresPerPixel, turnDegrees } }: Pick<Floor, 'backdrop'>): Backdrop {
  return { originX: origin[0], originY: origin[1], metresPerPixel, turnDegrees };
}

/**
 * The devices that lose their place when these floors go live, by the server's own rule: it looks for the
 * floor by its key, then for the room on that floor, then whether the room still holds the device. The
 * same room at the same place on a floor with another key does not keep it.
 */
export const losePlace = (floors: readonly Floor[], placements: BuildingPlan['placements']) => placements.filter(({ floorKey, roomKey, point }) => {
  if (roomKey === null) return false;
  const floor = floors.find(({ key }) => key === floorKey);
  const room = floor?.rooms.find(({ key }) => key === roomKey);
  return !floor || !room || (point !== null && (point.z < 0 || point.z > floor.height || !holds(room.polygon, [point.x, point.y])));
});

/** Changes one floor. The others stay the very same objects. */
export const withFloor = (plan: PlanDocument, key: string, change: Partial<Floor>): PlanDocument =>
  ({ ...plan, floors: plan.floors.map((floor) => (floor.key === key ? { ...floor, ...change } : floor)) });

export const withFloors = (plan: PlanDocument, floors: Floor[]): PlanDocument => ({ ...plan, schemaVersion: plan.schemaVersion === 3 ? 3 : floors.length === 1 ? 1 : 2, floors });

export const MAX_FLOORS = 60;

/** A floor on top of all others or under them. It starts where they end and is as high as its neighbour. */
export function withNewFloor(plan: PlanDocument, above: boolean, nameOf: (order: number) => string): { plan: PlanDocument; added: Floor } {
  const up = byElevation(plan.floors);
  const next = above ? up[up.length - 1] : up[0];
  const order = next.order + (above ? 1 : -1);
  const height = next.height > 0 ? next.height : 3;
  // A floor that was moved past others keeps its name, so the number that belongs here may be in use.
  let number = order;
  while (plan.floors.some(({ name, short }) => name.trim() === nameOf(number) || short.trim() === String(number))) number += above ? 1 : -1;
  const added: Floor = {
    key: `floor-${crypto.randomUUID().slice(0, 8)}`, name: nameOf(number), short: String(number), order,
    z: mm(above ? next.z + height : next.z - height), height, backdrop: noPicture(), rooms: [],
  };
  return { plan: withFloors(plan, [...plan.floors, added]), added };
}

export const withoutFloor = (plan: PlanDocument, key: string) => withFloors(plan, plan.floors.filter((floor) => floor.key !== key));

const MOST_METRES = 10_000;

/** The first floor with a missing or impossible field, or one that starts under the ceiling of the floor below it. */
export function floorProblem(floors: readonly Floor[]): { floor: Floor; over?: Floor } | null {
  const bad = floors.find(({ name, short, z, height }) => !name.trim() || !short.trim() || !(height >= 0.1 && height <= MOST_METRES) || !(z >= -MOST_METRES && mm(mm(z) + mm(height)) <= MOST_METRES));
  if (bad) return { floor: bad };
  const up = byElevation(floors);
  // Each elevation is rounded by itself first, as the server does: rounding the gap alone can find room that is not there.
  const i = up.findIndex((floor, n) => n > 0 && mm(mm(floor.z) - mm(up[n - 1].z)) < mm(up[n - 1].height));
  return i > 0 ? { floor: up[i], over: up[i - 1] } : null;
}

const wrongRooms = new WeakMap<Floor, TracedRoom | null>();
/** The last room of a floor that cannot stay as it is. Only a changed floor is looked at again. */
export function wrongRoom(floor: Floor): TracedRoom | null {
  let wrong = wrongRooms.get(floor);
  if (wrong === undefined) {
    const paper = { picture: { url: null, ...floor.backdrop }, lie: lieOf(floor) };
    const problems = roomProblems(floor.rooms, paper);
    wrong = [...floor.rooms].reverse().find((room) => problems.has(room)) ?? null;
    wrongRooms.set(floor, wrong);
  }
  return wrong;
}

/** What is drawn dashed under a floor. */
export function underOf(floors: readonly Floor[], floor: Floor): Under | undefined {
  const beside = floorBeside(floors, floor);
  return beside && { name: beside.name, rings: beside.rooms.map(({ polygon }) => polygon).filter((ring) => !ring.some(isBlank)) };
}

/** The floor whose rooms show whether another one's picture lies right: the nearest one below that has rooms, else above. */
export function floorBeside(floors: readonly Floor[], floor: Floor): Floor | undefined {
  const up = byElevation(floors);
  const at = up.indexOf(floor);
  return [...up.slice(0, at).reverse(), ...up.slice(at + 1)].find(({ rooms }) => rooms.length > 0);
}

/** Puts a picture and how it lies under the rooms. They keep their metres. */
export function withPicture(plan: PlanDocument, floor: string, { token, widthPx, heightPx }: StoredPicture, lie: Backdrop): PlanDocument {
  return withFloor(plan, floor, { backdrop: {
    pictureToken: token, widthPx, heightPx, origin: [lie.originX, lie.originY], metresPerPixel: lie.metresPerPixel, turnDegrees: lie.turnDegrees,
  } });
}

export interface PlanWork {
  /** The building when its plan was read or saved: what a save has to match. */
  building: Building;
  plan: PlanDocument;
  /** The plan as the server has it. */
  saved: PlanDocument;
  /** By floor: what is begun there and not part of the plan yet. */
  begun?: Record<string, Begun>;
  /** The server takes a plan with several floors. */
  severalFloors?: boolean;
  /** The server takes a plan with equipment. */
  equipmentWrites?: boolean;
}

export interface Begun {
  /** A new picture. It joins the plan when it has a scale. */
  picture?: StoredPicture;
  /** The corners of a room that is being drawn. They join the plan when it is closed. */
  outline?: Point[];
  /** What was marked and typed for the scale of the picture. It becomes the scale only when someone says so. */
  scale?: ScaleWork;
  /** A building file that is being looked at. Its rooms join the plan only when someone says so. */
  file?: FileWork;
}

export interface FileWork {
  name: string;
  answer: FileAnswer;
  /** The storey that is the ground floor. */
  storey: number | null;
  /** The storeys that are taken, by their place in the answer, the ground floor among them. */
  parts: Readonly<Record<number, StoreyWork>>;
  /** The one that is looked at. The ground floor unless said. */
  at?: number;
}

export interface StoreyWork {
  /**
   * What was marked and typed. Without it the ground floor takes the file's own zero point and directions
   * where that is possible, and every other storey lies as the ground floor does.
   */
  marks?: readonly [OpenLandmark, OpenLandmark];
  /** The landmark the next click sets. */
  turn: 0 | 1;
  /** What was accepted for the rooms that are in the plan already. */
  taken?: Taken;
}

export type OpenLandmark = { file: OpenPlace; plan: OpenPlace };

export interface ScaleWork {
  points: readonly [OpenPlace, OpenPlace];
  /** The point the next click sets. */
  turn: 0 | 1;
  distance: string;
  direction: string;
}

export const withBegun = (work: PlanWork, floor: string, change: Begun): PlanWork => ({ ...work, begun: { ...work.begun, [floor]: { ...work.begun?.[floor], ...change } } });

/** What was begun on a floor that is gone is gone with it. */
const begunOn = ({ plan, begun = {} }: PlanWork) => plan.floors.flatMap(({ key }) => begun[key] ?? []);
export const isDrawing = (work: PlanWork) => begunOn(work).some(({ outline }) => !!outline?.length);
export const isDirty = (work: PlanWork) => isDrawing(work) || begunOn(work).some(({ picture }) => picture) || !samePlan(work.plan, work.saved);

let kept: { session: Session; work: PlanWork } | null = null;

/** `session` is the one the work was made in, so a late answer never lands in the next one. Null forgets this building's. */
export function keepWork(session: Session, building: string, work: PlanWork | null): void {
  if (session.ownsSession() && (work || kept?.work.building.token === building)) kept = work && { session, work };
}

export function keptWork(building: string): PlanWork | null {
  return kept?.session.ownsSession() && kept.work.building.token === building ? kept.work : null;
}
