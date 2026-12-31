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
    "\n  query OutcomeIntents($token: String, $version: Int, $reviewDigest: String, $after: String, $first: Int!) {\n    outcomeIntents(token: $token, version: $version, reviewDigest: $reviewDigest, after: $after, first: $first) {\n      rows {\n        token version spec specDigest publisher publishedAt retired evidenceDigest\n        trial { since firstAt lastAt coveredMinutes longestGapMinutes counts fresh ownerQualified actions { code count } reasons { code count } resetReason refusal decisionsDigest baseline requiredApprovals }\n        approval { digest version round state requestedBy requestedAt reviewBy expiresAt revokedAt reviewers }\n        reviewedEvidence { since firstAt lastAt coveredMinutes longestGapMinutes counts fresh ownerQualified actions { code count } reasons { code count } resetReason refusal decisionsDigest baseline requiredApprovals }\n      }\n      nextCursor\n    }\n  }\n": typeof types.OutcomeIntentsDocument,
    "\n  query CheckOutcomeIntent($token: String!, $spec: String!) {\n    checkOutcomeIntent(token: $token, spec: $spec) {\n      canonicalSpec specDigest nextVersion targetDigest profileVersion trialAllowed actingAvailable reasons\n    }\n  }\n": typeof types.CheckOutcomeIntentDocument,
    "\n  mutation PublishOutcomeIntent($token: String!, $spec: String!, $expectedVersion: Int!, $targetDigest: String!) {\n    publishOutcomeIntent(token: $token, spec: $spec, expectedVersion: $expectedVersion, targetDigest: $targetDigest) { version }\n  }\n": typeof types.PublishOutcomeIntentDocument,
    "\n  mutation RetireOutcomeIntent($token: String!, $version: Int!) {\n    retireOutcomeIntent(token: $token, version: $version)\n  }\n": typeof types.RetireOutcomeIntentDocument,
    "\n  mutation RequestOutcomeReview($token: String!, $version: Int!, $digest: String!) {\n    requestIntentActivation(token: $token, version: $version, evidenceDigest: $digest, renew: false) { digest state }\n  }\n": typeof types.RequestOutcomeReviewDocument,
    "\n  mutation DeclineOutcomeReview($token: String!, $version: Int!, $digest: String!, $round: Int!) {\n    declineOutcomeReview(token: $token, version: $version, approvalDigest: $digest, round: $round) { state }\n  }\n": typeof types.DeclineOutcomeReviewDocument,
    "\n  mutation PrepareOutcomeExecution($token: String!, $version: Int!, $digest: String!) {\n    prepareIntentExecution(token: $token, version: $version, approvalDigest: $digest) { state termsDigest }\n  }\n": typeof types.PrepareOutcomeExecutionDocument,
    "\n  query OutcomeReviewPolicy {\n    intentActuationPolicy { enabled }\n  }\n": typeof types.OutcomeReviewPolicyDocument,
    "\n  query OutcomeReviewsWaiting {\n    intentApprovalsWaiting {\n      outcomes {\n        reviews { token requiredApprovals approval { digest version requestedBy requestedAt reviewBy reviewers } }\n        limited\n      }\n    }\n  }\n": typeof types.OutcomeReviewsWaitingDocument,
};
const documents: Documents = {
    "\n  query OutcomeIntents($token: String, $version: Int, $reviewDigest: String, $after: String, $first: Int!) {\n    outcomeIntents(token: $token, version: $version, reviewDigest: $reviewDigest, after: $after, first: $first) {\n      rows {\n        token version spec specDigest publisher publishedAt retired evidenceDigest\n        trial { since firstAt lastAt coveredMinutes longestGapMinutes counts fresh ownerQualified actions { code count } reasons { code count } resetReason refusal decisionsDigest baseline requiredApprovals }\n        approval { digest version round state requestedBy requestedAt reviewBy expiresAt revokedAt reviewers }\n        reviewedEvidence { since firstAt lastAt coveredMinutes longestGapMinutes counts fresh ownerQualified actions { code count } reasons { code count } resetReason refusal decisionsDigest baseline requiredApprovals }\n      }\n      nextCursor\n    }\n  }\n": types.OutcomeIntentsDocument,
    "\n  query CheckOutcomeIntent($token: String!, $spec: String!) {\n    checkOutcomeIntent(token: $token, spec: $spec) {\n      canonicalSpec specDigest nextVersion targetDigest profileVersion trialAllowed actingAvailable reasons\n    }\n  }\n": types.CheckOutcomeIntentDocument,
    "\n  mutation PublishOutcomeIntent($token: String!, $spec: String!, $expectedVersion: Int!, $targetDigest: String!) {\n    publishOutcomeIntent(token: $token, spec: $spec, expectedVersion: $expectedVersion, targetDigest: $targetDigest) { version }\n  }\n": types.PublishOutcomeIntentDocument,
    "\n  mutation RetireOutcomeIntent($token: String!, $version: Int!) {\n    retireOutcomeIntent(token: $token, version: $version)\n  }\n": types.RetireOutcomeIntentDocument,
    "\n  mutation RequestOutcomeReview($token: String!, $version: Int!, $digest: String!) {\n    requestIntentActivation(token: $token, version: $version, evidenceDigest: $digest, renew: false) { digest state }\n  }\n": types.RequestOutcomeReviewDocument,
    "\n  mutation DeclineOutcomeReview($token: String!, $version: Int!, $digest: String!, $round: Int!) {\n    declineOutcomeReview(token: $token, version: $version, approvalDigest: $digest, round: $round) { state }\n  }\n": types.DeclineOutcomeReviewDocument,
    "\n  mutation PrepareOutcomeExecution($token: String!, $version: Int!, $digest: String!) {\n    prepareIntentExecution(token: $token, version: $version, approvalDigest: $digest) { state termsDigest }\n  }\n": types.PrepareOutcomeExecutionDocument,
    "\n  query OutcomeReviewPolicy {\n    intentActuationPolicy { enabled }\n  }\n": types.OutcomeReviewPolicyDocument,
    "\n  query OutcomeReviewsWaiting {\n    intentApprovalsWaiting {\n      outcomes {\n        reviews { token requiredApprovals approval { digest version requestedBy requestedAt reviewBy reviewers } }\n        limited\n      }\n    }\n  }\n": types.OutcomeReviewsWaitingDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query OutcomeIntents($token: String, $version: Int, $reviewDigest: String, $after: String, $first: Int!) {\n    outcomeIntents(token: $token, version: $version, reviewDigest: $reviewDigest, after: $after, first: $first) {\n      rows {\n        token version spec specDigest publisher publishedAt retired evidenceDigest\n        trial { since firstAt lastAt coveredMinutes longestGapMinutes counts fresh ownerQualified actions { code count } reasons { code count } resetReason refusal decisionsDigest baseline requiredApprovals }\n        approval { digest version round state requestedBy requestedAt reviewBy expiresAt revokedAt reviewers }\n        reviewedEvidence { since firstAt lastAt coveredMinutes longestGapMinutes counts fresh ownerQualified actions { code count } reasons { code count } resetReason refusal decisionsDigest baseline requiredApprovals }\n      }\n      nextCursor\n    }\n  }\n"): typeof import('./graphql').OutcomeIntentsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CheckOutcomeIntent($token: String!, $spec: String!) {\n    checkOutcomeIntent(token: $token, spec: $spec) {\n      canonicalSpec specDigest nextVersion targetDigest profileVersion trialAllowed actingAvailable reasons\n    }\n  }\n"): typeof import('./graphql').CheckOutcomeIntentDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation PublishOutcomeIntent($token: String!, $spec: String!, $expectedVersion: Int!, $targetDigest: String!) {\n    publishOutcomeIntent(token: $token, spec: $spec, expectedVersion: $expectedVersion, targetDigest: $targetDigest) { version }\n  }\n"): typeof import('./graphql').PublishOutcomeIntentDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RetireOutcomeIntent($token: String!, $version: Int!) {\n    retireOutcomeIntent(token: $token, version: $version)\n  }\n"): typeof import('./graphql').RetireOutcomeIntentDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RequestOutcomeReview($token: String!, $version: Int!, $digest: String!) {\n    requestIntentActivation(token: $token, version: $version, evidenceDigest: $digest, renew: false) { digest state }\n  }\n"): typeof import('./graphql').RequestOutcomeReviewDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeclineOutcomeReview($token: String!, $version: Int!, $digest: String!, $round: Int!) {\n    declineOutcomeReview(token: $token, version: $version, approvalDigest: $digest, round: $round) { state }\n  }\n"): typeof import('./graphql').DeclineOutcomeReviewDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation PrepareOutcomeExecution($token: String!, $version: Int!, $digest: String!) {\n    prepareIntentExecution(token: $token, version: $version, approvalDigest: $digest) { state termsDigest }\n  }\n"): typeof import('./graphql').PrepareOutcomeExecutionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query OutcomeReviewPolicy {\n    intentActuationPolicy { enabled }\n  }\n"): typeof import('./graphql').OutcomeReviewPolicyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query OutcomeReviewsWaiting {\n    intentApprovalsWaiting {\n      outcomes {\n        reviews { token requiredApprovals approval { digest version requestedBy requestedAt reviewBy reviewers } }\n        limited\n      }\n    }\n  }\n"): typeof import('./graphql').OutcomeReviewsWaitingDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
