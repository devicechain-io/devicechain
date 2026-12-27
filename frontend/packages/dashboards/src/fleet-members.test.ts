// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The devices behind a device group or a device type, as a widget that reads history per device asks
// for them: one page and the target's true size, a refusal passed on, and the descriptor rule that lets
// such a widget, and no other measurement widget, take the `fleet` selector.

import { beforeEach, expect, it, vi } from 'vitest';

import { DashboardHub } from './hub';
import { ANCHOR_DEVICES, DEVICE_NAMES, GROUP_DEVICES, TYPE_DEVICES } from './queries';
import { ANCHOR_PAGE_SIZE, createDeviceResolver } from './resolver';
import { SyntheticDataSource } from './synthetic';
import type { FleetTargetKind } from './types';
import { validateWidgetDescriptor } from './widget-catalog';

const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: (...args: unknown[]) => h.gql(...args),
}));
beforeEach(() => h.gql.mockReset());

const read = (kind: FleetTargetKind) =>
  new DashboardHub({ resolver: createDeviceResolver() }).readMembers({ kind: 'fleet', target: { kind, token: 't' }, measurements: [] });
const page = { pageNumber: 1, pageSize: ANCHOR_PAGE_SIZE };
const pump = { token: 'p1', name: 'Pump 1', deviceType: { token: 'pump' } };
const PUMP = { token: 'p1', name: 'Pump 1', deviceType: 'pump' };

it('reads a group by its members and their names, and says how many it holds', async () => {
  h.gql.mockImplementation(async (_area: string, doc: unknown) => doc === GROUP_DEVICES
    ? { entityGroupsByToken: [{ memberType: 'device', members: { results: [{ token: 'p1' }, { token: 'gone' }], pagination: { totalRecords: 700 } } }] }
    : { devicesByToken: [pump] });
  expect(await read('group')).toEqual({ members: [PUMP, { token: 'gone', name: null, deviceType: null }], total: 700, unbound: false });
  expect(h.gql.mock.calls.map((c) => c.slice(1))).toEqual([
    [GROUP_DEVICES, { tokens: ['t'], page }], [DEVICE_NAMES, { tokens: ['p1', 'gone'] }],
  ]);
});

it('has no devices for a group of something else or a group that is gone', async () => {
  h.gql.mockResolvedValueOnce({ entityGroupsByToken: [{ memberType: 'asset', members: { results: [{ token: 'a' }], pagination: { totalRecords: 1 } } }] });
  expect((await read('group')).members).toEqual([]);
  h.gql.mockResolvedValueOnce({ entityGroupsByToken: [] });
  expect((await read('group')).members).toEqual([]);
});

it('reads a device type and a customer, once for a viewing session, and asks again after a failure', async () => {
  h.gql.mockImplementation(async (_area: string, doc: unknown) => ({ [doc === TYPE_DEVICES ? 'devices' : 'anchorDevices']: { results: [pump], pagination: { totalRecords: 3 } } }));
  expect(await read('deviceType')).toEqual({ members: [PUMP], total: 3, unbound: false });
  expect(h.gql).toHaveBeenLastCalledWith('device-management', TYPE_DEVICES, { criteria: { ...page, deviceType: 't' } });
  expect((await read('customer')).total).toBe(3);
  expect(h.gql).toHaveBeenLastCalledWith('device-management', ANCHOR_DEVICES, { criteria: { ...page, targetType: 'customer', target: 't' } });

  h.gql.mockReset().mockRejectedValueOnce(new Error('refused')).mockResolvedValue({ devices: { results: [pump], pagination: null } });
  const resolver = createDeviceResolver();
  const target = { kind: 'deviceType' as const, token: 't' };
  await expect(resolver.fleetMembers!(target)).rejects.toThrow('refused');
  await resolver.fleetMembers!(target);
  await resolver.fleetMembers!(target);
  expect(h.gql).toHaveBeenCalledTimes(2);
});

it('previews a fleet whose devices do not all draw the same history', async () => {
  const source = new SyntheticDataSource();
  const { members, total } = await source.readMembers({ kind: 'fleet', target: { kind: 'group', token: 't' }, measurements: [] });
  expect(total).toBe(members.length);
  const window = { startTime: '2026-10-14T00:00:00.000Z', endTime: '2026-10-14T06:00:00.000Z', intervalSeconds: 3600 };
  const [a, b] = await Promise.all(members.slice(0, 2).map(({ token }) =>
    source.bucketMeasurements({ kind: 'device', deviceToken: token, measurements: ['flow'] }, window)));
  const averages = a!.map(({ avg }) => avg!);
  expect(averages).not.toEqual(b!.map(({ avg }) => avg));
  expect(Math.max(...averages) - Math.min(...averages)).toBeGreaterThan(10);
});

it('previews the latest readings of a device, a little apart, at the end of the window asked for', async () => {
  const read = await new SyntheticDataSource().latestMeasurements('synthetic-1', ['flow', 'pressure'], { endTime: '2026-10-14T06:00:00.000Z' });
  expect(read.map(({ name, occurredTime }) => [name, occurredTime])).toEqual([['flow', '2026-10-14T06:00:00.000Z'], ['pressure', '2026-10-14T05:59:58.000Z']]);
  expect(read.every(({ value }) => value !== null && value >= 0 && value <= 100)).toBe(true);
});

it('accepts the fleet selector on a measurement widget only when it reads history per device', () => {
  const issues = (binding: unknown) => validateWidgetDescriptor({
    id: 'acme/heat', version: '1.0.0', sdkApiVersion: 1, optionsVersion: 1, display: { title: 'Heat' }, channel: 'measurement',
    datasource: { mode: 'required', selectors: ['device', 'fleet'] }, binding, options: {}, defaults: {}, interactions: {},
  }).map(({ path }) => path);
  expect(issues({ memberHistory: { const: true } })).toEqual([]);
  expect(issues({ memberHistory: { const: false } })).toEqual(['binding.memberHistory']);
  expect(issues({ distribution: { const: 'daily' } })).toEqual(['datasource.selectors[1]']);
  expect(issues({})).toEqual(['datasource.selectors[1]']);
});
