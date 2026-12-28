// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';

const gql = vi.fn();
vi.mock('@devicechain/client', async (original) => ({
  ...(await original<typeof import('@devicechain/client')>()),
  gql: (...a: unknown[]) => gql(...a),
}));

import { getReplayAvailable, listReplays } from './ingest-failures';

const refusal = (message: string) => new GraphQLRequestError(message, 200, [{ message }]);

describe('replay against a server that predates it', () => {
  beforeEach(() => {
    gql.mockReset();
  });

  it('reads as unavailable with no jobs', async () => {
    gql.mockRejectedValueOnce(refusal('Cannot query field "failedEventReplayAvailable" on type "Query".'));
    expect(await getReplayAvailable()).toBe(false);
    gql.mockRejectedValueOnce(refusal('Cannot query field "failedEventReplays" on type "Query".'));
    expect(await listReplays()).toEqual([]);
  });

  it('reports any other failure', async () => {
    gql.mockRejectedValue(refusal('permission denied'));
    await expect(getReplayAvailable()).rejects.toThrow('permission denied');
    await expect(listReplays()).rejects.toThrow('permission denied');
  });
});
