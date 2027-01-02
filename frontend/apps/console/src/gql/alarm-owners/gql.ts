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
    "\n  query AlarmAssignments($tokens: [String!]!) {\n    alarmsByToken(tokens: $tokens) {\n      token\n      raisedTime\n      assignment { cycleId revision owner ownerName mine state availability }\n    }\n  }\n": typeof types.AlarmAssignmentsDocument,
    "\n  mutation SetAlarmOwner($token: String!, $cycleId: String!, $expectedRevision: String!, $target: AlarmOwnerTarget!) {\n    setAlarmOwner(token: $token, cycleId: $cycleId, expectedRevision: $expectedRevision, target: $target) { token }\n  }\n": typeof types.SetAlarmOwnerDocument,
    "\n  query AlarmsByOwner($pageNumber: Int!, $pageSize: Int!, $owner: AlarmOwnerFilter!, $state: String, $severity: String, $acknowledged: Boolean, $raisedDuringSuppression: Boolean) {\n    alarms(criteria: { pageNumber: $pageNumber, pageSize: $pageSize, owner: $owner, state: $state, severity: $severity, acknowledged: $acknowledged, raisedDuringSuppression: $raisedDuringSuppression }) {\n      results {\n        id token originatorType originatorId originatorToken alarmKey metricKey state acknowledged severity\n        raisedTime clearedTime acknowledgedTime acknowledgedBy lastValue\n      }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n": typeof types.AlarmsByOwnerDocument,
    "\n  query AlarmOwnerHistory($token: String!, $after: String, $first: Int!) {\n    alarmAssignmentHistory(token: $token, after: $after, first: $first) {\n      results { cycleId revision changedAt actor previousOwner newOwner }\n      endCursor hasMore\n    }\n  }\n": typeof types.AlarmOwnerHistoryDocument,
};
const documents: Documents = {
    "\n  query AlarmAssignments($tokens: [String!]!) {\n    alarmsByToken(tokens: $tokens) {\n      token\n      raisedTime\n      assignment { cycleId revision owner ownerName mine state availability }\n    }\n  }\n": types.AlarmAssignmentsDocument,
    "\n  mutation SetAlarmOwner($token: String!, $cycleId: String!, $expectedRevision: String!, $target: AlarmOwnerTarget!) {\n    setAlarmOwner(token: $token, cycleId: $cycleId, expectedRevision: $expectedRevision, target: $target) { token }\n  }\n": types.SetAlarmOwnerDocument,
    "\n  query AlarmsByOwner($pageNumber: Int!, $pageSize: Int!, $owner: AlarmOwnerFilter!, $state: String, $severity: String, $acknowledged: Boolean, $raisedDuringSuppression: Boolean) {\n    alarms(criteria: { pageNumber: $pageNumber, pageSize: $pageSize, owner: $owner, state: $state, severity: $severity, acknowledged: $acknowledged, raisedDuringSuppression: $raisedDuringSuppression }) {\n      results {\n        id token originatorType originatorId originatorToken alarmKey metricKey state acknowledged severity\n        raisedTime clearedTime acknowledgedTime acknowledgedBy lastValue\n      }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n": types.AlarmsByOwnerDocument,
    "\n  query AlarmOwnerHistory($token: String!, $after: String, $first: Int!) {\n    alarmAssignmentHistory(token: $token, after: $after, first: $first) {\n      results { cycleId revision changedAt actor previousOwner newOwner }\n      endCursor hasMore\n    }\n  }\n": types.AlarmOwnerHistoryDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AlarmAssignments($tokens: [String!]!) {\n    alarmsByToken(tokens: $tokens) {\n      token\n      raisedTime\n      assignment { cycleId revision owner ownerName mine state availability }\n    }\n  }\n"): typeof import('./graphql').AlarmAssignmentsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetAlarmOwner($token: String!, $cycleId: String!, $expectedRevision: String!, $target: AlarmOwnerTarget!) {\n    setAlarmOwner(token: $token, cycleId: $cycleId, expectedRevision: $expectedRevision, target: $target) { token }\n  }\n"): typeof import('./graphql').SetAlarmOwnerDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AlarmsByOwner($pageNumber: Int!, $pageSize: Int!, $owner: AlarmOwnerFilter!, $state: String, $severity: String, $acknowledged: Boolean, $raisedDuringSuppression: Boolean) {\n    alarms(criteria: { pageNumber: $pageNumber, pageSize: $pageSize, owner: $owner, state: $state, severity: $severity, acknowledged: $acknowledged, raisedDuringSuppression: $raisedDuringSuppression }) {\n      results {\n        id token originatorType originatorId originatorToken alarmKey metricKey state acknowledged severity\n        raisedTime clearedTime acknowledgedTime acknowledgedBy lastValue\n      }\n      pagination { pageStart pageEnd totalRecords }\n    }\n  }\n"): typeof import('./graphql').AlarmsByOwnerDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AlarmOwnerHistory($token: String!, $after: String, $first: Int!) {\n    alarmAssignmentHistory(token: $token, after: $after, first: $first) {\n      results { cycleId revision changedAt actor previousOwner newOwner }\n      endCursor hasMore\n    }\n  }\n"): typeof import('./graphql').AlarmOwnerHistoryDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
