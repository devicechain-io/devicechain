// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/automation';
import type { IntentAgentProposalDetailQuery, AgentProposalSearchCriteria } from '@/gql/automation/graphql';
import { orStillUpgrading, unservedField } from '@/lib/api/rolling-upgrade';

/** An intent an agent proposed, with the document a person reviews. */
export type IntentAgentProposal = IntentAgentProposalDetailQuery['agentProposal'];
const LIST = graphql(`
  query IntentAgentProposals($criteria: AgentProposalSearchCriteria!) {
    agentProposals(criteria: $criteria) {
      results { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note resultRef }
      pagination { pageStart pageEnd totalRecords }
    }
  }
`);
const DETAIL = graphql(`
  query IntentAgentProposalDetail($token: String!) {
    agentProposal(token: $token) { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note resultRef payload intent { token name description spec specDigest } }
  }
`);
const APPROVE = graphql(`
  mutation ApproveIntentAgentProposal($token: String!, $digest: String!, $approvalsSeen: Int, $requiredSeen: Int) {
    approveAgentProposal(token: $token, digest: $digest, approvalsSeen: $approvalsSeen, requiredSeen: $requiredSeen) { token state reasons }
  }
`);
const REJECT = graphql(`
  mutation RejectIntentAgentProposal($token: String!, $note: String) {
    rejectAgentProposal(token: $token, note: $note) { token }
  }
`);
// An older automation pod serves none of these four operations and refuses the document before it
// runs anything, so nothing is decided there. The page says so rather than showing an empty inbox.
const INTENT_PROPOSALS_UNSERVED = [
  unservedField('Query', 'agentProposals'), unservedField('Query', 'agentProposal'),
  unservedField('Mutation', 'approveAgentProposal'), unservedField('Mutation', 'rejectAgentProposal'),
];
export async function listIntentProposals(criteria: AgentProposalSearchCriteria) {
  return (await orStillUpgrading(gql('automation', LIST, { criteria }), INTENT_PROPOSALS_UNSERVED)).agentProposals;
}
export async function getIntentProposal(token: string): Promise<IntentAgentProposal> {
  return (await orStillUpgrading(gql('automation', DETAIL, { token }), INTENT_PROPOSALS_UNSERVED)).agentProposal;
}
export async function approveIntentProposal(token: string, digest: string, { approvalsSeen, requiredSeen }: { approvalsSeen: number; requiredSeen: number }) {
  return (await orStillUpgrading(gql('automation', APPROVE, { token, digest, approvalsSeen, requiredSeen }), INTENT_PROPOSALS_UNSERVED)).approveAgentProposal;
}
export async function rejectIntentProposal(token: string, note?: string): Promise<void> {
  await orStillUpgrading(gql('automation', REJECT, { token, note }), INTENT_PROPOSALS_UNSERVED);
}
