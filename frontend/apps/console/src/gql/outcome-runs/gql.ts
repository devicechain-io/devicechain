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
    "\n  query ProfileOutcome($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      token\n      outcome\n      configurationDeclaration { key valueType }\n      activeProfileVersion { version outcome }\n    }\n  }\n": typeof types.ProfileOutcomeDocument,
    "\n  mutation SetDeviceProfileOutcome($token: String!, $declaration: String!) {\n    setDeviceProfileOutcome(token: $token, declaration: $declaration) { outcome }\n  }\n": typeof types.SetDeviceProfileOutcomeDocument,
    "\n  mutation ClearDeviceProfileOutcome($token: String!) {\n    clearDeviceProfileOutcome(token: $token) { outcome }\n  }\n": typeof types.ClearDeviceProfileOutcomeDocument,
    "\n  query OutcomeDevice($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      deviceType { profile { token name activeProfileVersion { version outcome } } }\n    }\n  }\n": typeof types.OutcomeDeviceDocument,
    "\n  query OutcomeGroupMembers($tokens: [String!]!) {\n    entityGroupsByToken(tokens: $tokens) {\n      token\n      members(pagination: { pageNumber: 1, pageSize: 2 }) { results { token } }\n    }\n  }\n": typeof types.OutcomeGroupMembersDocument,
    "\n  query OutcomeExecutions($token: String, $after: String, $first: Int!) {\n    outcomeExecutions(token: $token, after: $after, first: $first) {\n      rows {\n        token version reviewDigest termsDigest spec state expiresAt startedBy startedAt confirmedUntil\n        stoppedAt stopCode lastBulkChange pendingDelivery\n      }\n      nextCursor\n    }\n  }\n": typeof types.OutcomeExecutionsDocument,
    "\n  query OutcomeStopTargets($after: String, $first: Int!) {\n    outcomeStopTargets(after: $after, first: $first) { rows { token version reviewDigest } nextCursor }\n  }\n": typeof types.OutcomeStopTargetsDocument,
    "\n  mutation StartOutcomeExecution($reviewDigest: String!, $termsDigest: String!) {\n    startOutcomeExecution(reviewDigest: $reviewDigest, termsDigest: $termsDigest)\n  }\n": typeof types.StartOutcomeExecutionDocument,
    "\n  mutation StopOutcomeExecution($reviewDigest: String!) {\n    stopOutcomeExecution(reviewDigest: $reviewDigest)\n  }\n": typeof types.StopOutcomeExecutionDocument,
    "\n  query OutcomeExecutionPolicy {\n    intentExecutionPolicy { available enabled }\n  }\n": typeof types.OutcomeExecutionPolicyDocument,
};
const documents: Documents = {
    "\n  query ProfileOutcome($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      token\n      outcome\n      configurationDeclaration { key valueType }\n      activeProfileVersion { version outcome }\n    }\n  }\n": types.ProfileOutcomeDocument,
    "\n  mutation SetDeviceProfileOutcome($token: String!, $declaration: String!) {\n    setDeviceProfileOutcome(token: $token, declaration: $declaration) { outcome }\n  }\n": types.SetDeviceProfileOutcomeDocument,
    "\n  mutation ClearDeviceProfileOutcome($token: String!) {\n    clearDeviceProfileOutcome(token: $token) { outcome }\n  }\n": types.ClearDeviceProfileOutcomeDocument,
    "\n  query OutcomeDevice($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      deviceType { profile { token name activeProfileVersion { version outcome } } }\n    }\n  }\n": types.OutcomeDeviceDocument,
    "\n  query OutcomeGroupMembers($tokens: [String!]!) {\n    entityGroupsByToken(tokens: $tokens) {\n      token\n      members(pagination: { pageNumber: 1, pageSize: 2 }) { results { token } }\n    }\n  }\n": types.OutcomeGroupMembersDocument,
    "\n  query OutcomeExecutions($token: String, $after: String, $first: Int!) {\n    outcomeExecutions(token: $token, after: $after, first: $first) {\n      rows {\n        token version reviewDigest termsDigest spec state expiresAt startedBy startedAt confirmedUntil\n        stoppedAt stopCode lastBulkChange pendingDelivery\n      }\n      nextCursor\n    }\n  }\n": types.OutcomeExecutionsDocument,
    "\n  query OutcomeStopTargets($after: String, $first: Int!) {\n    outcomeStopTargets(after: $after, first: $first) { rows { token version reviewDigest } nextCursor }\n  }\n": types.OutcomeStopTargetsDocument,
    "\n  mutation StartOutcomeExecution($reviewDigest: String!, $termsDigest: String!) {\n    startOutcomeExecution(reviewDigest: $reviewDigest, termsDigest: $termsDigest)\n  }\n": types.StartOutcomeExecutionDocument,
    "\n  mutation StopOutcomeExecution($reviewDigest: String!) {\n    stopOutcomeExecution(reviewDigest: $reviewDigest)\n  }\n": types.StopOutcomeExecutionDocument,
    "\n  query OutcomeExecutionPolicy {\n    intentExecutionPolicy { available enabled }\n  }\n": types.OutcomeExecutionPolicyDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ProfileOutcome($tokens: [String!]!) {\n    deviceProfilesByToken(tokens: $tokens) {\n      token\n      outcome\n      configurationDeclaration { key valueType }\n      activeProfileVersion { version outcome }\n    }\n  }\n"): typeof import('./graphql').ProfileOutcomeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetDeviceProfileOutcome($token: String!, $declaration: String!) {\n    setDeviceProfileOutcome(token: $token, declaration: $declaration) { outcome }\n  }\n"): typeof import('./graphql').SetDeviceProfileOutcomeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ClearDeviceProfileOutcome($token: String!) {\n    clearDeviceProfileOutcome(token: $token) { outcome }\n  }\n"): typeof import('./graphql').ClearDeviceProfileOutcomeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query OutcomeDevice($tokens: [String!]!) {\n    devicesByToken(tokens: $tokens) {\n      token\n      deviceType { profile { token name activeProfileVersion { version outcome } } }\n    }\n  }\n"): typeof import('./graphql').OutcomeDeviceDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query OutcomeGroupMembers($tokens: [String!]!) {\n    entityGroupsByToken(tokens: $tokens) {\n      token\n      members(pagination: { pageNumber: 1, pageSize: 2 }) { results { token } }\n    }\n  }\n"): typeof import('./graphql').OutcomeGroupMembersDocument;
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
