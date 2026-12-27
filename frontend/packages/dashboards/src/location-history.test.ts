// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/// <reference types="node" />

// A device's stored positions: read newest first a page at a time, given back oldest first, bounded, and
// honest about what the bound left out.

import { readFileSync } from 'node:fs';

import { buildSchema, parse, validate } from 'graphql';
import { beforeEach, expect, it, vi } from 'vitest';

import { DashboardHub, type DeviceResolver } from './hub';
import { LOCATION_HISTORY, LOCATION_HISTORY_PAGES } from './internal/location-history';
import { SyntheticDataSource } from './synthetic';

const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: (...args: unknown[]) => h.gql(...args),
}));
beforeEach(() => { h.gql.mockReset(); });

const hub = new DashboardHub({ resolver: {} as DeviceResolver });
const bounds = { startTime: '2026-10-14T00:00:00.000Z', endTime: '2026-10-14T06:00:00.000Z' };
const fix = (id: string, minute: number | null, deviceToken = 'truck') => ({
  id, deviceToken, latitude: 1, longitude: 2, elevation: null, accuracy: null, speed: null, heading: null,
  occurredTime: minute === null ? null : new Date(Date.parse(bounds.startTime) + minute * 60_000).toISOString(),
});
const page = (results: unknown[], hasMore: boolean) => ({ locationEvents: { results, pagination: { hasMore } } });

it('gives the positions back oldest first, each once', async () => {
  h.gql.mockResolvedValueOnce(page([fix('c', 3), fix('b', 2)], true)).mockResolvedValueOnce(page([fix('b', 2), fix('a', 1), fix('x', null), fix('y', 0, 'other')], false));
  expect(await hub.readLocationHistory('truck', bounds)).toEqual({ locations: [fix('a', 1), fix('b', 2), fix('c', 3)], truncated: false });
  expect(h.gql).toHaveBeenLastCalledWith('event-management', LOCATION_HISTORY, {
    criteria: { deviceToken: 'truck', ...bounds, pageNumber: 2, pageSize: 1000, includeTotal: false },
  });
});

it('stops at its bound, keeps the newest and says older ones are missing', async () => {
  h.gql.mockImplementation(async (_area: string, _doc: unknown, { criteria }: { criteria: { pageNumber: number } }) => page([fix(String(criteria.pageNumber), 100 - criteria.pageNumber)], true));
  const read = await hub.readLocationHistory('truck', bounds);
  expect(h.gql).toHaveBeenCalledTimes(LOCATION_HISTORY_PAGES);
  expect(read.truncated).toBe(true);
  expect(read.locations[0]!.id).toBe(String(LOCATION_HISTORY_PAGES));
});

it('passes a refusal on', async () => {
  h.gql.mockRejectedValue(new Error('refused'));
  await expect(hub.readLocationHistory('truck', bounds)).rejects.toThrow('refused');
});

it('asks for what event-management serves', () => {
  const sdl = readFileSync(new URL('../../../../backend/services/event-management/graphql/schema.graphql', import.meta.url), 'utf8');
  expect(validate(buildSchema(sdl), parse(LOCATION_HISTORY as unknown as string)).map((e) => e.message)).toEqual([]);
});

it('previews a path inside the range asked for, with a silence in it', async () => {
  const { locations } = await new SyntheticDataSource().readLocationHistory('truck', { startTime: '2026-10-14T05:00:00.000Z', endTime: bounds.endTime });
  const times = locations.map(({ occurredTime }) => Date.parse(occurredTime!));
  expect([times[0], times[times.length - 1]]).toEqual([Date.parse('2026-10-14T05:00:00.000Z'), Date.parse(bounds.endTime)]);
  expect(Math.max(...times.slice(1).map((t, i) => t - times[i]!))).toBeGreaterThan(600_000);
});

it('previews one device as one marker, at the end of its path', async () => {
  const source = new SyntheticDataSource();
  const seen: Array<Array<{ deviceToken: string; latitude: number | null }>> = [];
  source.subscribeLocations({ datasource: { kind: 'device', deviceToken: 'truck', measurements: [], location: { series: 'latest' } } }, {
    next: (event) => { if (event.kind === 'positions') seen.push(event.locations); }, error: () => {},
  })();
  const { locations } = await source.readLocationHistory('truck', bounds);
  expect(seen[0]!.map(({ deviceToken }) => deviceToken)).toEqual(['truck']);
  expect(locations[locations.length - 1]!.latitude).toBeCloseTo(seen[0]![0]!.latitude!);
});
