/* eslint-disable */
import * as types from './graphql';



/**
 * Map of all GraphQL operations in the project.
 *
 * This map has several performance disadvantages:
 * 1. It is not tree-shakeable, so it will include all operations in the project.
 * 2. It is not minifiable, so the string of a GraphQL query will be multiple times inside the bundle.
 * 3. It does not support dead code elimination, so it will add unused operations.
 *
 * Therefore it is highly recommended to use the babel or swc plugin for production.
 * Learn more about it here: https://the-guild.dev/graphql/codegen/plugins/presets/preset-client#reducing-bundle-size
 */
type Documents = {
    "\n  query IntentAgentProposals($criteria: AgentProposalSearchCriteria!) {\n    agentProposals(criteria: $criteria) {\n      results { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note resultRef }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n": typeof types.IntentAgentProposalsDocument,
    "\n  query IntentAgentProposalDetail($token: String!) {\n    agentProposal(token: $token) { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note resultRef payload intent { token name description spec specDigest } }\n  }\n": typeof types.IntentAgentProposalDetailDocument,
    "\n  mutation ApproveIntentAgentProposal($token: String!, $digest: String!, $approvalsSeen: Int, $requiredSeen: Int) {\n    approveAgentProposal(token: $token, digest: $digest, approvalsSeen: $approvalsSeen, requiredSeen: $requiredSeen) { token state reasons }\n  }\n": typeof types.ApproveIntentAgentProposalDocument,
    "\n  mutation RejectIntentAgentProposal($token: String!, $note: String) {\n    rejectAgentProposal(token: $token, note: $note) { token }\n  }\n": typeof types.RejectIntentAgentProposalDocument,
};
const documents: Documents = {
    "\n  query IntentAgentProposals($criteria: AgentProposalSearchCriteria!) {\n    agentProposals(criteria: $criteria) {\n      results { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note resultRef }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n": types.IntentAgentProposalsDocument,
    "\n  query IntentAgentProposalDetail($token: String!) {\n    agentProposal(token: $token) { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note resultRef payload intent { token name description spec specDigest } }\n  }\n": types.IntentAgentProposalDetailDocument,
    "\n  mutation ApproveIntentAgentProposal($token: String!, $digest: String!, $approvalsSeen: Int, $requiredSeen: Int) {\n    approveAgentProposal(token: $token, digest: $digest, approvalsSeen: $approvalsSeen, requiredSeen: $requiredSeen) { token state reasons }\n  }\n": types.ApproveIntentAgentProposalDocument,
    "\n  mutation RejectIntentAgentProposal($token: String!, $note: String) {\n    rejectAgentProposal(token: $token, note: $note) { token }\n  }\n": types.RejectIntentAgentProposalDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query IntentAgentProposals($criteria: AgentProposalSearchCriteria!) {\n    agentProposals(criteria: $criteria) {\n      results { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note resultRef }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n"): typeof import('./graphql').IntentAgentProposalsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query IntentAgentProposalDetail($token: String!) {\n    agentProposal(token: $token) { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note resultRef payload intent { token name description spec specDigest } }\n  }\n"): typeof import('./graphql').IntentAgentProposalDetailDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ApproveIntentAgentProposal($token: String!, $digest: String!, $approvalsSeen: Int, $requiredSeen: Int) {\n    approveAgentProposal(token: $token, digest: $digest, approvalsSeen: $approvalsSeen, requiredSeen: $requiredSeen) { token state reasons }\n  }\n"): typeof import('./graphql').ApproveIntentAgentProposalDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RejectIntentAgentProposal($token: String!, $note: String) {\n    rejectAgentProposal(token: $token, note: $note) { token }\n  }\n"): typeof import('./graphql').RejectIntentAgentProposalDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
