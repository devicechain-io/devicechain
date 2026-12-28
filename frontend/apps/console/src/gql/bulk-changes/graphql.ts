/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** Preview. Send one command to every listed device. A command that was sent cannot be reversed. */
export type BulkChangeCommandsSendInput = {
  /** Preview. The command's key in each device's published profile. */
  command: string;
  /** Preview. The command's parameters as a JSON object, the same for every device. */
  payload?: string | null | undefined;
};

/** The change a config.set operation makes: one declared SHARED configuration key, set or unset. */
export type BulkChangeConfigSetInput = {
  /** The configuration key. */
  key: string;
  /** Remove the key instead of setting it. */
  unset?: boolean | null | undefined;
  /** The value, as text. Omit when unsetting. */
  value?: string | null | undefined;
  /** STRING, LONG, DOUBLE, BOOLEAN or JSON. Omit when unsetting. */
  valueType?: string | null | undefined;
};

/** A request to plan or create a bulk change. */
export type BulkChangeCreateRequest = {
  /** Preview. Sole intent for commands.send. Requires command:write. A command waits for its device until the change's settle deadline. */
  commandsSend?: BulkChangeCommandsSendInput | null | undefined;
  /** The change, for kind config.set. */
  configSet?: BulkChangeConfigSetInput | null | undefined;
  /** Tokens of the devices to change, at most 10000. A token that names no device in this tenant becomes a refused line. */
  deviceTokens: Array<string>;
  /** Preview. The intent for kind devices.setEnabled. */
  devicesSetEnabled?: BulkChangeDevicesSetEnabledInput | null | undefined;
  /** Preview. The intent for kind facets.set. */
  facetsSet?: BulkChangeFacetsSetInput | null | undefined;
  /** Preview. The intent for kind groups.membership. Disabled by default. Check bulkChangeReadiness before use. */
  groupsMembership?: BulkChangeGroupsMembershipInput | null | undefined;
  /** The kind of operation. config.set is covered by the compatibility policy; facets.set, devices.setEnabled, groups.membership and commands.send are Preview and may change in a minor release. */
  kind: string;
  /** Name shown to people. */
  name: string;
  /** Preview. Sole intent for ota.assign. Disabled. A reservation committed before an abort can still create an assignment after the abort. */
  otaAssign?: BulkChangeOtaAssignInput | null | undefined;
  /** The limits to run under. */
  safety?: BulkChangeCreateSafety | null | undefined;
  /** Preview. Ordered snapshot configuration changes, in place of configSet. */
  snapshotKeys?: Array<BulkChangeConfigSetInput> | null | undefined;
  /** Preview. Frozen target for createBulkChange only. Supply an empty deviceTokens list when using a snapshot. Requires snapshot activation. */
  snapshotToken?: string | null | undefined;
  /** Preview. Optional ordered waves for the snapshot. */
  snapshotWaves?: Array<BulkChangeSnapshotWaveInput> | null | undefined;
  /** Identifier for the operation, unique within the tenant. */
  token: string;
};

/** The limits an operation asks to run under. */
export type BulkChangeCreateSafety = {
  /** Ambiguous lines that pause the operation. Omit for no limit. */
  ambiguityThreshold?: number | null | undefined;
  /** Failed lines that pause the operation. Omit for no limit. */
  failureThreshold?: number | null | undefined;
  /** The most lines applied per second. Default 10; at most 50. */
  maxPostsPerSecond?: number | null | undefined;
  /** Seconds a device has to answer before its line becomes ambiguous. Default 86400. */
  settleDeadlineSeconds?: number | null | undefined;
};

/** Preview. Enable or disable the targeted devices. */
export type BulkChangeDevicesSetEnabledInput = {
  /** Preview. True to enable each device, false to disable it. */
  enabled: boolean;
};

