// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs';

import { gql } from '@devicechain/client';
import { buildSchema, parse, validate } from 'graphql';
import { beforeEach, expect, it, vi } from 'vitest';

import { parseDashboardDefinition, storedDefinition } from './definition';
import {
  INVENTORY_ASSETS, INVENTORY_ASSET_DEVICES, INVENTORY_DEVICES, INVENTORY_GROUPS, INVENTORY_GROUP_DEVICES,
  liveDashboardInventory,
} from './inventory';
import { setInventorySlot } from './slots';

vi.mock('@devicechain/client', () => ({ gql: vi.fn() }));
const query = vi.mocked(gql);
const signal = new AbortController().signal;
const options = { signal };
const found = { token: 'visible', name: 'Visible device' };
const page = (results: unknown[], pageEnd: number, totalRecords: number) => ({ results, pagination: { pageEnd, totalRecords } });

beforeEach(() => query.mockReset());

it('uses served device-management fields, without selecting relationship labels', () => {
  const schema = buildSchema(readFileSync(
    new URL('../../../../backend/services/device-management/graphql/schema.graphql', import.meta.url), 'utf8',
  ));
  for (const doc of [INVENTORY_ASSETS, INVENTORY_ASSET_DEVICES, INVENTORY_DEVICES, INVENTORY_GROUPS, INVENTORY_GROUP_DEVICES]) {
    expect(validate(schema, parse(String(doc)))).toEqual([]);
    expect(String(doc)).not.toMatch(/relationship|selector|description/i);
  }
});

it('uses the server page boundary for the scoped device roster', async () => {
  query.mockResolvedValueOnce({ devices: page([found], 1, 2) });
  query.mockResolvedValueOnce({ devices: page([found], 2, 2) });
  await expect(liveDashboardInventory.devices(1, 'pump', signal)).resolves.toEqual({ rows: [found], next: 2 });
  await expect(liveDashboardInventory.devices(2, 'pump', signal)).resolves.toEqual({ rows: [found], next: null });
  expect(query).toHaveBeenNthCalledWith(2, 'device-management', INVENTORY_DEVICES,
    { criteria: { pageNumber: 2, pageSize: 25, deviceType: 'pump' } }, options);
});

it('pages assets at the requested level and preserves a scoped denial', async () => {
  const denied = new Error('FORBIDDEN');
  query.mockResolvedValueOnce({ assetChildren: page([{ token: 'building', name: 'Building' }], 1, 1) });
  query.mockRejectedValueOnce(denied);
  await expect(liveDashboardInventory.assets(null, 1, signal)).resolves.toMatchObject({ next: null });
  await expect(liveDashboardInventory.assets('building', 1, signal)).rejects.toBe(denied);
  expect(query).toHaveBeenCalledTimes(2);
  expect(query).toHaveBeenNthCalledWith(2, 'device-management', INVENTORY_ASSETS,
    { parent: 'building', pagination: { pageNumber: 1, pageSize: 25 } }, options);
});

it('lists static and published groups and keeps pagination over filtered pages', async () => {
  query.mockResolvedValueOnce({ entityGroups: page([
    { token: 'static', name: null, membershipMode: 'static', activeVersion: null },
    { token: 'published', name: 'Published', membershipMode: 'dynamic', activeVersion: 3 },
    { token: 'draft', name: 'Draft', membershipMode: 'dynamic', activeVersion: null },
  ], 3, 8) });
  await expect(liveDashboardInventory.groups(2, signal)).resolves.toEqual({
    rows: [{ token: 'static', name: null, version: null }, { token: 'published', name: 'Published', version: 3 }], next: 3,
  });
});

it.each([null, 3])('resolves group version %s and shows only the scoped device lookup', async (version) => {
  query.mockResolvedValueOnce({ resolveDeviceGroupTargets: { rejected: false, deviceTokens: ['hidden', 'visible'], nextCursor: '25' } });
  query.mockResolvedValueOnce({ devicesByToken: [found, { token: 'unasked', name: 'Unasked device' }] });
  await expect(liveDashboardInventory.groupDevices({ token: 'group', name: null, version }, '10', undefined, signal))
    .resolves.toEqual({ rows: [found], next: '25' });
  expect(query).toHaveBeenNthCalledWith(1, 'device-management', INVENTORY_GROUP_DEVICES,
    { group: 'group', version: version ?? undefined, after: '10', limit: 25 }, options);
  expect(query).toHaveBeenNthCalledWith(2, 'device-management', expect.any(String), { tokens: ['hidden', 'visible'] }, options);
});

it('stops on an authorization failure or a group resolution refusal', async () => {
  const denied = new Error('FORBIDDEN');
  const group = { token: 'group', name: null, version: 3 };
  query.mockRejectedValueOnce(denied);
  query.mockResolvedValueOnce({ resolveDeviceGroupTargets: { rejected: true, deviceTokens: ['hidden'], nextCursor: null } });
  await expect(liveDashboardInventory.groupDevices(group, null, undefined, signal)).rejects.toBe(denied);
  await expect(liveDashboardInventory.groupDevices(group, null, undefined, signal)).rejects.toThrow();
  expect(query).toHaveBeenCalledTimes(2);
});

it('round-trips the opt-in alongside future board and widget settings', () => {
  const raw = {
    schemaVersion: 3, title: 'Inventory', canvas: {},
    slots: { device: { type: 'device' }, fleet: { type: 'anchor' } },
    futureSetting: { enabled: true },
    widgets: [{ id: 'g', type: 'gauge', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 3, rows: 2 } },
      datasource: { kind: 'slot', slot: 'device', measurements: ['temp'] }, options: { futureOption: [1, 2] } }],
  };
  const previous = parseDashboardDefinition(raw);
  expect(setInventorySlot(previous, 'fleet', true)).toBe(previous);
  expect(storedDefinition(previous)).not.toHaveProperty('inventorySlot');
  const enabled = setInventorySlot(previous, 'device', true);
  const roundTrip = storedDefinition(parseDashboardDefinition(storedDefinition(enabled)));
  expect(roundTrip).toMatchObject({ inventorySlot: 'device', futureSetting: raw.futureSetting, widgets: [{ options: { futureOption: [1, 2] } }] });
  expect(storedDefinition(setInventorySlot(enabled, 'device', false))).toEqual(storedDefinition(previous));
});
