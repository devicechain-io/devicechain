// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What is chosen in a building, shared by every view of it: the floor picker, the drawing, the list and
// the stacked floors. Plain values and pure functions, so a view that is loaded later can use them too.

/** What the functions need to know of a floor. A published floor and one of a draft both fit. */
export interface FloorLike {
  key: string;
  order: number;
  /** Metres above the ground floor, below zero for a basement. */
  z: number;
  rooms: readonly { key: string }[];
}

/** A floor is always chosen. A room and a device are chosen with it, and a device alone when it needs a place. */
export interface FloorSelection {
  floor: string;
  room?: string;
  device?: string;
}

/** Where a device is, by keys. Both are null while it needs a place. */
export interface DeviceSpot {
  token: string;
  floor: string | null;
  room: string | null;
}

/** From the lowest basement up. The server sends the floors in the order they were drawn. */
export const byElevation = <F extends FloorLike>(floors: readonly F[]): F[] => [...floors].sort((a, b) => a.z - b.z || a.order - b.order);

/** Never the first of the list: that can be any floor. */
export const groundOf = <F extends FloorLike>(floors: readonly F[]): F => floors.find((floor) => floor.order === 0) ?? floors[0];

/**
 * The choice as far as the plan still has it: a new version may have dropped the floor or the room. Starts on
 * the ground floor. A chosen device takes the choice along to where it is now, given the `devices` of the plan.
 */
export function settled(chosen: FloorSelection | null, floors: readonly FloorLike[], devices: readonly DeviceSpot[] = []): FloorSelection {
  const spot = devices.find(({ token }) => token === chosen?.device);
  if (chosen && spot && ((spot.floor ?? chosen.floor) !== chosen.floor || (spot.room ?? undefined) !== chosen.room)) {
    return settled({ floor: spot.floor ?? chosen.floor, room: spot.room ?? undefined, device: spot.token }, floors);
  }
  const floor = floors.find(({ key }) => key === chosen?.floor);
  if (!chosen || !floor) return { floor: groundOf(floors).key };
  return !chosen.room || floor.rooms.some(({ key }) => key === chosen.room) ? chosen : { ...chosen, room: undefined };
}

export const toFloor = (floor: string): FloorSelection => ({ floor });

/** Choosing the chosen room again lets go of it; the floor stays. */
export const toRoom = (now: FloorSelection, floor: string, room: string): FloorSelection =>
  (now.room === room && !now.device ? { floor } : { floor, room });

/** Goes to the floor the device is on. One that needs a place is chosen where you are. */
export const toDevice = (now: FloorSelection, { token, floor, room }: DeviceSpot): FloorSelection =>
  (now.device === token ? { floor: now.floor } : { floor: floor ?? now.floor, room: room ?? undefined, device: token });