/** Where an operation is in dispatching its lines. A paused or dispatched operation is a resting state, not a failure. */
export type BulkChangeDispatch =
  /** Stopped for good: lines not yet applied were cancelled. */
  | 'ABORTED'
  /** Every line has been applied or refused; evidence may still be outstanding. */
  | 'DISPATCHED'
  /** Reserved for a later release. */
  | 'DRAFT'
  /** No line is applied until it is resumed. */
  | 'PAUSED'
  /** The lines are being written. */
  | 'PLANNING'
  /** Planned and waiting for a person to start it. */
  | 'READY'
  /** Lines are being applied. */
  | 'RUNNING';

/** Whether the devices have yet answered for the lines that were applied. */
export type BulkChangeEvidence =
  /** Every applied line has a verdict. */
  | 'CLOSED'
  /** At least one applied line has no verdict, or is ambiguous. */
  | 'OPEN';

/** Whether the engine that applies the operation is making progress. */
export type BulkChangeExecutorState =
  /** Running and waiting on a hold reported in the last minute; holdCode names it. */
  | 'HELD'
  /** Not running, so there is nothing to apply. */
  | 'IDLE'
  /** Running with lines left to apply, no hold, and nothing applied for five minutes. */
  | 'STALLED'
  /** Running, but no replica has reported on it in the last minute. */
  | 'UNKNOWN'
  /** Running and making progress. */
  | 'WORKING';

/** Preview. Set one declared SHARED device facet. */
export type BulkChangeFacetsSetInput = {
  /** Preview. The declared device facet key. */
  key: string;
  /** Preview. The nonblank value as text, in the declaration's type. */
  value: string;
  /** Preview. The expected type of the facet declaration. */
  valueType: string;
};

/** Preview. Add devices to or remove them from one static device group. */
export type BulkChangeGroupsMembershipInput = {
  /** Preview. ADD or REMOVE. Devices already in the requested state are skipped. */
  action: string;
  /** Preview. Token of a static device group in this tenant that is not an access scope. */
  groupToken: string;
};

/** What happened to a line when it was applied. */
export type BulkChangeLinePosting =
  /** Not applied: the operation was aborted first. */
  | 'CANCELLED'
  /** Reserved for a later release. */
  | 'DISPATCHING'
  /** Not applied yet. */
  | 'PLANNED'
  /** Applied; the device's own answer decides the settlement. */
  | 'POSTED'
  /** Reserved for a later release. */
  | 'POSTING_UNKNOWN'
  /** Not applied: the line was refused, with a code. */
  | 'REFUSED'
  /** Not applied: the target no longer qualified. */
  | 'SKIPPED';

/** Criteria for listing one operation's lines. */
export type BulkChangeLineSearchCriteria = {
  /** Only lines after this ordinal. To read every line of a running operation, ask for page 1 after the last ordinal read until a page is empty: a page number skips lines when the driver or settlement moves lines out of the filter between pages. */
  afterOrdinal?: number | null | undefined;
  /** Only lines with this code. */
  code?: string | null | undefined;
  /** 1-based page number. */
  pageNumber: number;
  /** Rows per page. */
  pageSize: number;
  /** Only lines in this posting state, one of the BulkChangeLinePosting values. Any other value is refused. */
  posting?: string | null | undefined;
  /** Only lines with this settlement, one of the BulkChangeLineSettlement values. Any other value is refused. */
  settlement?: string | null | undefined;
};

/** The device's answer for an applied line. */
export type BulkChangeLineSettlement =
  /** No answer arrived in time; a person decides. */
  | 'AMBIGUOUS'
  /** The device reported it applied the value. */
  | 'CONFIRMED'
  /** The device reported it rejected the value. */
  | 'FAILED'
  /** A person resolved an ambiguous line as confirmed. */
  | 'RESOLVED_CONFIRMED'
  /** A person resolved an ambiguous line as failed. */
  | 'RESOLVED_FAILED'
  /** The server committed a facet, device enabled-state or static group membership change. */
  | 'SERVER_APPLIED'
  /** The device was given a newer configuration before it answered for this one. */
  | 'SUPERSEDED';

