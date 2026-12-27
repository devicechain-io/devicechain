// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Agents' intent and bulk-change proposals against a pod that does not serve them yet (a rolling upgrade):
// the pod refuses the document before running it, and the console says the service is upgrading.
import { beforeEach, describe, expect, it, vi } from 'vitest';
const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (original) => ({
  ...(await original<typeof import('@devicechain/client')>()),
  gql: h.gql,
}));
import { GraphQLRequestError } from '@devicechain/client';
import { getApprovalStanding } from './approval-standing';
import { getBulkChangeProposal } from './change-proposals';
import { approveIntentProposal, getIntentProposal, listIntentProposals, rejectIntentProposal } from './intent-proposals';

const refused = (message: string) => new GraphQLRequestError(message, 200, [{ message }]);
const calls: [string, string, () => Promise<unknown>][] = [
  ['Query', 'agentProposals', () => listIntentProposals({ pageNumber: 1, pageSize: 25 })],
  ['Query', 'agentProposal', () => getIntentProposal('p')],
  ['Mutation', 'approveAgentProposal', () => approveIntentProposal('p', 'd', { approvalsSeen: 0, requiredSeen: 1 })],
  ['Mutation', 'rejectAgentProposal', () => rejectIntentProposal('p')],
  ['AgentProposal', 'bulkChange', () => getBulkChangeProposal('p')],
];

beforeEach(() => h.gql.mockReset());

describe('intent proposals on an older pod', () => {
  it.each(calls)('says the service is upgrading when %s.%s is not served', async (type, field, call) => {
    h.gql.mockRejectedValueOnce(refused(`Cannot query field "${field}" on type "${type}".`));
    await expect(call()).rejects.toThrow('still upgrading');
  });

  it.each(calls)('lets another failure of %s.%s through unchanged', async (_type, field, call) => {
    const other = refused(`permission denied for ${field}`);
    h.gql.mockRejectedValueOnce(other);
    await expect(call()).rejects.toBe(other);
  });

  it.each(['canApproveKinds', 'mayConfirmOwn'])('leaves unknown what the person may approve when %s is not served, and only then', async (field) => {
    h.gql.mockRejectedValueOnce(refused(`Cannot query field "${field}" on type "AgentApprovalAccess". Did you mean "canApprove"?`));
    h.gql.mockResolvedValueOnce({ agentApprovalAccess: { instanceEnabled: true, canApprove: true } });
    await expect(getApprovalStanding()).resolves.toEqual({ instanceEnabled: true, canApprove: true, canApproveKinds: null, mayConfirmOwn: null });
    const other = refused(`permission denied for ${field}`);
    h.gql.mockRejectedValueOnce(other);
    await expect(getApprovalStanding()).rejects.toBe(other);
  });
});
