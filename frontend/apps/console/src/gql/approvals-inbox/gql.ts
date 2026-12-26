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
    "\n  query AutomationApprovalsWaiting {\n    automationApprovalsWaiting {\n      reviews { token profileToken ruleToken kind outcome createdBy createdAt approvals requiredApprovals }\n      policyChanges { token profileToken proposedBy proposedAt effectiveAt }\n      limited\n    }\n  }\n": typeof types.AutomationApprovalsWaitingDocument,
    "\n  query BulkChangesWaiting($criteria: BulkChangeSearchCriteria!) {\n    bulkChanges(criteria: $criteria) {\n      results { token name kind dispatch targetKind targetCount initiator createdAt expiresAt }\n      pagination { totalRecords }\n    }\n  }\n": typeof types.BulkChangesWaitingDocument,
    "\n  query BulkChangeWaiting($token: String!) {\n    bulkChange(token: $token) { token name kind dispatch targetKind targetCount initiator createdAt expiresAt }\n  }\n": typeof types.BulkChangeWaitingDocument,
};
const documents: Documents = {
    "\n  query AutomationApprovalsWaiting {\n    automationApprovalsWaiting {\n      reviews { token profileToken ruleToken kind outcome createdBy createdAt approvals requiredApprovals }\n      policyChanges { token profileToken proposedBy proposedAt effectiveAt }\n      limited\n    }\n  }\n": types.AutomationApprovalsWaitingDocument,
    "\n  query BulkChangesWaiting($criteria: BulkChangeSearchCriteria!) {\n    bulkChanges(criteria: $criteria) {\n      results { token name kind dispatch targetKind targetCount initiator createdAt expiresAt }\n      pagination { totalRecords }\n    }\n  }\n": types.BulkChangesWaitingDocument,
    "\n  query BulkChangeWaiting($token: String!) {\n    bulkChange(token: $token) { token name kind dispatch targetKind targetCount initiator createdAt expiresAt }\n  }\n": types.BulkChangeWaitingDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AutomationApprovalsWaiting {\n    automationApprovalsWaiting {\n      reviews { token profileToken ruleToken kind outcome createdBy createdAt approvals requiredApprovals }\n      policyChanges { token profileToken proposedBy proposedAt effectiveAt }\n      limited\n    }\n  }\n"): typeof import('./graphql').AutomationApprovalsWaitingDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BulkChangesWaiting($criteria: BulkChangeSearchCriteria!) {\n    bulkChanges(criteria: $criteria) {\n      results { token name kind dispatch targetKind targetCount initiator createdAt expiresAt }\n      pagination { totalRecords }\n    }\n  }\n"): typeof import('./graphql').BulkChangesWaitingDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BulkChangeWaiting($token: String!) {\n    bulkChange(token: $token) { token name kind dispatch targetKind targetCount initiator createdAt expiresAt }\n  }\n"): typeof import('./graphql').BulkChangeWaitingDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