/** Preview. Assign one artifact to an ordered device list. Disabled in this release. */
export type BulkChangeOtaAssignInput = {
  /** Preview. Token of an available artifact in this tenant. */
  artifactToken: string;
  /** Preview. Require the first listed device to update successfully before the others can reserve. */
  canaryFirst?: boolean | null | undefined;
  /** Preview. Maximum concurrent assignments in this operation, from 1 to 1000. */
  maxInFlight: number;
};

/** A request to reverse a DISPATCHED or ABORTED bulk change: a new bulk change that puts back, line by line, the value each device held before. */
export type BulkChangeReversalRequest = {
  /** Name shown to people. */
  name: string;
  /** Positions of the original's lines to reverse, starting at 1. Omit to reverse every applied line. */
  ordinals?: Array<number> | null | undefined;
  /** Token of the bulk change to reverse. */
  original: string;
  /** Apply every selected line even where the value changed after the original was applied. Needs a second factor verified within five minutes. */
  overrideChanged?: boolean | null | undefined;
  /** Apply only these lines even where the value changed since. Needs a second factor verified within five minutes. */
  overrideOrdinals?: Array<number> | null | undefined;
  /** The limits to run under. */
  safety?: BulkChangeCreateSafety | null | undefined;
  /** Identifier for the reversal, unique within the tenant. Reversing again with the same token and the same request returns the first reversal. */
  token: string;
};

/** A change to the limits an operation runs under when it is resumed. Anything looser than the approved contract is refused. */
export type BulkChangeSafetyInput = {
  /** Ambiguous lines that pause the operation. At most the approved limit. */
  ambiguityThreshold?: number | null | undefined;
  /** Remove the ambiguity limit. Only where the contract has none. */
  clearAmbiguityThreshold?: boolean | null | undefined;
  /** Remove the failure limit. Only where the contract has none. */
  clearFailureThreshold?: boolean | null | undefined;
  /** Failed lines that pause the operation. At most the approved limit. */
  failureThreshold?: number | null | undefined;
  /** The most lines applied per second. At most the approved rate. */
  maxPostsPerSecond?: number | null | undefined;
};

/** Criteria for listing operations. */
export type BulkChangeSearchCriteria = {
  /** Only operations in this dispatch state, one of the BulkChangeDispatch values. Any other value is refused. */
  dispatch?: string | null | undefined;
  /** Only operations in this evidence state, one of the BulkChangeEvidence values. Any other value is refused. */
  evidence?: string | null | undefined;
  /** Only operations of this kind. */
  kind?: string | null | undefined;
  /** 1-based page number. */
  pageNumber: number;
  /** Rows per page. */
  pageSize: number;
};

/** Preview. A named subset of the frozen target selected by tokens or cumulative percentage. */
export type BulkChangeSnapshotWaveInput = {
  /** Preview. Explicit members from the snapshot. */
  deviceTokens?: Array<string> | null | undefined;
  /** Preview. Wave name. */
  name: string;
  /** Preview. Cumulative percentage of the remaining members. */
  percentage?: number | null | undefined;
};

export type BulkChangesQueryVariables = Exact<{
  criteria: BulkChangeSearchCriteria;
}>;


