// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';
import { byElevation, groundOf, settled, toDevice, toEquipment, toFloor, toRoom } from './floor-selection';

const floor = (key: string, order: number, z: number, ...rooms: string[]) => ({ key, order, z, rooms: rooms.map((room) => ({ key: room })) });
/** Drawn in this order: upstairs first. */
const floors = [floor('up', 1, 4, 'office'), floor('g', 0, 0, 'plant'), floor('b2', -2, -7), floor('b1', -1, -3.5, 'store')];

it('sorts from the lowest basement up and leaves the given list alone', () => {
  expect(byElevation(floors).map(({ key }) => key)).toEqual(['b2', 'b1', 'g', 'up']);
  expect(floors[0].key).toBe('up');
});

it('the ground floor is the one with order zero, not the first', () => {
  expect(groundOf(floors).key).toBe('g');
  expect(settled(null, floors)).toEqual({ floor: 'g' });
});

it('keeps a choice the plan still has, and drops what a new version took away', () => {
  const chosen = { floor: 'up', room: 'office', device: 'd' };
  expect(settled(chosen, floors)).toBe(chosen);
  expect(settled({ ...chosen, room: 'gone' }, floors)).toEqual({ floor: 'up', room: undefined, device: 'd' });
  expect(settled({ ...chosen, room: 'plant' }, floors).room).toBeUndefined();
  expect(settled({ ...chosen, floor: 'gone' }, floors)).toEqual({ floor: 'g' });
});

it('a room and a device bring their floor, and choosing them again keeps it', () => {
  const upstairs = { token: 'd', floor: 'up', room: 'office' };
  const at = toDevice(toFloor('g'), upstairs);
  expect(at).toEqual({ floor: 'up', room: 'office', device: 'd' });
  expect(toDevice(at, upstairs)).toEqual({ floor: 'up' });
  expect(toRoom(at, 'up', 'office')).toEqual({ floor: 'up', room: 'office' });
  expect(toRoom({ floor: 'up', room: 'office' }, 'up', 'office')).toEqual({ floor: 'up' });
  expect(toDevice(at, { token: 'lost', floor: null, room: null })).toEqual({ floor: 'up', room: undefined, device: 'lost' });
});

it('a piece of equipment brings its floor and room, goes where a new version puts it, and is let go with it', () => {
  const pump = { key: 'p', floorKey: 'up', roomKey: 'office' };
  const at = toEquipment(toFloor('g'), pump);
  expect(at).toEqual({ floor: 'up', room: 'office', equipment: 'p' });
  expect(toEquipment(at, pump)).toEqual({ floor: 'up' });
  expect(toRoom(at, 'up', 'office')).toEqual({ floor: 'up', room: 'office' });
  expect(settled(at, floors, [], [pump])).toBe(at);
  expect(settled(at, floors, [], [{ ...pump, floorKey: 'g', roomKey: 'plant' }])).toEqual({ floor: 'g', room: 'plant', equipment: 'p' });
  expect(settled(at, floors)).toEqual({ floor: 'up', room: 'office' });
});
