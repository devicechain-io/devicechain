// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/device-management';
import type { AgentProposalsQuery, AgentProposalSearchCriteria } from '@/gql/device-management/graphql';

import { listCommandProposals, getCommandProposal, approveCommandProposal, rejectCommandProposal, type CommandAgentProposal, type CommandAgentProposalRow } from './command-proposals';
import { listIntentProposals, getIntentProposal, approveIntentProposal, rejectIntentProposal, type IntentAgentProposal } from './intent-proposals';
import type { AgentProposalSearchCriteria as CommandProposalSearchCriteria } from '@/gql/command-delivery/graphql';

import { refusedAsUnserved, unservedArgument } from './rolling-upgrade';
import { PROPOSAL_AREAS, type ProposalArea } from '@/lib/proposal-areas';
export { COMMAND_PROPOSAL_AREA, INTENT_PROPOSAL_AREA, PROPOSAL_AREAS, type ProposalArea } from '@/lib/proposal-areas';
export type AgentProposal = AgentProposalsQuery['agentProposals']['results'][number] | CommandAgentProposal | IntentAgentProposal;
/** An inbox row: an alarm or intent proposal row, or a command proposal summary (no payload, no rationale). */
export type AgentProposalRow = AgentProposalsQuery['agentProposals']['results'][number] | CommandAgentProposalRow | Awaited<ReturnType<typeof listIntentProposals>>['results'][number];
export type AgentProposalPage = {
  results: AgentProposalRow[];
  pagination: AgentProposalsQuery['agentProposals']['pagination'];
};
export const proposalPath = (area: ProposalArea, token: string) => area === 'device-management'
  ? `/approvals/${encodeURIComponent(token)}` : `/approvals/${area}/${encodeURIComponent(token)}`;
function checkArea(area: string): asserts area is ProposalArea {
  if (!(PROPOSAL_AREAS as readonly string[]).includes(area)) throw new Error('Unknown proposal area');
}

const LIST = graphql(`
  query AgentProposals($criteria: AgentProposalSearchCriteria!) {
    agentProposals(criteria: $criteria) {
      results { token kind state payload targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note }
      pagination { pageStart pageEnd totalRecords }
    }
  }
`);
const DETAIL = graphql(`
  query AgentProposalDetail($token: String!) {
    agentProposal(token: $token) { token kind state payload targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note }
  }
`);
const APPROVE = graphql(`
  mutation ApproveAgentProposal($token: String!, $digest: String!) {
    approveAgentProposal(token: $token, digest: $digest) { token state reasons }
  }
`);
const APPROVE_SHOWN = graphql(`
  mutation ApproveShownAgentProposal($token: String!, $digest: String!, $approvalsSeen: Int) {
    approveAgentProposal(token: $token, digest: $digest, approvalsSeen: $approvalsSeen) { token state reasons }
  }
`);
const APPROVALS_SEEN_UNSERVED = [unservedArgument('Mutation', 'approveAgentProposal', 'approvalsSeen')];
/** Approves with the number of approvals the person was shown. An older server does not take it and refuses before it decides anything, so it is asked again without. */
async function approveDeviceProposal(token: string, digest: string, approvalsSeen: number) {
  try {
    return (await gql('device-management', APPROVE_SHOWN, { token, digest, approvalsSeen })).approveAgentProposal;
  } catch (err) {
    if (!refusedAsUnserved(err, APPROVALS_SEEN_UNSERVED)) throw err;
    return (await gql('device-management', APPROVE, { token, digest })).approveAgentProposal;
  }
}
const REJECT = graphql(`
  mutation RejectAgentProposal($token: String!, $note: String) {
    rejectAgentProposal(token: $token, note: $note) { token }
  }
`);
export async function listAgentProposals(criteria: AgentProposalSearchCriteria): Promise<AgentProposalsQuery['agentProposals']>;
export async function listAgentProposals(area: 'device-management', criteria: AgentProposalSearchCriteria): Promise<AgentProposalsQuery['agentProposals']>;
export async function listAgentProposals(area: ProposalArea, criteria: Omit<AgentProposalSearchCriteria, 'kind'>): Promise<AgentProposalPage>;
export async function listAgentProposals(area: 'command-delivery', criteria: CommandProposalSearchCriteria): Promise<Awaited<ReturnType<typeof listCommandProposals>>>;
export async function listAgentProposals(first: AgentProposalSearchCriteria | ProposalArea, second?: AgentProposalSearchCriteria | CommandProposalSearchCriteria) {
  if (typeof first !== 'string') return (await gql('device-management', LIST, { criteria: first })).agentProposals;
  checkArea(first);
  if (!second) throw new Error('Missing proposal criteria');
  const { kind, ...criteria } = second;
  if (first === 'command-delivery') {
    if (kind && kind !== 'COMMAND_SEND') throw new Error('Invalid command proposal kind');
    return listCommandProposals({ ...criteria, kind: kind || undefined });
  }
  if (first === 'automation') return listIntentProposals(criteria);
  if (kind && kind !== 'ALARM_ACK' && kind !== 'ALARM_CLEAR') throw new Error('Invalid proposal kind');
  return (await gql('device-management', LIST, { criteria: { ...criteria, kind: kind || undefined } })).agentProposals;
}
export async function getAgentProposal(token: string): Promise<AgentProposal>;
export async function getAgentProposal(area: ProposalArea, token: string): Promise<AgentProposal>;
export async function getAgentProposal(first: string, second?: string): Promise<AgentProposal> {
  const area = second === undefined ? 'device-management' : first;
  const token = second ?? first;
  checkArea(area);
  if (area === 'automation') return getIntentProposal(token);
  return area === 'command-delivery' ? getCommandProposal(token) : (await gql('device-management', DETAIL, { token })).agentProposal;
}
/** approvalsSeen is how many approvals the page showed: the server refuses an approval that would carry the proposal out when the person was not told so. */
export async function approveAgentProposal(area: ProposalArea, token: string, digest: string, approvalsSeen: number) {
  checkArea(area);
  if (area === 'automation') return approveIntentProposal(token, digest, approvalsSeen);
  return area === 'command-delivery' ? approveCommandProposal(token, digest) : approveDeviceProposal(token, digest, approvalsSeen);
}
export async function rejectAgentProposal(token: string, note?: string): Promise<void>;
export async function rejectAgentProposal(area: ProposalArea, token: string, note: string | undefined): Promise<void>;
export async function rejectAgentProposal(...args: [string, string?] | [ProposalArea, string, string | undefined]): Promise<void> {
  const area = args.length === 3 ? args[0] : 'device-management';
  const token = args.length === 3 ? args[1] : args[0];
  const note = args.length === 3 ? args[2] : args[1];
  checkArea(area);
  if (area === 'command-delivery') await rejectCommandProposal(token, note);
  else if (area === 'automation') await rejectIntentProposal(token, note);
  else await gql('device-management', REJECT, { token, note });
}
