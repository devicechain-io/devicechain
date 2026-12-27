// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Agents' bulk-change proposals against a pod that does not serve them yet (a rolling upgrade):
// the pod refuses the document before running it, and the console says the service is upgrading.
import { beforeEach, describe, expect, it, vi } from 'vitest';
const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (original) => ({
  ...(await original<typeof import('@devicechain/client')>()),
  gql: h.gql,
}));
import { GraphQLRequestError } from '@devicechain/client';
import { getApprovableKinds } from './agent-policy';
import { getBulkChangeProposal } from './change-proposals';

const refused = (message: string) => new GraphQLRequestError(message, 200, [{ message }]);
const calls: [string, string, () => Promise<unknown>][] = [
  ['AgentProposal', 'bulkChange', () => getBulkChangeProposal('p')],
];

beforeEach(() => h.gql.mockReset());

describe('agent proposals on an older pod', () => {
  it.each(calls)('says the service is upgrading when %s.%s is not served', async (type, field, call) => {
    h.gql.mockRejectedValueOnce(refused(`Cannot query field "${field}" on type "${type}".`));
    await expect(call()).rejects.toThrow('still upgrading');
  });

  it.each(calls)('lets another failure of %s.%s through unchanged', async (_type, field, call) => {
    const other = refused(`permission denied for ${field}`);
    h.gql.mockRejectedValueOnce(other);
    await expect(call()).rejects.toBe(other);
  });

  it('names no approvable kinds when an older server does not serve them, and only then', async () => {
    h.gql.mockRejectedValueOnce(refused('Cannot query field "canApproveKinds" on type "AgentApprovalAccess". Did you mean "canApprove"?'));
    await expect(getApprovableKinds()).resolves.toEqual([]);
    const other = refused('permission denied for canApproveKinds');
    h.gql.mockRejectedValueOnce(other);
    await expect(getApprovableKinds()).rejects.toBe(other);
  });
});
