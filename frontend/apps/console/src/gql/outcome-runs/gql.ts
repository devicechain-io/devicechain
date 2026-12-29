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
    "\n  query OutcomeExecutions($token: String, $after: String, $first: Int!) {\n    outcomeExecutions(token: $token, after: $after, first: $first) {\n      rows {\n        token version reviewDigest termsDigest spec state expiresAt startedBy startedAt confirmedUntil\n        stoppedAt stopCode lastBulkChange pendingDelivery\n      }\n      nextCursor\n    }\n  }\n": typeof types.OutcomeExecutionsDocument,
    "\n  query OutcomeStopTargets($after: String, $first: Int!) {\n    outcomeStopTargets(after: $after, first: $first) { rows { token version reviewDigest } nextCursor }\n  }\n": typeof types.OutcomeStopTargetsDocument,
    "\n  mutation StartOutcomeExecution($reviewDigest: String!, $termsDigest: String!) {\n    startOutcomeExecution(reviewDigest: $reviewDigest, termsDigest: $termsDigest)\n  }\n": typeof types.StartOutcomeExecutionDocument,
    "\n  mutation StopOutcomeExecution($reviewDigest: String!) {\n    stopOutcomeExecution(reviewDigest: $reviewDigest)\n  }\n": typeof types.StopOutcomeExecutionDocument,
    "\n  query OutcomeExecutionPolicy {\n    intentExecutionPolicy { available enabled }\n  }\n": typeof types.OutcomeExecutionPolicyDocument,
};
const documents: Documents = {
    "\n  query OutcomeExecutions($token: String, $after: String, $first: Int!) {\n    outcomeExecutions(token: $token, after: $after, first: $first) {\n      rows {\n        token version reviewDigest termsDigest spec state expiresAt startedBy startedAt confirmedUntil\n        stoppedAt stopCode lastBulkChange pendingDelivery\n      }\n      nextCursor\n    }\n  }\n": types.OutcomeExecutionsDocument,
    "\n  query OutcomeStopTargets($after: String, $first: Int!) {\n    outcomeStopTargets(after: $after, first: $first) { rows { token version reviewDigest } nextCursor }\n  }\n": types.OutcomeStopTargetsDocument,
    "\n  mutation StartOutcomeExecution($reviewDigest: String!, $termsDigest: String!) {\n    startOutcomeExecution(reviewDigest: $reviewDigest, termsDigest: $termsDigest)\n  }\n": types.StartOutcomeExecutionDocument,
    "\n  mutation StopOutcomeExecution($reviewDigest: String!) {\n    stopOutcomeExecution(reviewDigest: $reviewDigest)\n  }\n": types.StopOutcomeExecutionDocument,
    "\n  query OutcomeExecutionPolicy {\n    intentExecutionPolicy { available enabled }\n  }\n": types.OutcomeExecutionPolicyDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query OutcomeExecutions($token: String, $after: String, $first: Int!) {\n    outcomeExecutions(token: $token, after: $after, first: $first) {\n      rows {\n        token version reviewDigest termsDigest spec state expiresAt startedBy startedAt confirmedUntil\n        stoppedAt stopCode lastBulkChange pendingDelivery\n      }\n      nextCursor\n    }\n  }\n"): typeof import('./graphql').OutcomeExecutionsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query OutcomeStopTargets($after: String, $first: Int!) {\n    outcomeStopTargets(after: $after, first: $first) { rows { token version reviewDigest } nextCursor }\n  }\n"): typeof import('./graphql').OutcomeStopTargetsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation StartOutcomeExecution($reviewDigest: String!, $termsDigest: String!) {\n    startOutcomeExecution(reviewDigest: $reviewDigest, termsDigest: $termsDigest)\n  }\n"): typeof import('./graphql').StartOutcomeExecutionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation StopOutcomeExecution($reviewDigest: String!) {\n    stopOutcomeExecution(reviewDigest: $reviewDigest)\n  }\n"): typeof import('./graphql').StopOutcomeExecutionDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query OutcomeExecutionPolicy {\n    intentExecutionPolicy { available enabled }\n  }\n"): typeof import('./graphql').OutcomeExecutionPolicyDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
