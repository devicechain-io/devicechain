// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The plan as it is edited and saved, and the unsaved work on one. The server checks every field and
// refuses unknown ones, so the document is kept whole and only what was changed is replaced.
//
// Unsaved work lives in memory only: someone can follow a link and come back to it. It belongs to the
// session it was made in, so after a sign-out or a tenant switch there is nothing to come back to.
import type { Building, BuildingPlan, Session, StoredPicture } from '@/lib/api/buildings';
import type { LocalFrame } from '@/lib/api/local-frames';
import type { TracedRoom } from './RoomTracer';
import { holds } from './rings';
import type { Backdrop, Point } from './transform';

export interface PlanDocument {
  schemaVersion: 1;
  frame: { id: string; token: string; revision: number; latitude: number; longitude: number; elevationMeters: number; yawDegrees: number };
  floors: [Floor];
}

export interface Floor {
  key: string;
  name: string;
  short: string;
  order: 0;
  z: 0;
  /** Not a number while its field is empty: such a plan is not saved. */
  height: number;
  backdrop: { pictureToken: string; widthPx: number; heightPx: number; origin: Point; metresPerPixel: number; turnDegrees: number };
  rooms: TracedRoom[];
}

/** A building is created before it can hold a picture, and its plan has to name one. */
export const NO_PICTURE_YET = 'no-picture';

/** What a new building starts with: one floor in the frame someone chose, without rooms. */
export function newPlan({ id, token, revision, latitude, longitude, elevationMeters, yawDegrees }: LocalFrame, floor: string): PlanDocument {
  return {
    schemaVersion: 1,
    frame: { id, token, revision, latitude, longitude, elevationMeters, yawDegrees },
    floors: [{
      key: 'ground', name: floor, short: '0', order: 0, z: 0, height: 3,
      backdrop: { pictureToken: NO_PICTURE_YET, widthPx: 1, heightPx: 1, origin: [0, 0], metresPerPixel: 1, turnDegrees: 0 },
      rooms: [],
    }],
  };
}

/** The plan with its names as the server stores them, so that what was sent can be recognised again. */
export function trimmed(plan: PlanDocument): PlanDocument {
  const [floor] = plan.floors;
  return withFloor(plan, { name: floor.name.trim(), rooms: floor.rooms.map((room) => ({ ...room, name: room.name.trim() })) });
}

const byKey = (_: string, value: unknown) => (value && typeof value === 'object' && !Array.isArray(value)
  ? Object.fromEntries(Object.entries(value).sort(([a], [b]) => (a < b ? -1 : 1))) : value);

/** Compares what the plans say. The server gives a stored plan back with its fields in another order. */
export const samePlan = (a: PlanDocument, b: PlanDocument) => JSON.stringify(a, byKey) === JSON.stringify(b, byKey);

/** Null for a plan this console does not know how to edit. */
export function parsePlan(text: string): PlanDocument | null {
  const plan = JSON.parse(text) as PlanDocument;
  return plan.schemaVersion === 1 && plan.floors.length === 1 ? plan : null;
}

export function lieOf({ backdrop: { origin, metresPerPixel, turnDegrees } }: Floor): Backdrop {
  return { originX: origin[0], originY: origin[1], metresPerPixel, turnDegrees };
}

/** The devices that lose their place when this floor goes live: their room is gone or no longer holds them. */
export const losePlace = ({ rooms, height }: Floor, placements: BuildingPlan['placements']) => placements.filter(({ roomKey, point }) =>
  roomKey !== null && point && !(point.z <= height && rooms.some((room) => room.key === roomKey && holds(room.polygon, [point.x, point.y]))));

export const withFloor = (plan: PlanDocument, change: Partial<Floor>): PlanDocument => ({ ...plan, floors: [{ ...plan.floors[0], ...change }] });

/** Puts a picture and how it lies under the rooms. They keep their metres. */
export function withPicture(plan: PlanDocument, { token, widthPx, heightPx }: StoredPicture, lie: Backdrop): PlanDocument {
  return withFloor(plan, { backdrop: {
    pictureToken: token, widthPx, heightPx, origin: [lie.originX, lie.originY], metresPerPixel: lie.metresPerPixel, turnDegrees: lie.turnDegrees,
  } });
}

export interface PlanWork {
  /** The building when its plan was read or saved: what a save has to match. */
  building: Building;
  plan: PlanDocument;
  /** The plan as the server has it. */
  saved: PlanDocument;
  /** A new picture that is not part of the plan before it has a scale. */
  picture?: StoredPicture;
  /** The corners of a room that is being drawn. They join the plan when it is closed. */
  outline?: Point[];
}

export const isDirty = ({ plan, saved, picture, outline }: PlanWork) => picture !== undefined || !!outline?.length || !samePlan(plan, saved);

let kept: { session: Session; work: PlanWork } | null = null;

/** `session` is the one the work was made in, so a late answer never lands in the next one. Null forgets this building's. */
export function keepWork(session: Session, building: string, work: PlanWork | null): void {
  if (session.ownsSession() && (work || kept?.work.building.token === building)) kept = work && { session, work };
}

export function keptWork(building: string): PlanWork | null {
  return kept?.session.ownsSession() && kept.work.building.token === building ? kept.work : null;
}
