// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { GraphQLRequestError } from '@devicechain/client';
import { beforeEach, expect, it, vi } from 'vitest';
import { getCommandReissueDetails } from './command-delivery';

const { gqlMock } = vi.hoisted(() => ({ gqlMock: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...await importOriginal<typeof import('@devicechain/client')>(),
  gql: (...args: unknown[]) => gqlMock(...args),
}));

beforeEach(() => { gqlMock.mockReset(); });

it.each(['canReissue', 'reissuedFromId'])('reads an older pod refusing %s as no details', async (field) => {
  const message = `Cannot query field "${field}" on type "Command"`;
  gqlMock.mockRejectedValue(new GraphQLRequestError(message, 200, [{ message }]));
  await expect(getCommandReissueDetails('1', true)).resolves.toBeNull();
});

it('rethrows any other failure', async () => {
  gqlMock.mockRejectedValue(new GraphQLRequestError('permission denied', 200, [{ message: 'permission denied' }]));
  await expect(getCommandReissueDetails('1', true)).rejects.toThrow('permission denied');
});
