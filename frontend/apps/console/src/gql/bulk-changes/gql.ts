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
    "\n  query BulkChanges($criteria: BulkChangeSearchCriteria!) {\n    bulkChanges(criteria: $criteria) {\n      results {\n        token\n        name\n        kind\n        dispatch\n        evidence\n        createdAt\n        targetCount\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.BulkChangesDocument,
    "\n  fragment BulkChangeDetailFields on BulkChange {\n    token\n    name\n    kind\n    dispatch\n    evidence\n    createdAt\n    expiresAt\n    initiator\n    targetKind\n    targetCount\n    executor\n    pauseReason\n    holdCode\n    holdSince\n    lastProgressAt\n    lastErrorCode\n    reversalOf { token }\n    safety { effectivePostsPerSecond effectiveFailureThreshold effectiveAmbiguityThreshold }\n    contractVersion\n    contractDigest\n    progress {\n      planned\n      posted\n      refused\n      skipped\n      cancelled\n      confirmed\n      serverApplied\n      failed\n      superseded\n      ambiguous\n      resolved\n      awaitingEvidence\n    }\n  }\n": typeof types.BulkChangeDetailFieldsFragmentDoc,
    "\n  query BulkChange($token: String!) {\n    bulkChange(token: $token) {\n      ...BulkChangeDetailFields\n      lastErrorAt\n      progress {\n        retrying\n      }\n    }\n  }\n": typeof types.BulkChangeDocument,
    "\n  query BulkChangeWithoutRetryDiagnostics($token: String!) {\n    bulkChange(token: $token) {\n      ...BulkChangeDetailFields\n    }\n  }\n": typeof types.BulkChangeWithoutRetryDiagnosticsDocument,
    "\n  query BulkChangeContract($token: String!) {\n    bulkChange(token: $token) {\n      contractDigest\n      contract\n    }\n  }\n": typeof types.BulkChangeContractDocument,
    "\n  fragment BulkChangeLineFields on BulkChangeLine {\n    ordinal\n    targetToken\n    redacted\n    posting\n    settlement\n    code\n    detail\n    lastErrorCode\n  }\n": typeof types.BulkChangeLineFieldsFragmentDoc,
    "\n  query BulkChangeLines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {\n    bulkChangeLines(token: $token, criteria: $criteria) {\n      results {\n        ...BulkChangeLineFields\n        lastErrorAt\n      }\n      pagination {\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.BulkChangeLinesDocument,
    "\n  query BulkChangeLinesWithoutErrorTime($token: String!, $criteria: BulkChangeLineSearchCriteria!) {\n    bulkChangeLines(token: $token, criteria: $criteria) {\n      results {\n        ...BulkChangeLineFields\n      }\n      pagination {\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.BulkChangeLinesWithoutErrorTimeDocument,
    "\n  query BulkChangeOTALines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {\n    bulkChangeLines(token: $token, criteria: $criteria) {\n      results { ...BulkChangeLineFields lastErrorAt otaAssignmentToken otaAttemptToken }\n      pagination { pageEnd totalRecords }\n    }\n  }\n": typeof types.BulkChangeOtaLinesDocument,
    "\n  query BulkChangeCommandLines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {\n    bulkChangeLines(token: $token, criteria: $criteria) {\n      results { ...BulkChangeLineFields lastErrorAt commandToken }\n      pagination { pageEnd totalRecords }\n    }\n  }\n": typeof types.BulkChangeCommandLinesDocument,
    "\n  query BulkChangeOTAReadiness {\n    bulkChangeReadiness { kindAvailability { kind requiredDriverProtocol available } }\n  }\n": typeof types.BulkChangeOtaReadinessDocument,
    "\n  fragment BulkChangePlanFields on BulkChangePlan {\n    admittedCount\n    refusedCount\n    refusals { ordinal token code }\n    planDigest\n    contractDigest\n  }\n": typeof types.BulkChangePlanFieldsFragmentDoc,
    "\n  query PlanBulkChange($request: BulkChangeCreateRequest!) {\n    planBulkChange(request: $request) { ...BulkChangePlanFields }\n  }\n": typeof types.PlanBulkChangeDocument,
    "\n  query PlanOTABulkChange($request: BulkChangeCreateRequest!) {\n    planBulkChange(request: $request) { ...BulkChangePlanFields otaContract }\n  }\n": typeof types.PlanOtaBulkChangeDocument,
    "\n  mutation CreateBulkChange($request: BulkChangeCreateRequest!) {\n    createBulkChange(request: $request) { token planDigest contractDigest }\n  }\n": typeof types.CreateBulkChangeDocument,
    "\n  mutation StartBulkChange($token: String!, $contractDigest: String!) {\n    startBulkChange(token: $token, contractDigest: $contractDigest) { dispatch }\n  }\n": typeof types.StartBulkChangeDocument,
    "\n  mutation PauseBulkChange($token: String!) {\n    pauseBulkChange(token: $token) { dispatch }\n  }\n": typeof types.PauseBulkChangeDocument,
    "\n  mutation AbortBulkChange($token: String!) {\n    abortBulkChange(token: $token) { dispatch }\n  }\n": typeof types.AbortBulkChangeDocument,
    "\n  query PreviewBulkChangeResume($token: String!, $safety: BulkChangeSafetyInput) {\n    previewBulkChangeResume(token: $token, safety: $safety) {\n      withinContract thresholdStillExceeded contractDigest contract\n    }\n  }\n": typeof types.PreviewBulkChangeResumeDocument,
    "\n  mutation ResumeBulkChange($token: String!, $safety: BulkChangeSafetyInput, $contractDigest: String!) {\n    resumeBulkChange(token: $token, safety: $safety, contractDigest: $contractDigest) { dispatch }\n  }\n": typeof types.ResumeBulkChangeDocument,
    "\n  query PreviewBulkChangeReversal($request: BulkChangeReversalRequest!) {\n    previewBulkChangeReversal(request: $request) {\n      reversibleCount changedSinceCount redactedCount alreadyReversedCount notPostedCount planDigest\n    }\n  }\n": typeof types.PreviewBulkChangeReversalDocument,
    "\n  mutation ReverseBulkChange($request: BulkChangeReversalRequest!) {\n    reverseBulkChange(request: $request) { token planDigest }\n  }\n": typeof types.ReverseBulkChangeDocument,
};
const documents: Documents = {
    "\n  query BulkChanges($criteria: BulkChangeSearchCriteria!) {\n    bulkChanges(criteria: $criteria) {\n      results {\n        token\n        name\n        kind\n        dispatch\n        evidence\n        createdAt\n        targetCount\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.BulkChangesDocument,
    "\n  fragment BulkChangeDetailFields on BulkChange {\n    token\n    name\n    kind\n    dispatch\n    evidence\n    createdAt\n    expiresAt\n    initiator\n    targetKind\n    targetCount\n    executor\n    pauseReason\n    holdCode\n    holdSince\n    lastProgressAt\n    lastErrorCode\n    reversalOf { token }\n    safety { effectivePostsPerSecond effectiveFailureThreshold effectiveAmbiguityThreshold }\n    contractVersion\n    contractDigest\n    progress {\n      planned\n      posted\n      refused\n      skipped\n      cancelled\n      confirmed\n      serverApplied\n      failed\n      superseded\n      ambiguous\n      resolved\n      awaitingEvidence\n    }\n  }\n": types.BulkChangeDetailFieldsFragmentDoc,
    "\n  query BulkChange($token: String!) {\n    bulkChange(token: $token) {\n      ...BulkChangeDetailFields\n      lastErrorAt\n      progress {\n        retrying\n      }\n    }\n  }\n": types.BulkChangeDocument,
    "\n  query BulkChangeWithoutRetryDiagnostics($token: String!) {\n    bulkChange(token: $token) {\n      ...BulkChangeDetailFields\n    }\n  }\n": types.BulkChangeWithoutRetryDiagnosticsDocument,
    "\n  query BulkChangeContract($token: String!) {\n    bulkChange(token: $token) {\n      contractDigest\n      contract\n    }\n  }\n": types.BulkChangeContractDocument,
    "\n  fragment BulkChangeLineFields on BulkChangeLine {\n    ordinal\n    targetToken\n    redacted\n    posting\n    settlement\n    code\n    detail\n    lastErrorCode\n  }\n": types.BulkChangeLineFieldsFragmentDoc,
    "\n  query BulkChangeLines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {\n    bulkChangeLines(token: $token, criteria: $criteria) {\n      results {\n        ...BulkChangeLineFields\n        lastErrorAt\n      }\n      pagination {\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.BulkChangeLinesDocument,
    "\n  query BulkChangeLinesWithoutErrorTime($token: String!, $criteria: BulkChangeLineSearchCriteria!) {\n    bulkChangeLines(token: $token, criteria: $criteria) {\n      results {\n        ...BulkChangeLineFields\n      }\n      pagination {\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.BulkChangeLinesWithoutErrorTimeDocument,
    "\n  query BulkChangeOTALines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {\n    bulkChangeLines(token: $token, criteria: $criteria) {\n      results { ...BulkChangeLineFields lastErrorAt otaAssignmentToken otaAttemptToken }\n      pagination { pageEnd totalRecords }\n    }\n  }\n": types.BulkChangeOtaLinesDocument,
    "\n  query BulkChangeCommandLines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {\n    bulkChangeLines(token: $token, criteria: $criteria) {\n      results { ...BulkChangeLineFields lastErrorAt commandToken }\n      pagination { pageEnd totalRecords }\n    }\n  }\n": types.BulkChangeCommandLinesDocument,
    "\n  query BulkChangeOTAReadiness {\n    bulkChangeReadiness { kindAvailability { kind requiredDriverProtocol available } }\n  }\n": types.BulkChangeOtaReadinessDocument,
    "\n  fragment BulkChangePlanFields on BulkChangePlan {\n    admittedCount\n    refusedCount\n    refusals { ordinal token code }\n    planDigest\n    contractDigest\n  }\n": types.BulkChangePlanFieldsFragmentDoc,
    "\n  query PlanBulkChange($request: BulkChangeCreateRequest!) {\n    planBulkChange(request: $request) { ...BulkChangePlanFields }\n  }\n": types.PlanBulkChangeDocument,
    "\n  query PlanOTABulkChange($request: BulkChangeCreateRequest!) {\n    planBulkChange(request: $request) { ...BulkChangePlanFields otaContract }\n  }\n": types.PlanOtaBulkChangeDocument,
    "\n  mutation CreateBulkChange($request: BulkChangeCreateRequest!) {\n    createBulkChange(request: $request) { token planDigest contractDigest }\n  }\n": types.CreateBulkChangeDocument,
    "\n  mutation StartBulkChange($token: String!, $contractDigest: String!) {\n    startBulkChange(token: $token, contractDigest: $contractDigest) { dispatch }\n  }\n": types.StartBulkChangeDocument,
    "\n  mutation PauseBulkChange($token: String!) {\n    pauseBulkChange(token: $token) { dispatch }\n  }\n": types.PauseBulkChangeDocument,
    "\n  mutation AbortBulkChange($token: String!) {\n    abortBulkChange(token: $token) { dispatch }\n  }\n": types.AbortBulkChangeDocument,
    "\n  query PreviewBulkChangeResume($token: String!, $safety: BulkChangeSafetyInput) {\n    previewBulkChangeResume(token: $token, safety: $safety) {\n      withinContract thresholdStillExceeded contractDigest contract\n    }\n  }\n": types.PreviewBulkChangeResumeDocument,
    "\n  mutation ResumeBulkChange($token: String!, $safety: BulkChangeSafetyInput, $contractDigest: String!) {\n    resumeBulkChange(token: $token, safety: $safety, contractDigest: $contractDigest) { dispatch }\n  }\n": types.ResumeBulkChangeDocument,
    "\n  query PreviewBulkChangeReversal($request: BulkChangeReversalRequest!) {\n    previewBulkChangeReversal(request: $request) {\n      reversibleCount changedSinceCount redactedCount alreadyReversedCount notPostedCount planDigest\n    }\n  }\n": types.PreviewBulkChangeReversalDocument,
    "\n  mutation ReverseBulkChange($request: BulkChangeReversalRequest!) {\n    reverseBulkChange(request: $request) { token planDigest }\n  }\n": types.ReverseBulkChangeDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BulkChanges($criteria: BulkChangeSearchCriteria!) {\n    bulkChanges(criteria: $criteria) {\n      results {\n        token\n        name\n        kind\n        dispatch\n        evidence\n        createdAt\n        targetCount\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').BulkChangesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  fragment BulkChangeDetailFields on BulkChange {\n    token\n    name\n    kind\n    dispatch\n    evidence\n    createdAt\n    expiresAt\n    initiator\n    targetKind\n    targetCount\n    executor\n    pauseReason\n    holdCode\n    holdSince\n    lastProgressAt\n    lastErrorCode\n    reversalOf { token }\n    safety { effectivePostsPerSecond effectiveFailureThreshold effectiveAmbiguityThreshold }\n    contractVersion\n    contractDigest\n    progress {\n      planned\n      posted\n      refused\n      skipped\n      cancelled\n      confirmed\n      serverApplied\n      failed\n      superseded\n      ambiguous\n      resolved\n      awaitingEvidence\n    }\n  }\n"): typeof import('./graphql').BulkChangeDetailFieldsFragmentDoc;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BulkChange($token: String!) {\n    bulkChange(token: $token) {\n      ...BulkChangeDetailFields\n      lastErrorAt\n      progress {\n        retrying\n      }\n    }\n  }\n"): typeof import('./graphql').BulkChangeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BulkChangeWithoutRetryDiagnostics($token: String!) {\n    bulkChange(token: $token) {\n      ...BulkChangeDetailFields\n    }\n  }\n"): typeof import('./graphql').BulkChangeWithoutRetryDiagnosticsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BulkChangeContract($token: String!) {\n    bulkChange(token: $token) {\n      contractDigest\n      contract\n    }\n  }\n"): typeof import('./graphql').BulkChangeContractDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  fragment BulkChangeLineFields on BulkChangeLine {\n    ordinal\n    targetToken\n    redacted\n    posting\n    settlement\n    code\n    detail\n    lastErrorCode\n  }\n"): typeof import('./graphql').BulkChangeLineFieldsFragmentDoc;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BulkChangeLines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {\n    bulkChangeLines(token: $token, criteria: $criteria) {\n      results {\n        ...BulkChangeLineFields\n        lastErrorAt\n      }\n      pagination {\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').BulkChangeLinesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BulkChangeLinesWithoutErrorTime($token: String!, $criteria: BulkChangeLineSearchCriteria!) {\n    bulkChangeLines(token: $token, criteria: $criteria) {\n      results {\n        ...BulkChangeLineFields\n      }\n      pagination {\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').BulkChangeLinesWithoutErrorTimeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BulkChangeOTALines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {\n    bulkChangeLines(token: $token, criteria: $criteria) {\n      results { ...BulkChangeLineFields lastErrorAt otaAssignmentToken otaAttemptToken }\n      pagination { pageEnd totalRecords }\n    }\n  }\n"): typeof import('./graphql').BulkChangeOtaLinesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BulkChangeCommandLines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {\n    bulkChangeLines(token: $token, criteria: $criteria) {\n      results { ...BulkChangeLineFields lastErrorAt commandToken }\n      pagination { pageEnd totalRecords }\n    }\n  }\n"): typeof import('./graphql').BulkChangeCommandLinesDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BulkChangeOTAReadiness {\n    bulkChangeReadiness { kindAvailability { kind requiredDriverProtocol available } }\n  }\n"): typeof import('./graphql').BulkChangeOtaReadinessDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  fragment BulkChangePlanFields on BulkChangePlan {\n    admittedCount\n    refusedCount\n    refusals { ordinal token code }\n    planDigest\n    contractDigest\n  }\n"): typeof import('./graphql').BulkChangePlanFieldsFragmentDoc;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PlanBulkChange($request: BulkChangeCreateRequest!) {\n    planBulkChange(request: $request) { ...BulkChangePlanFields }\n  }\n"): typeof import('./graphql').PlanBulkChangeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PlanOTABulkChange($request: BulkChangeCreateRequest!) {\n    planBulkChange(request: $request) { ...BulkChangePlanFields otaContract }\n  }\n"): typeof import('./graphql').PlanOtaBulkChangeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateBulkChange($request: BulkChangeCreateRequest!) {\n    createBulkChange(request: $request) { token planDigest contractDigest }\n  }\n"): typeof import('./graphql').CreateBulkChangeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation StartBulkChange($token: String!, $contractDigest: String!) {\n    startBulkChange(token: $token, contractDigest: $contractDigest) { dispatch }\n  }\n"): typeof import('./graphql').StartBulkChangeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation PauseBulkChange($token: String!) {\n    pauseBulkChange(token: $token) { dispatch }\n  }\n"): typeof import('./graphql').PauseBulkChangeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation AbortBulkChange($token: String!) {\n    abortBulkChange(token: $token) { dispatch }\n  }\n"): typeof import('./graphql').AbortBulkChangeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PreviewBulkChangeResume($token: String!, $safety: BulkChangeSafetyInput) {\n    previewBulkChangeResume(token: $token, safety: $safety) {\n      withinContract thresholdStillExceeded contractDigest contract\n    }\n  }\n"): typeof import('./graphql').PreviewBulkChangeResumeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ResumeBulkChange($token: String!, $safety: BulkChangeSafetyInput, $contractDigest: String!) {\n    resumeBulkChange(token: $token, safety: $safety, contractDigest: $contractDigest) { dispatch }\n  }\n"): typeof import('./graphql').ResumeBulkChangeDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PreviewBulkChangeReversal($request: BulkChangeReversalRequest!) {\n    previewBulkChangeReversal(request: $request) {\n      reversibleCount changedSinceCount redactedCount alreadyReversedCount notPostedCount planDigest\n    }\n  }\n"): typeof import('./graphql').PreviewBulkChangeReversalDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ReverseBulkChange($request: BulkChangeReversalRequest!) {\n    reverseBulkChange(request: $request) { token planDigest }\n  }\n"): typeof import('./graphql').ReverseBulkChangeDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
