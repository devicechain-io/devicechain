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
    "\n  query IntentApprovalsWaiting {\n    intentApprovalsWaiting {\n      reviews { token cohortSize requiredApprovals approval { digest version requestedBy requestedAt reviewBy reviewers } }\n      limited\n    }\n  }\n": typeof types.IntentApprovalsWaitingDocument,
    "\n  query IntentReview($token: String!, $version: Int!, $digest: String!) {\n    intent(token: $token) { token name description owner }\n    intentVersions(token: $token, criteria: { pageNumber: 1, pageSize: 100 }) { results { version spec specDigest publishedBy createdAt } }\n    previewIntentActivation(token: $token, version: $version, approvalDigest: $digest) {\n      digest version specDigest cohortSize requiredApprovals maxDevicesPerWave maxWavesPerHour maxOpenWaves\n      shadowReport { from to plansRecorded wouldBeBulkChanges wouldBeLines refusals { code count } }\n      approval { digest version round state requestedBy requestedAt reviewBy expiresAt reviewers }\n    }\n  }\n": typeof types.IntentReviewDocument,
    "\n  mutation ApproveIntentActivation($token: String!, $version: Int!, $digest: String!, $round: Int!) {\n    approveIntentActivation(token: $token, version: $version, approvalDigest: $digest, round: $round) { state }\n  }\n": typeof types.ApproveIntentActivationDocument,
    "\n  mutation RevokeIntentApproval($token: String!, $digest: String!) {\n    revokeIntentApproval(token: $token, approvalDigest: $digest) { state }\n  }\n": typeof types.RevokeIntentApprovalDocument,
    "\n  query IntentAgentProposals($criteria: AgentProposalSearchCriteria!) {\n    agentProposals(criteria: $criteria) {\n      results { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note resultRef }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n": typeof types.IntentAgentProposalsDocument,
    "\n  query IntentAgentProposalDetail($token: String!) {\n    agentProposal(token: $token) { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note resultRef payload intent { token name description spec specDigest } }\n  }\n": typeof types.IntentAgentProposalDetailDocument,
    "\n  mutation ApproveIntentAgentProposal($token: String!, $digest: String!, $approvalsSeen: Int, $requiredSeen: Int) {\n    approveAgentProposal(token: $token, digest: $digest, approvalsSeen: $approvalsSeen, requiredSeen: $requiredSeen) { token state reasons }\n  }\n": typeof types.ApproveIntentAgentProposalDocument,
    "\n  mutation RejectIntentAgentProposal($token: String!, $note: String) {\n    rejectAgentProposal(token: $token, note: $note) { token }\n  }\n": typeof types.RejectIntentAgentProposalDocument,
};
const documents: Documents = {
    "\n  query IntentApprovalsWaiting {\n    intentApprovalsWaiting {\n      reviews { token cohortSize requiredApprovals approval { digest version requestedBy requestedAt reviewBy reviewers } }\n      limited\n    }\n  }\n": types.IntentApprovalsWaitingDocument,
    "\n  query IntentReview($token: String!, $version: Int!, $digest: String!) {\n    intent(token: $token) { token name description owner }\n    intentVersions(token: $token, criteria: { pageNumber: 1, pageSize: 100 }) { results { version spec specDigest publishedBy createdAt } }\n    previewIntentActivation(token: $token, version: $version, approvalDigest: $digest) {\n      digest version specDigest cohortSize requiredApprovals maxDevicesPerWave maxWavesPerHour maxOpenWaves\n      shadowReport { from to plansRecorded wouldBeBulkChanges wouldBeLines refusals { code count } }\n      approval { digest version round state requestedBy requestedAt reviewBy expiresAt reviewers }\n    }\n  }\n": types.IntentReviewDocument,
    "\n  mutation ApproveIntentActivation($token: String!, $version: Int!, $digest: String!, $round: Int!) {\n    approveIntentActivation(token: $token, version: $version, approvalDigest: $digest, round: $round) { state }\n  }\n": types.ApproveIntentActivationDocument,
    "\n  mutation RevokeIntentApproval($token: String!, $digest: String!) {\n    revokeIntentApproval(token: $token, approvalDigest: $digest) { state }\n  }\n": types.RevokeIntentApprovalDocument,
    "\n  query IntentAgentProposals($criteria: AgentProposalSearchCriteria!) {\n    agentProposals(criteria: $criteria) {\n      results { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note resultRef }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n": types.IntentAgentProposalsDocument,
    "\n  query IntentAgentProposalDetail($token: String!) {\n    agentProposal(token: $token) { token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note resultRef payload intent { token name description spec specDigest } }\n  }\n": types.IntentAgentProposalDetailDocument,
    "\n  mutation ApproveIntentAgentProposal($token: String!, $digest: String!, $approvalsSeen: Int, $requiredSeen: Int) {\n    approveAgentProposal(token: $token, digest: $digest, approvalsSeen: $approvalsSeen, requiredSeen: $requiredSeen) { token state reasons }\n  }\n": types.ApproveIntentAgentProposalDocument,
    "\n  mutation RejectIntentAgentProposal($token: String!, $note: String) {\n    rejectAgentProposal(token: $token, note: $note) { token }\n  }\n": types.RejectIntentAgentProposalDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query IntentApprovalsWaiting {\n    intentApprovalsWaiting {\n      reviews { token cohortSize requiredApprovals approval { digest version requestedBy requestedAt reviewBy reviewers } }\n      limited\n    }\n  }\n"): typeof import('./graphql').IntentApprovalsWaitingDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query IntentReview($token: String!, $version: Int!, $digest: String!) {\n    intent(token: $token) { token name description owner }\n    intentVersions(token: $token, criteria: { pageNumber: 1, pageSize: 100 }) { results { version spec specDigest publishedBy createdAt } }\n    previewIntentActivation(token: $token, version: $version, approvalDigest: $digest) {\n      digest version specDigest cohortSize requiredApprovals maxDevicesPerWave maxWavesPerHour maxOpenWaves\n      shadowReport { from to plansRecorded wouldBeBulkChanges wouldBeLines refusals { code count } }\n      approval { digest version round state requestedBy requestedAt reviewBy expiresAt reviewers }\n    }\n  }\n"): typeof import('./graphql').IntentReviewDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ApproveIntentActivation($token: String!, $version: Int!, $digest: String!, $round: Int!) {\n    approveIntentActivation(token: $token, version: $version, approvalDigest: $digest, round: $round) { state }\n  }\n"): typeof import('./graphql').ApproveIntentActivationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RevokeIntentApproval($token: String!, $digest: String!) {\n    revokeIntentApproval(token: $token, approvalDigest: $digest) { state }\n  }\n"): typeof import('./graphql').RevokeIntentApprovalDocument;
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
