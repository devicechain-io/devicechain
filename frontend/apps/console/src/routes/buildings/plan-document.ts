// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The plan as it is edited and saved, and the unsaved work on one. The server checks every field and
// refuses unknown ones, so the document is kept whole and only what was changed is replaced.
//
// Unsaved work lives in memory only: someone can follow a link and come back to it. It belongs to the
// session it was made in, so after a sign-out or a tenant switch there is nothing to come back to.
import type { Building, Session, StoredPicture } from '@/lib/api/buildings';
import type { TracedRoom } from './RoomTracer';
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
  height: number;
  backdrop: { pictureToken: string; widthPx: number; heightPx: number; origin: Point; metresPerPixel: number; turnDegrees: number };
  rooms: TracedRoom[];
}

/** A building is created before it can hold a picture, and its plan has to name one. */
export const NO_PICTURE_YET = 'no-picture';

/** Null for a plan this console does not know how to edit. */
export function parsePlan(text: string): PlanDocument | null {
  const plan = JSON.parse(text) as PlanDocument;
  return plan.schemaVersion === 1 && plan.floors.length === 1 ? plan : null;
}

export function lieOf({ backdrop: { origin, metresPerPixel, turnDegrees } }: Floor): Backdrop {
  return { originX: origin[0], originY: origin[1], metresPerPixel, turnDegrees };
}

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
}

export const isDirty = ({ plan, saved, picture }: PlanWork) => picture !== undefined || JSON.stringify(plan) !== JSON.stringify(saved);

let kept: { session: Session; work: PlanWork } | null = null;

/** `session` is the one the work was made in, so a late answer never lands in the next one. */
export function keepWork(session: Session, work: PlanWork | null): void {
  if (session.ownsSession()) kept = work && { session, work };
}

export function keptWork(building: string): PlanWork | null {
  return kept?.session.ownsSession() && kept.work.building.token === building ? kept.work : null;
}
