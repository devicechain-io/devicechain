// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Rooms of the plan beside the same rooms in a newer file. Which room is which is told by its key alone,
// never by its name or place, and what someone changed in the plan stays unless they say otherwise.
import { samePlan } from '../plan-document';
import type { TracedRoom } from '../RoomTracer';
import type { Ring } from '../rings';
import type { Point } from '../transform';

/** What someone took from the file for a room, by its key. It counts only while the room is as it was then. */
export type Taken = Readonly<Record<string, { was: TracedRoom } & Took>>;
export interface Took { name?: boolean; outline?: boolean; gone?: boolean }

export interface Changed<Reason> {
  room: TracedRoom;
  /** What the file says instead, where it says something else. */
  name?: string;
  polygon?: Point[];
  took: Took;
  /** Why what was taken cannot be in the plan. */
  problem?: Reason;
}

/** Landmarks set again by hand are a little off, and every corner with them. */
const CLOSE = 0.0101; // metres

/** Whether two outlines are the same walls, wherever they start and whichever way they run. */
export function sameRing(one: Ring, two: Ring): boolean {
  const n = one.length;
  if (n !== two.length) return false;
  const near = (a: Point, b: Point) => Math.hypot(a[0] - b[0], a[1] - b[1]) < CLOSE;
  return one.some((_, start) => [1, n - 1].some((step) => two.every((corner, i) => near(corner, one[(start + i * step) % n]))));
}

export const tookOf = (taken: Taken, room: TracedRoom): Took => {
  const said = taken[room.key];
  return said && samePlan(said.was, room) ? said : {};
};

/** Null where the file says the same as the plan. */
export function changeOf(room: TracedRoom, found: { name: string; polygon: Point[] }, taken: Taken): Changed<never> | null {
  const name = found.name === room.name.trim() ? undefined : found.name;
  const polygon = sameRing(room.polygon, found.polygon) ? undefined : found.polygon;
  if (name === undefined && !polygon) return null;
  const took = tookOf(taken, room);
  return { room, name, polygon, took: { name: name !== undefined && !!took.name, outline: !!polygon && !!took.outline } };
}

/** The room with what was taken for it. Its key, its Area and everything else stay. */
export const withChange = ({ room, name, polygon, took }: Changed<unknown>): TracedRoom =>
  ({ ...room, ...(took.name && { name: name! }), ...(took.outline && { polygon: polygon! }) });