export type BulkChangesQuery = { bulkChanges: { results: Array<{ token: string, name: string, kind: string, dispatch: BulkChangeDispatch, evidence: BulkChangeEvidence, createdAt: string | null, targetCount: number }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type BulkChangeDetailFieldsFragment = { token: string, name: string, kind: string, dispatch: BulkChangeDispatch, evidence: BulkChangeEvidence, createdAt: string | null, expiresAt: string | null, initiator: string, targetKind: string, targetCount: number, executor: BulkChangeExecutorState, pauseReason: string | null, holdCode: string | null, holdSince: string | null, lastProgressAt: string | null, lastErrorCode: string | null, contractVersion: number, contractDigest: string, reversalOf: { token: string } | null, safety: { effectivePostsPerSecond: number, effectiveFailureThreshold: number | null, effectiveAmbiguityThreshold: number | null }, progress: { planned: number, posted: number, refused: number, skipped: number, cancelled: number, confirmed: number, serverApplied: number, failed: number, superseded: number, ambiguous: number, resolved: number, awaitingEvidence: number } };

export type BulkChangeQueryVariables = Exact<{
  token: string;
}>;


export type BulkChangeQuery = { bulkChange: { lastErrorAt: string | null, token: string, name: string, kind: string, dispatch: BulkChangeDispatch, evidence: BulkChangeEvidence, createdAt: string | null, expiresAt: string | null, initiator: string, targetKind: string, targetCount: number, executor: BulkChangeExecutorState, pauseReason: string | null, holdCode: string | null, holdSince: string | null, lastProgressAt: string | null, lastErrorCode: string | null, contractVersion: number, contractDigest: string, progress: { retrying: number, planned: number, posted: number, refused: number, skipped: number, cancelled: number, confirmed: number, serverApplied: number, failed: number, superseded: number, ambiguous: number, resolved: number, awaitingEvidence: number }, reversalOf: { token: string } | null, safety: { effectivePostsPerSecond: number, effectiveFailureThreshold: number | null, effectiveAmbiguityThreshold: number | null } } | null };

export type BulkChangeWithoutRetryDiagnosticsQueryVariables = Exact<{
  token: string;
}>;


export type BulkChangeWithoutRetryDiagnosticsQuery = { bulkChange: { token: string, name: string, kind: string, dispatch: BulkChangeDispatch, evidence: BulkChangeEvidence, createdAt: string | null, expiresAt: string | null, initiator: string, targetKind: string, targetCount: number, executor: BulkChangeExecutorState, pauseReason: string | null, holdCode: string | null, holdSince: string | null, lastProgressAt: string | null, lastErrorCode: string | null, contractVersion: number, contractDigest: string, reversalOf: { token: string } | null, safety: { effectivePostsPerSecond: number, effectiveFailureThreshold: number | null, effectiveAmbiguityThreshold: number | null }, progress: { planned: number, posted: number, refused: number, skipped: number, cancelled: number, confirmed: number, serverApplied: number, failed: number, superseded: number, ambiguous: number, resolved: number, awaitingEvidence: number } } | null };

export type BulkChangeContractQueryVariables = Exact<{
  token: string;
}>;


export type BulkChangeContractQuery = { bulkChange: { contractDigest: string, contract: string } | null };

export type BulkChangeLineFieldsFragment = { ordinal: number, targetToken: string | null, redacted: boolean, posting: BulkChangeLinePosting, settlement: BulkChangeLineSettlement | null, code: string | null, detail: string | null, lastErrorCode: string | null };

export type BulkChangeLinesQueryVariables = Exact<{
  token: string;
  criteria: BulkChangeLineSearchCriteria;
}>;


export type BulkChangeLinesQuery = { bulkChangeLines: { results: Array<{ lastErrorAt: string | null, ordinal: number, targetToken: string | null, redacted: boolean, posting: BulkChangeLinePosting, settlement: BulkChangeLineSettlement | null, code: string | null, detail: string | null, lastErrorCode: string | null }>, pagination: { pageEnd: number | null, totalRecords: number | null } } };

export type BulkChangeLinesWithoutErrorTimeQueryVariables = Exact<{
  token: string;
  criteria: BulkChangeLineSearchCriteria;
}>;


export type BulkChangeLinesWithoutErrorTimeQuery = { bulkChangeLines: { results: Array<{ ordinal: number, targetToken: string | null, redacted: boolean, posting: BulkChangeLinePosting, settlement: BulkChangeLineSettlement | null, code: string | null, detail: string | null, lastErrorCode: string | null }>, pagination: { pageEnd: number | null, totalRecords: number | null } } };

export type BulkChangeOtaLinesQueryVariables = Exact<{
  token: string;
  criteria: BulkChangeLineSearchCriteria;
}>;


export type BulkChangeOtaLinesQuery = { bulkChangeLines: { results: Array<{ lastErrorAt: string | null, otaAssignmentToken: string | null, otaAttemptToken: string | null, ordinal: number, targetToken: string | null, redacted: boolean, posting: BulkChangeLinePosting, settlement: BulkChangeLineSettlement | null, code: string | null, detail: string | null, lastErrorCode: string | null }>, pagination: { pageEnd: number | null, totalRecords: number | null } } };

export type BulkChangeCommandLinesQueryVariables = Exact<{
  token: string;
  criteria: BulkChangeLineSearchCriteria;
}>;


export type BulkChangeCommandLinesQuery = { bulkChangeLines: { results: Array<{ lastErrorAt: string | null, commandToken: string | null, ordinal: number, targetToken: string | null, redacted: boolean, posting: BulkChangeLinePosting, settlement: BulkChangeLineSettlement | null, code: string | null, detail: string | null, lastErrorCode: string | null }>, pagination: { pageEnd: number | null, totalRecords: number | null } } };

export type BulkChangeOtaReadinessQueryVariables = Exact<{ [key: string]: never; }>;


export type BulkChangeOtaReadinessQuery = { bulkChangeReadiness: { kindAvailability: Array<{ kind: string, requiredDriverProtocol: number, available: boolean }> } };

export type BulkChangePlanFieldsFragment = { admittedCount: number, refusedCount: number, planDigest: string, contractDigest: string, refusals: Array<{ ordinal: number, token: string, code: string }> };

export type PlanBulkChangeQueryVariables = Exact<{
  request: BulkChangeCreateRequest;
}>;


export type PlanBulkChangeQuery = { planBulkChange: { admittedCount: number, refusedCount: number, planDigest: string, contractDigest: string, refusals: Array<{ ordinal: number, token: string, code: string }> } };

export type PlanOtaBulkChangeQueryVariables = Exact<{
  request: BulkChangeCreateRequest;
}>;


export type PlanOtaBulkChangeQuery = { planBulkChange: { otaContract: string | null, admittedCount: number, refusedCount: number, planDigest: string, contractDigest: string, refusals: Array<{ ordinal: number, token: string, code: string }> } };

export type CreateBulkChangeMutationVariables = Exact<{
  request: BulkChangeCreateRequest;
}>;


export type CreateBulkChangeMutation = { createBulkChange: { token: string, planDigest: string, contractDigest: string } };

export type StartBulkChangeMutationVariables = Exact<{
  token: string;
  contractDigest: string;
}>;


export type StartBulkChangeMutation = { startBulkChange: { dispatch: BulkChangeDispatch } };

export type PauseBulkChangeMutationVariables = Exact<{
  token: string;
}>;


export type PauseBulkChangeMutation = { pauseBulkChange: { dispatch: BulkChangeDispatch } };

export type AbortBulkChangeMutationVariables = Exact<{
  token: string;
}>;


export type AbortBulkChangeMutation = { abortBulkChange: { dispatch: BulkChangeDispatch } };

export type PreviewBulkChangeResumeQueryVariables = Exact<{
  token: string;
  safety?: BulkChangeSafetyInput | null | undefined;
}>;


export type PreviewBulkChangeResumeQuery = { previewBulkChangeResume: { withinContract: boolean, thresholdStillExceeded: boolean, contractDigest: string, contract: string } };

export type ResumeBulkChangeMutationVariables = Exact<{
  token: string;
  safety?: BulkChangeSafetyInput | null | undefined;
  contractDigest: string;
}>;


export type ResumeBulkChangeMutation = { resumeBulkChange: { dispatch: BulkChangeDispatch } };

export type PreviewBulkChangeReversalQueryVariables = Exact<{
  request: BulkChangeReversalRequest;
}>;


export type PreviewBulkChangeReversalQuery = { previewBulkChangeReversal: { reversibleCount: number, changedSinceCount: number, redactedCount: number, alreadyReversedCount: number, notPostedCount: number, planDigest: string } };

export type ReverseBulkChangeMutationVariables = Exact<{
  request: BulkChangeReversalRequest;
}>;


export type ReverseBulkChangeMutation = { reverseBulkChange: { token: string, planDigest: string } };

export class TypedDocumentString<TResult, TVariables>
  extends String
  implements DocumentTypeDecoration<TResult, TVariables>
{
  __apiType?: NonNullable<DocumentTypeDecoration<TResult, TVariables>['__apiType']>;
  private value: string;
  public __meta__?: Record<string, any> | undefined;

  constructor(value: string, __meta__?: Record<string, any> | undefined) {
    super(value);
    this.value = value;
    this.__meta__ = __meta__;
  }

  override toString(): string & DocumentTypeDecoration<TResult, TVariables> {
    return this.value;
  }
}
export const BulkChangeDetailFieldsFragmentDoc = new TypedDocumentString(`
    fragment BulkChangeDetailFields on BulkChange {
  token
  name
  kind
  dispatch
  evidence
  createdAt
  expiresAt
  initiator
  targetKind
  targetCount
  executor
  pauseReason
  holdCode
  holdSince
  lastProgressAt
  lastErrorCode
  reversalOf {
    token
  }
  safety {
    effectivePostsPerSecond
    effectiveFailureThreshold
    effectiveAmbiguityThreshold
  }
  contractVersion
  contractDigest
  progress {
    planned
    posted
    refused
    skipped
    cancelled
    confirmed
    serverApplied
    failed
    superseded
    ambiguous
    resolved
    awaitingEvidence
  }
}
    `, {"fragmentName":"BulkChangeDetailFields"}) as unknown as TypedDocumentString<BulkChangeDetailFieldsFragment, unknown>;
export const BulkChangeLineFieldsFragmentDoc = new TypedDocumentString(`
    fragment BulkChangeLineFields on BulkChangeLine {
  ordinal
  targetToken
  redacted
  posting
  settlement
  code
  detail
  lastErrorCode
}
    `, {"fragmentName":"BulkChangeLineFields"}) as unknown as TypedDocumentString<BulkChangeLineFieldsFragment, unknown>;
export const BulkChangePlanFieldsFragmentDoc = new TypedDocumentString(`
    fragment BulkChangePlanFields on BulkChangePlan {
  admittedCount
  refusedCount
  refusals {
    ordinal
    token
    code
  }
  planDigest
  contractDigest
}
    `, {"fragmentName":"BulkChangePlanFields"}) as unknown as TypedDocumentString<BulkChangePlanFieldsFragment, unknown>;
export const BulkChangesDocument = new TypedDocumentString(`
    query BulkChanges($criteria: BulkChangeSearchCriteria!) {
  bulkChanges(criteria: $criteria) {
    results {
      token
      name
      kind
      dispatch
      evidence
      createdAt
      targetCount
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<BulkChangesQuery, BulkChangesQueryVariables>;
export const BulkChangeDocument = new TypedDocumentString(`
    query BulkChange($token: String!) {
  bulkChange(token: $token) {
    ...BulkChangeDetailFields
    lastErrorAt
    progress {
      retrying
    }
  }
}
    fragment BulkChangeDetailFields on BulkChange {
  token
  name
  kind
  dispatch
  evidence
  createdAt
  expiresAt
  initiator
  targetKind
  targetCount
  executor
  pauseReason
  holdCode
  holdSince
  lastProgressAt
  lastErrorCode
  reversalOf {
    token
  }
  safety {
    effectivePostsPerSecond
    effectiveFailureThreshold
    effectiveAmbiguityThreshold
  }
  contractVersion
  contractDigest
  progress {
    planned
    posted
    refused
    skipped
    cancelled
    confirmed
    serverApplied
    failed
    superseded
    ambiguous
    resolved
    awaitingEvidence
  }
}`) as unknown as TypedDocumentString<BulkChangeQuery, BulkChangeQueryVariables>;
export const BulkChangeWithoutRetryDiagnosticsDocument = new TypedDocumentString(`
    query BulkChangeWithoutRetryDiagnostics($token: String!) {
  bulkChange(token: $token) {
    ...BulkChangeDetailFields
  }
}
    fragment BulkChangeDetailFields on BulkChange {
  token
  name
  kind
  dispatch
  evidence
  createdAt
  expiresAt
  initiator
  targetKind
  targetCount
  executor
  pauseReason
  holdCode
  holdSince
  lastProgressAt
  lastErrorCode
  reversalOf {
    token
  }
  safety {
    effectivePostsPerSecond
    effectiveFailureThreshold
    effectiveAmbiguityThreshold
  }
  contractVersion
  contractDigest
  progress {
    planned
    posted
    refused
    skipped
    cancelled
    confirmed
    serverApplied
    failed
    superseded
    ambiguous
    resolved
    awaitingEvidence
  }
}`) as unknown as TypedDocumentString<BulkChangeWithoutRetryDiagnosticsQuery, BulkChangeWithoutRetryDiagnosticsQueryVariables>;
export const BulkChangeContractDocument = new TypedDocumentString(`
    query BulkChangeContract($token: String!) {
  bulkChange(token: $token) {
    contractDigest
    contract
  }
}
    `) as unknown as TypedDocumentString<BulkChangeContractQuery, BulkChangeContractQueryVariables>;
export const BulkChangeLinesDocument = new TypedDocumentString(`
    query BulkChangeLines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {
  bulkChangeLines(token: $token, criteria: $criteria) {
    results {
      ...BulkChangeLineFields
      lastErrorAt
    }
    pagination {
      pageEnd
      totalRecords
    }
  }
}
    fragment BulkChangeLineFields on BulkChangeLine {
  ordinal
  targetToken
  redacted
  posting
  settlement
  code
  detail
  lastErrorCode
}`) as unknown as TypedDocumentString<BulkChangeLinesQuery, BulkChangeLinesQueryVariables>;
export const BulkChangeLinesWithoutErrorTimeDocument = new TypedDocumentString(`
    query BulkChangeLinesWithoutErrorTime($token: String!, $criteria: BulkChangeLineSearchCriteria!) {
  bulkChangeLines(token: $token, criteria: $criteria) {
    results {
      ...BulkChangeLineFields
    }
    pagination {
      pageEnd
      totalRecords
    }
  }
}
    fragment BulkChangeLineFields on BulkChangeLine {
  ordinal
  targetToken
  redacted
  posting
  settlement
  code
  detail
  lastErrorCode
}`) as unknown as TypedDocumentString<BulkChangeLinesWithoutErrorTimeQuery, BulkChangeLinesWithoutErrorTimeQueryVariables>;
export const BulkChangeOtaLinesDocument = new TypedDocumentString(`
    query BulkChangeOTALines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {
  bulkChangeLines(token: $token, criteria: $criteria) {
    results {
      ...BulkChangeLineFields
      lastErrorAt
      otaAssignmentToken
      otaAttemptToken
    }
    pagination {
      pageEnd
      totalRecords
    }
  }
}
    fragment BulkChangeLineFields on BulkChangeLine {
  ordinal
  targetToken
  redacted
  posting
  settlement
  code
  detail
  lastErrorCode
}`) as unknown as TypedDocumentString<BulkChangeOtaLinesQuery, BulkChangeOtaLinesQueryVariables>;
export const BulkChangeCommandLinesDocument = new TypedDocumentString(`
    query BulkChangeCommandLines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {
  bulkChangeLines(token: $token, criteria: $criteria) {
    results {
      ...BulkChangeLineFields
      lastErrorAt
      commandToken
    }
    pagination {
      pageEnd
      totalRecords
    }
  }
}
    fragment BulkChangeLineFields on BulkChangeLine {
  ordinal
  targetToken
  redacted
  posting
  settlement
  code
  detail
  lastErrorCode
}`) as unknown as TypedDocumentString<BulkChangeCommandLinesQuery, BulkChangeCommandLinesQueryVariables>;
export const BulkChangeOtaReadinessDocument = new TypedDocumentString(`
    query BulkChangeOTAReadiness {
  bulkChangeReadiness {
    kindAvailability {
      kind
      requiredDriverProtocol
      available
    }
  }
}
    `) as unknown as TypedDocumentString<BulkChangeOtaReadinessQuery, BulkChangeOtaReadinessQueryVariables>;
export const PlanBulkChangeDocument = new TypedDocumentString(`
    query PlanBulkChange($request: BulkChangeCreateRequest!) {
  planBulkChange(request: $request) {
    ...BulkChangePlanFields
  }
}
    fragment BulkChangePlanFields on BulkChangePlan {
  admittedCount
  refusedCount
  refusals {
    ordinal
    token
    code
  }
  planDigest
  contractDigest
}`) as unknown as TypedDocumentString<PlanBulkChangeQuery, PlanBulkChangeQueryVariables>;
export const PlanOtaBulkChangeDocument = new TypedDocumentString(`
    query PlanOTABulkChange($request: BulkChangeCreateRequest!) {
  planBulkChange(request: $request) {
    ...BulkChangePlanFields
    otaContract
  }
}
    fragment BulkChangePlanFields on BulkChangePlan {
  admittedCount
  refusedCount
  refusals {
    ordinal
    token
    code
  }
  planDigest
  contractDigest
}`) as unknown as TypedDocumentString<PlanOtaBulkChangeQuery, PlanOtaBulkChangeQueryVariables>;
export const CreateBulkChangeDocument = new TypedDocumentString(`
    mutation CreateBulkChange($request: BulkChangeCreateRequest!) {
  createBulkChange(request: $request) {
    token
    planDigest
    contractDigest
  }
}
    `) as unknown as TypedDocumentString<CreateBulkChangeMutation, CreateBulkChangeMutationVariables>;
export const StartBulkChangeDocument = new TypedDocumentString(`
    mutation StartBulkChange($token: String!, $contractDigest: String!) {
  startBulkChange(token: $token, contractDigest: $contractDigest) {
    dispatch
  }
}
    `) as unknown as TypedDocumentString<StartBulkChangeMutation, StartBulkChangeMutationVariables>;
export const PauseBulkChangeDocument = new TypedDocumentString(`
    mutation PauseBulkChange($token: String!) {
  pauseBulkChange(token: $token) {
    dispatch
  }
}
    `) as unknown as TypedDocumentString<PauseBulkChangeMutation, PauseBulkChangeMutationVariables>;
export const AbortBulkChangeDocument = new TypedDocumentString(`
    mutation AbortBulkChange($token: String!) {
  abortBulkChange(token: $token) {
    dispatch
  }
}
    `) as unknown as TypedDocumentString<AbortBulkChangeMutation, AbortBulkChangeMutationVariables>;
export const PreviewBulkChangeResumeDocument = new TypedDocumentString(`
    query PreviewBulkChangeResume($token: String!, $safety: BulkChangeSafetyInput) {
  previewBulkChangeResume(token: $token, safety: $safety) {
    withinContract
    thresholdStillExceeded
    contractDigest
    contract
  }
}
    `) as unknown as TypedDocumentString<PreviewBulkChangeResumeQuery, PreviewBulkChangeResumeQueryVariables>;
export const ResumeBulkChangeDocument = new TypedDocumentString(`
    mutation ResumeBulkChange($token: String!, $safety: BulkChangeSafetyInput, $contractDigest: String!) {
  resumeBulkChange(
    token: $token
    safety: $safety
    contractDigest: $contractDigest
  ) {
    dispatch
  }
}
    `) as unknown as TypedDocumentString<ResumeBulkChangeMutation, ResumeBulkChangeMutationVariables>;
export const PreviewBulkChangeReversalDocument = new TypedDocumentString(`
    query PreviewBulkChangeReversal($request: BulkChangeReversalRequest!) {
  previewBulkChangeReversal(request: $request) {
    reversibleCount
    changedSinceCount
    redactedCount
    alreadyReversedCount
    notPostedCount
    planDigest
  }
}
    `) as unknown as TypedDocumentString<PreviewBulkChangeReversalQuery, PreviewBulkChangeReversalQueryVariables>;
export const ReverseBulkChangeDocument = new TypedDocumentString(`
    mutation ReverseBulkChange($request: BulkChangeReversalRequest!) {
  reverseBulkChange(request: $request) {
    token
    planDigest
  }
}
    `) as unknown as TypedDocumentString<ReverseBulkChangeMutation, ReverseBulkChangeMutationVariables>;