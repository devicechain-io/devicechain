// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/automation';
import type { IntentAgentProposalDetailQuery, AgentProposalSearchCriteria } from '@/gql/automation/graphql';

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
  mutation ApproveIntentAgentProposal($token: String!, $digest: String!) {
    approveAgentProposal(token: $token, digest: $digest) { token state reasons }
  }
`);
const REJECT = graphql(`
  mutation RejectIntentAgentProposal($token: String!, $note: String) {
    rejectAgentProposal(token: $token, note: $note) { token }
  }
`);
export async function listIntentProposals(criteria: AgentProposalSearchCriteria) {
  return (await gql('automation', LIST, { criteria })).agentProposals;
}
export async function getIntentProposal(token: string): Promise<IntentAgentProposal> {
  return (await gql('automation', DETAIL, { token })).agentProposal;
}
export async function approveIntentProposal(token: string, digest: string) {
  return (await gql('automation', APPROVE, { token, digest })).approveAgentProposal;
}
export async function rejectIntentProposal(token: string, note?: string): Promise<void> {
  await gql('automation', REJECT, { token, note });
}
