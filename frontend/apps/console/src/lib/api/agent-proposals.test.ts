// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { beforeEach, expect, it, vi } from 'vitest';
const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (original) => ({ ...(await original<typeof import('@devicechain/client')>()), gql: h.gql }));
import { GraphQLRequestError } from '@devicechain/client';
import { approveAgentProposal, getAgentProposal, listAgentProposals, rejectAgentProposal } from './agent-proposals';

const shown = { approvalsSeen: 1, requiredSeen: 2, valuesSeen: 'values-1' };
beforeEach(() => {
  h.gql.mockReset();
  h.gql.mockResolvedValue({ agentProposal: { token: 'p1' }, agentProposals: { results: [] },
    approveAgentProposal: { token: 'p1', state: 'EXECUTED', reasons: [] } });
});
it('routes command list and detail to the fixed command owner', async () => {
  await listAgentProposals('command-delivery', { pageNumber: 2, pageSize: 25, kind: 'COMMAND_SEND' });
  expect(h.gql.mock.calls[0][0]).toBe('command-delivery');
  expect(h.gql.mock.calls[0][2]).toEqual({ criteria: { pageNumber: 2, pageSize: 25, kind: 'COMMAND_SEND' } });
  await getAgentProposal('command-delivery', 'p1');
  expect(h.gql.mock.calls[1][0]).toBe('command-delivery');
  expect(String(h.gql.mock.calls[1][1])).toContain('resultRef');
  expect(h.gql.mock.calls[1][2]).toEqual({ token: 'p1' });
});
it('sends only the stored token and displayed digest on command approval', async () => {
  await approveAgentProposal('command-delivery', 'p1', 'displayed-digest', { approvalsSeen: 0, requiredSeen: 1 });
  expect(h.gql).toHaveBeenCalledExactlyOnceWith('command-delivery', expect.anything(), { token: 'p1', digest: 'displayed-digest' });
  const document = String(h.gql.mock.calls[0][1]);
  expect(document).toContain('approveAgentProposal(token: $token, digest: $digest)');
  expect(document).not.toMatch(/payload|input|arguments/);
});
it('keeps the old alarm signatures and rejects an unknown owner', async () => {
  await getAgentProposal('p1');
  await approveAgentProposal('device-management', 'p1', 'd', shown);
  await rejectAgentProposal('p1', 'note');
  expect(h.gql.mock.calls.map(call => call[0])).toEqual(['device-management', 'device-management', 'device-management']);
  expect(h.gql.mock.calls[1][2]).toEqual({ token: 'p1', digest: 'd', ...shown });
  await expect(getAgentProposal('https://other.invalid' as never, 'p1')).rejects.toThrow('Unknown proposal area');
  expect(h.gql).toHaveBeenCalledTimes(3);
});
it('approves on an older pod without the count it does not take, and only then', async () => {
  const refused = (message: string) => new GraphQLRequestError(message, 200, [{ message }]);
  h.gql.mockRejectedValueOnce(refused('Unknown argument "approvalsSeen" on field "Mutation.approveAgentProposal".'));
  await approveAgentProposal('device-management', 'p1', 'd', shown);
  expect(h.gql.mock.calls.map(call => call[2])).toEqual([{ token: 'p1', digest: 'd', ...shown }, { token: 'p1', digest: 'd' }]);
  const other = refused('another decision on this proposal landed');
  h.gql.mockRejectedValueOnce(other);
  await expect(approveAgentProposal('device-management', 'p1', 'd', shown)).rejects.toBe(other);
  expect(h.gql).toHaveBeenCalledTimes(3);
});
it('rejects a command through its owner without resubmitting the action', async () => {
  await rejectAgentProposal('command-delivery', 'p1', 'keep running');
  expect(h.gql).toHaveBeenCalledExactlyOnceWith('command-delivery', expect.anything(), { token: 'p1', note: 'keep running' });
});
