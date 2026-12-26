// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Geofences against a pod of the previous release, which serves the flat polygon alone.
import '@/i18n/config';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (original) => ({
  ...(await original<typeof import('@devicechain/client')>()),
  gql: h.gql,
}));
import { GraphQLRequestError, SchemaSkewError } from '@devicechain/client';
import { getGeoFenceKinds } from './geofences';

const refused = (type: string, field: string) => {
  const message = `Cannot query field "${field}" on type "${type}".`;
  return new GraphQLRequestError(message, 200, [{ message }]);
};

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

  it('passes every other failure on unchanged', async () => {
    const down = new GraphQLRequestError('permission denied for geoFenceKinds', 200, [{ message: 'permission denied for geoFenceKinds' }]);
    h.gql.mockImplementation(() => Promise.reject(down));
    expect(await getGeoFenceKinds().then(() => 'answered', (err: unknown) => err)).toBe(down);
  });
});
