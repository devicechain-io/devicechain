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
    "\n  query AlarmOwnerAccess {\n    alarmOwnerSession { canWrite canReadMembers }\n  }\n": typeof types.AlarmOwnerAccessDocument,
    "\n  query AlarmOwnerCandidates($pageNumber: Int!, $pageSize: Int!) {\n    alarmOwnerCandidates(pageNumber: $pageNumber, pageSize: $pageSize) {\n      members { reference displayName available }\n      hasMore\n    }\n  }\n": typeof types.AlarmOwnerCandidatesDocument,
    "\n  query AlarmOwnerMembers($references: [String!]!) {\n    alarmOwnerMembers(references: $references) { reference displayName }\n  }\n": typeof types.AlarmOwnerMembersDocument,
};
const documents: Documents = {
    "\n  query AlarmOwnerAccess {\n    alarmOwnerSession { canWrite canReadMembers }\n  }\n": types.AlarmOwnerAccessDocument,
    "\n  query AlarmOwnerCandidates($pageNumber: Int!, $pageSize: Int!) {\n    alarmOwnerCandidates(pageNumber: $pageNumber, pageSize: $pageSize) {\n      members { reference displayName available }\n      hasMore\n    }\n  }\n": types.AlarmOwnerCandidatesDocument,
    "\n  query AlarmOwnerMembers($references: [String!]!) {\n    alarmOwnerMembers(references: $references) { reference displayName }\n  }\n": types.AlarmOwnerMembersDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AlarmOwnerAccess {\n    alarmOwnerSession { canWrite canReadMembers }\n  }\n"): typeof import('./graphql').AlarmOwnerAccessDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AlarmOwnerCandidates($pageNumber: Int!, $pageSize: Int!) {\n    alarmOwnerCandidates(pageNumber: $pageNumber, pageSize: $pageSize) {\n      members { reference displayName available }\n      hasMore\n    }\n  }\n"): typeof import('./graphql').AlarmOwnerCandidatesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AlarmOwnerMembers($references: [String!]!) {\n    alarmOwnerMembers(references: $references) { reference displayName }\n  }\n"): typeof import('./graphql').AlarmOwnerMembersDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
