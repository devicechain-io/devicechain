// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The equipment and pipes of the live plan, from the server's answer to what the views draw.
import { beforeEach, expect, it, vi } from 'vitest';
const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (original) => ({ ...(await original<typeof import('@devicechain/client')>()), gql: h.gql }));
import { readBuilding, thisSession, type BuildingPlan } from './buildings';

const point = (x: number, y: number, z: number) => ({ x, y, z });
const binding = (more: object = {}) => ({ device: { token: 'plc-1' }, metricKey: 'rpm', onAt: null, thresholds: [{ value: 2, level: 'warning' }], staleAfterSeconds: 60, min: null, max: null, ...more });
const pump = { key: 'e1', label: 'Feed pump', kind: 'pump', floorKey: 'g', roomKey: 'plant', base: point(1.2, 3.4, 0.5), yawDegrees: 90, size: { width: 1, depth: 2, height: 3 }, binding: binding() };
const line = { key: 'p1', label: 'Feed line', floorKey: 'g', diameter: 0.1, from: { equipmentKey: 'e1', port: 'out' }, to: { equipmentKey: 'e2', port: 'in' }, bends: [point(8, 3, 0.5), point(8, 6, 1)], binding: binding() };

async function read(equipment: object[], pipes: object[]) {
  h.gql.mockResolvedValueOnce({ buildingsByToken: [{ token: 'hq', publishedVersion: 1 }] });
  h.gql.mockResolvedValueOnce({ publishedBuilding: { building: { token: 'hq' }, floors: [], placements: [], positionWithheld: false, equipment, pipes } });
  return (await readBuilding('hq', thisSession())) as BuildingPlan;
}

beforeEach(() => h.gql.mockReset());

it('points and sizes become the arrays of a draft, and a setting the plan has not is absent', async () => {
  const plan = await read([pump, { ...pump, key: 'e2', kind: 'tank', binding: binding({ onAt: 0, min: 0, max: 50 }) }], [line]);
  const [body, tank] = plan.equipment;
  expect(body).toMatchObject({ key: 'e1', kind: 'pump', roomKey: 'plant', yawDegrees: 90, base: [1.2, 3.4, 0.5], size: [1, 2, 3] });
  expect(body.binding).toEqual({ device: { token: 'plc-1' }, metricKey: 'rpm', thresholds: [{ value: 2, level: 'warning' }], staleAfterSeconds: 60 });
  // Zero is a value of its own.
  expect(tank.binding).toMatchObject({ onAt: 0, min: 0, max: 50 });
  expect(plan.pipes[0]).toMatchObject({ key: 'p1', diameter: 0.1, from: line.from, to: line.to, bends: [[8, 3, 0.5], [8, 6, 1]] });
});

it('a withheld place and a device that is gone stay null', async () => {
  const gone = binding({ device: null });
  const plan = await read([{ ...pump, base: null, binding: gone }], [{ ...line, bends: null, binding: gone }, { ...line, key: 'p2', bends: [] }]);
  expect([plan.equipment[0].base, plan.equipment[0].binding.device]).toEqual([null, null]);
  expect([plan.pipes[0].bends, plan.pipes[0].binding.device]).toEqual([null, null]);
  // A straight pipe is not a withheld one.
  expect(plan.pipes[1].bends).toEqual([]);
});
