// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { BuildingPlan } from '@/lib/api/buildings';
import type { PlanDocument } from './plan-document';

const at = (corners: [number, number][]) => corners.map(([x, y]) => ({ x, y }));
export const picture = { token: 'pic', widthPx: 1000, heightPx: 700, originX: 40, originY: 640, metresPerPixel: 0.02, turnDegrees: 0 };

/** Two rooms side by side, one device in each, one device that lost its room. */
export const plan = (over: Partial<BuildingPlan> = {}): BuildingPlan => ({
  building: { token: 'hq', name: 'Juniper House', updatedAt: '2026-12-20T10:00:00Z', publishedVersion: 3, placementEpoch: '4' },
  positionWithheld: false,
  floors: [{
    key: 'g', name: 'Ground floor', short: 'G', order: 0, z: 0, height: 3, picture,
    rooms: [
      { key: 'plant', name: 'Plant room', polygon: at([[0, 0], [10, 0], [10, 8], [0, 8]]), devices: [{ token: 'pump-1', name: 'Pump 1' }] },
      { key: 'cold', name: 'Cold store', polygon: at([[10, 0], [18, 0], [18, 8], [10, 8]]), devices: [{ token: 'temp-1', name: 'Cold store temperature' }] },
    ],
  }],
  placements: [
    { deviceToken: 'pump-1', floorKey: 'g', roomKey: 'plant', point: { x: 2, y: 6, z: 1 } },
    { deviceToken: 'temp-1', floorKey: 'g', roomKey: 'cold', point: { x: 14, y: 2, z: 2 } },
    { deviceToken: 'tag-12', floorKey: null, roomKey: null, point: null },
  ],
  equipment: [],
  pipes: [],
  ...over,
});

/** Three floors with a picture each, in the order they were drawn: upstairs, ground, basement. A device in each and the lost one. */
export const towerPlan = (): BuildingPlan => {
  const { floors: [ground], placements, ...rest } = plan();
  return {
    ...rest,
    floors: [
      { ...ground, key: 'up', name: 'First floor', short: '1', order: 1, z: 4, picture: { ...picture, token: 'pic-up' }, rooms: [{ key: 'office', name: 'Office', polygon: at([[0, 0], [6, 0], [6, 6], [0, 6]]), devices: [{ token: 'fan-9', name: 'Fan 9' }] }] },
      ground,
      { ...ground, key: 'b', name: 'Basement', short: 'B1', order: -1, z: -3.5, picture: { ...picture, token: 'pic-b' }, rooms: [{ key: 'tanks', name: 'Tank room', polygon: at([[0, 0], [9, 0], [9, 5], [0, 5]]), devices: [{ token: 'leak-1', name: 'Leak sensor' }] }] },
    ],
    placements: [
      ...placements,
      { deviceToken: 'fan-9', floorKey: 'up', roomKey: 'office', point: { x: 3, y: 3, z: 2 } },
      { deviceToken: 'leak-1', floorKey: 'b', roomKey: 'tanks', point: { x: 1, y: 1, z: 0 } },
    ],
  };
};

/** The same plan as the server sends it to someone who may not read installed positions. */
export const withheldPlan = (all = plan()): BuildingPlan => ({
  ...all, positionWithheld: true, floors: all.floors.map((floor) => ({ ...floor, picture: null })), placements: all.placements.map((p) => ({ ...p, point: null })),
});

/** The draft behind that plan, as the server answers it. */
export const draft = (): PlanDocument => ({
  schemaVersion: 1,
  frame: { id: '7', token: 'site', revision: 2, latitude: 48.1, longitude: 11.5, elevationMeters: 520, yawDegrees: 0 },
  floors: [{
    key: 'g', name: 'Ground floor', short: 'G', order: 0, z: 0, height: 3,
    backdrop: { pictureToken: 'pic', widthPx: 1000, heightPx: 700, origin: [40, 640], metresPerPixel: 0.02, turnDegrees: 0 },
    rooms: [
      { key: 'plant', name: 'Plant room', kind: 'ROOM', polygon: [[0, 0], [10, 0], [10, 8], [0, 8]], area: { id: '3', token: 'plant-area' } },
      { key: 'cold', name: 'Cold store', kind: 'ROOM', polygon: [[10, 0], [18, 0], [18, 8], [10, 8]] },
    ],
  }],
});
