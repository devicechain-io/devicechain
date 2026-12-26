// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Geofences, local frames and gate crossings against a pod of the previous release, which serves
// geofences alone.
import '@/i18n/config';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (original) => ({
  ...(await original<typeof import('@devicechain/client')>()),
  gql: h.gql,
}));
import { GraphQLRequestError, SchemaSkewError } from '@devicechain/client';
import { readSearchLists } from '@/components/console-search/searchSources';
import { listGateCrossings } from './event-processing';
import { getGeoFenceKinds } from './geofences';
import * as frames from './local-frames';

const refused = (type: string, field: string) => {
  const message = `Cannot query field "${field}" on type "${type}".`;
  return new GraphQLRequestError(message, 200, [{ message }]);
};
const LATER = 'This server does not offer this yet. It is available after the upgrade finishes.';
const page = { pageNumber: 1, pageSize: 10 };
const operations: [string, string, () => Promise<unknown>][] = [
  ['Query', 'localFrames', () => frames.listLocalFrames(page)],
  ['Query', 'localFramesByToken', () => frames.getLocalFrame('a')],
  ['Query', 'localFrameRevisions', () => frames.listLocalFrameRevisions('a')],
  ['Mutation', 'createLocalFrame', () => frames.createLocalFrame({} as never)],
  ['Mutation', 'updateLocalFrame', () => frames.updateLocalFrame('a', {})],
  ['Mutation', 'deleteLocalFrame', () => frames.deleteLocalFrame('a')],
  ['Query', 'gateCrossings', () => listGateCrossings({ gateToken: 'g', startTime: '', endTime: '', after: null })],
];

// Braces: a hook that returns the mock would have vitest call it as cleanup.
beforeEach(() => { h.gql.mockReset(); });

describe('areas on an older pod', () => {
  it('offers the flat fence alone', async () => {
    h.gql.mockRejectedValueOnce(refused('Query', 'geoFenceKinds'));
    await expect(getGeoFenceKinds()).resolves.toEqual(['POLYGON_2D']);
    h.gql.mockRejectedValueOnce(
      new SchemaSkewError('Cannot query field "geoFenceKinds" on type "Query".', 'unsupported', 'device-management'));
    await expect(getGeoFenceKinds()).resolves.toEqual(['POLYGON_2D']);
  });

  it.each(operations)('says %s.%s is available after the upgrade', async (type, field, run) => {
    h.gql.mockRejectedValueOnce(refused(type, field));
    await expect(run()).rejects.toThrow(LATER);
  });

  it('passes every other failure on unchanged', async () => {
    const down = new GraphQLRequestError('permission denied for geoFenceKinds', 200, [{ message: 'permission denied for geoFenceKinds' }]);
    h.gql.mockImplementation(() => Promise.reject(down));
    for (const run of [getGeoFenceKinds, ...operations.map(([, , op]) => op)]) {
      expect(await run().then(() => 'answered', (err: unknown) => err)).toBe(down);
    }
  });

  it('leaves the console search complete, and marks it incomplete on a real failure', async () => {
    h.gql.mockRejectedValueOnce(refused('Query', 'localFrames'));
    expect((await readSearchLists(['/local-frames'])).unavailable).toBe(false);
    h.gql.mockRejectedValueOnce(new Error('down'));
    expect((await readSearchLists(['/local-frames'])).unavailable).toBe(true);
  });
});
