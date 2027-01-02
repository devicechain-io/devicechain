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
    "\n  query BoardReports($criteria: BoardReportSearchCriteria!) {\n    boardReports(criteria: $criteria) {\n      enabled\n      results {\n        token\n        name\n        updatedAt\n        dashboardToken\n        channelToken\n        owner\n        permissionExpiresAt\n        recipients {\n          email\n          stopped\n        }\n        cron\n        timeZone\n        windowDays\n        nextSendAt\n        pausedAt\n        pauseReason\n        canManage\n        attachCsv\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.BoardReportsDocument,
    "\n  query BoardReportsBeforeCsv($criteria: BoardReportSearchCriteria!) {\n    boardReports(criteria: $criteria) {\n      enabled\n      results {\n        token\n        name\n        updatedAt\n        dashboardToken\n        channelToken\n        owner\n        permissionExpiresAt\n        recipients {\n          email\n          stopped\n        }\n        cron\n        timeZone\n        windowDays\n        nextSendAt\n        pausedAt\n        pauseReason\n        canManage\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.BoardReportsBeforeCsvDocument,
    "\n  query BoardReportRuns($criteria: BoardReportRunSearchCriteria!) {\n    boardReportRuns(criteria: $criteria) {\n      results {\n        scheduledFor\n        status\n        reason\n        attempts\n        nextAttemptAt\n        deliveries {\n          email\n          status\n          reason\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.BoardReportRunsDocument,
    "\n  mutation SaveBoardReport($request: BoardReportSaveRequest!) {\n    saveBoardReport(request: $request) {\n      token\n    }\n  }\n": typeof types.SaveBoardReportDocument,
    "\n  mutation PauseBoardReport($token: String!) {\n    pauseBoardReport(token: $token) {\n      token\n    }\n  }\n": typeof types.PauseBoardReportDocument,
    "\n  mutation DeleteBoardReport($token: String!) {\n    deleteBoardReport(token: $token)\n  }\n": typeof types.DeleteBoardReportDocument,
    "\n  mutation SetBoardReportDelivery($token: String!, $receive: Boolean!) {\n    setBoardReportDelivery(token: $token, receive: $receive) {\n      token\n    }\n  }\n": typeof types.SetBoardReportDeliveryDocument,
    "\n  mutation TestBoardReport($token: String!) {\n    testBoardReport(token: $token) {\n      sentTo\n      withheld\n    }\n  }\n": typeof types.TestBoardReportDocument,
};
const documents: Documents = {
    "\n  query BoardReports($criteria: BoardReportSearchCriteria!) {\n    boardReports(criteria: $criteria) {\n      enabled\n      results {\n        token\n        name\n        updatedAt\n        dashboardToken\n        channelToken\n        owner\n        permissionExpiresAt\n        recipients {\n          email\n          stopped\n        }\n        cron\n        timeZone\n        windowDays\n        nextSendAt\n        pausedAt\n        pauseReason\n        canManage\n        attachCsv\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.BoardReportsDocument,
    "\n  query BoardReportsBeforeCsv($criteria: BoardReportSearchCriteria!) {\n    boardReports(criteria: $criteria) {\n      enabled\n      results {\n        token\n        name\n        updatedAt\n        dashboardToken\n        channelToken\n        owner\n        permissionExpiresAt\n        recipients {\n          email\n          stopped\n        }\n        cron\n        timeZone\n        windowDays\n        nextSendAt\n        pausedAt\n        pauseReason\n        canManage\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.BoardReportsBeforeCsvDocument,
    "\n  query BoardReportRuns($criteria: BoardReportRunSearchCriteria!) {\n    boardReportRuns(criteria: $criteria) {\n      results {\n        scheduledFor\n        status\n        reason\n        attempts\n        nextAttemptAt\n        deliveries {\n          email\n          status\n          reason\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.BoardReportRunsDocument,
    "\n  mutation SaveBoardReport($request: BoardReportSaveRequest!) {\n    saveBoardReport(request: $request) {\n      token\n    }\n  }\n": types.SaveBoardReportDocument,
    "\n  mutation PauseBoardReport($token: String!) {\n    pauseBoardReport(token: $token) {\n      token\n    }\n  }\n": types.PauseBoardReportDocument,
    "\n  mutation DeleteBoardReport($token: String!) {\n    deleteBoardReport(token: $token)\n  }\n": types.DeleteBoardReportDocument,
    "\n  mutation SetBoardReportDelivery($token: String!, $receive: Boolean!) {\n    setBoardReportDelivery(token: $token, receive: $receive) {\n      token\n    }\n  }\n": types.SetBoardReportDeliveryDocument,
    "\n  mutation TestBoardReport($token: String!) {\n    testBoardReport(token: $token) {\n      sentTo\n      withheld\n    }\n  }\n": types.TestBoardReportDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BoardReports($criteria: BoardReportSearchCriteria!) {\n    boardReports(criteria: $criteria) {\n      enabled\n      results {\n        token\n        name\n        updatedAt\n        dashboardToken\n        channelToken\n        owner\n        permissionExpiresAt\n        recipients {\n          email\n          stopped\n        }\n        cron\n        timeZone\n        windowDays\n        nextSendAt\n        pausedAt\n        pauseReason\n        canManage\n        attachCsv\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').BoardReportsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BoardReportsBeforeCsv($criteria: BoardReportSearchCriteria!) {\n    boardReports(criteria: $criteria) {\n      enabled\n      results {\n        token\n        name\n        updatedAt\n        dashboardToken\n        channelToken\n        owner\n        permissionExpiresAt\n        recipients {\n          email\n          stopped\n        }\n        cron\n        timeZone\n        windowDays\n        nextSendAt\n        pausedAt\n        pauseReason\n        canManage\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').BoardReportsBeforeCsvDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BoardReportRuns($criteria: BoardReportRunSearchCriteria!) {\n    boardReportRuns(criteria: $criteria) {\n      results {\n        scheduledFor\n        status\n        reason\n        attempts\n        nextAttemptAt\n        deliveries {\n          email\n          status\n          reason\n        }\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').BoardReportRunsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SaveBoardReport($request: BoardReportSaveRequest!) {\n    saveBoardReport(request: $request) {\n      token\n    }\n  }\n"): typeof import('./graphql').SaveBoardReportDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation PauseBoardReport($token: String!) {\n    pauseBoardReport(token: $token) {\n      token\n    }\n  }\n"): typeof import('./graphql').PauseBoardReportDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteBoardReport($token: String!) {\n    deleteBoardReport(token: $token)\n  }\n"): typeof import('./graphql').DeleteBoardReportDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetBoardReportDelivery($token: String!, $receive: Boolean!) {\n    setBoardReportDelivery(token: $token, receive: $receive) {\n      token\n    }\n  }\n"): typeof import('./graphql').SetBoardReportDeliveryDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation TestBoardReport($token: String!) {\n    testBoardReport(token: $token) {\n      sentTo\n      withheld\n    }\n  }\n"): typeof import('./graphql').TestBoardReportDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
