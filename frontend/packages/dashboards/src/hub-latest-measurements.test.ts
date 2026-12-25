// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs';
import { buildSchema, parse, validate } from 'graphql';
import { beforeEach, expect, it, vi } from 'vitest';

import { DashboardHub } from './index';

const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', () => ({
  gql: h.gql,
  subscribe: () => () => {},
}));

const hub = new DashboardHub({ resolver: { devicesForAnchor: async () => [], deviceExists: async () => true } });
const bounds = { startTime: '2026-10-20T09:00:00Z', endTime: '2026-10-20T10:00:00Z' };
const row = { id: 'r1', deviceToken: 'd1', name: 'fuel', occurredTime: '2026-10-20T09:55:00Z', value: 73, classifier: null };

function checkDocument(area: string) {
  const doc = h.gql.mock.calls[h.gql.mock.calls.length - 1][1] as string;
  const sdl = readFileSync(new URL(`../../../../backend/services/${area}/graphql/schema.graphql`, import.meta.url), 'utf8');
  expect(validate(buildSchema(sdl), parse(doc))).toEqual([]);
}

beforeEach(() => h.gql.mockReset());

it('exposes latestMeasurements on the public hub and reads the current projection by device', async () => {
  h.gql.mockResolvedValue({ latestMeasurements: [{ ...row, classifier: 9 }, { ...row, name: 'pressure' }] });
  await expect(hub.latestMeasurements('d1', ['fuel'])).resolves.toEqual([{ ...row, eventType: 2, classifier: '9' }]);
  expect(h.gql).toHaveBeenCalledWith('device-state', expect.stringContaining('latestMeasurements'), { deviceToken: 'd1' });
  checkDocument('device-state');
});

it('looks past other names and rejects newer stored events in fixed ranges', async () => {
  h.gql.mockResolvedValueOnce({
    measurementEvents: {
      results: [{ ...row, occurredTime: '2026-10-20T10:00:01Z', value: 99 }, { ...row, name: 'other' }],
      pagination: { hasMore: true },
    },
  }).mockResolvedValueOnce({
    measurementEvents: { results: [row, { ...row, value: 12 }], pagination: { hasMore: true } },
  });
  await expect(hub.latestMeasurements('d1', ['fuel'], bounds)).resolves.toEqual([row]);
  expect(h.gql).toHaveBeenCalledTimes(2);
  expect(h.gql).toHaveBeenNthCalledWith(2, 'event-management', expect.stringContaining('measurementEvents'), {
    criteria: { deviceToken: 'd1', ...bounds, includeTotal: false, pageNumber: 2, pageSize: 250 },
  });
  checkDocument('event-management');
});

it('bounds a historical search and reports an unproven result as unavailable', async () => {
  h.gql.mockResolvedValue({ measurementEvents: { results: [{ ...row, name: 'other' }], pagination: { hasMore: true } } });
  await expect(hub.latestMeasurements('d1', ['fuel'], bounds)).rejects.toThrow('page limit');
  expect(h.gql).toHaveBeenCalledTimes(4);
});
