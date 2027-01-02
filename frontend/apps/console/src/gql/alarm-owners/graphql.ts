/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** Preview: may change in a minor release. Select one active-cycle owner condition. */
export type AlarmOwnerFilter = {
  /** Preview: may change in a minor release. Membership reference from user-management. Requires member:read. */
  member?: string | null | undefined;
  /** Preview: may change in a minor release. True selects your assignments. */
  mine?: boolean | null | undefined;
  /** Preview: may change in a minor release. True selects prepared cycles without an owner. */
  nobody?: boolean | null | undefined;
};

/** Preview: may change in a minor release. Choose one action. */
export type AlarmOwnerTarget = {
  /** Preview: may change in a minor release. Hand off to this membership reference. Requires member:read. */
  member?: string | null | undefined;
  /** Preview: may change in a minor release. True removes the current owner. */
  release?: boolean | null | undefined;
  /** Preview: may change in a minor release. True takes a vacant alarm. */
  self?: boolean | null | undefined;
};

export type AlarmAssignmentsQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type AlarmAssignmentsQuery = { alarmsByToken: Array<{ token: string, raisedTime: string | null, assignment: { cycleId: string, revision: string, owner: string | null, ownerName: string | null, mine: boolean | null, state: string, availability: string } | null }> };

export type SetAlarmOwnerMutationVariables = Exact<{
  token: string;
  cycleId: string;
  expectedRevision: string;
  target: AlarmOwnerTarget;
}>;


export type SetAlarmOwnerMutation = { setAlarmOwner: { token: string } };

export type AlarmsByOwnerQueryVariables = Exact<{
  pageNumber: number;
  pageSize: number;
  owner: AlarmOwnerFilter;
  state?: string | null | undefined;
  severity?: string | null | undefined;
  acknowledged?: boolean | null | undefined;
  raisedDuringSuppression?: boolean | null | undefined;
}>;


export type AlarmsByOwnerQuery = { alarms: { results: Array<{ id: string, token: string, originatorType: string, originatorId: string, originatorToken: string | null, alarmKey: string, metricKey: string, state: string, acknowledged: boolean, severity: string, raisedTime: string | null, clearedTime: string | null, acknowledgedTime: string | null, acknowledgedBy: string | null, lastValue: number | null }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type AlarmOwnerHistoryQueryVariables = Exact<{
  token: string;
  after?: string | null | undefined;
  first: number;
}>;


export type AlarmOwnerHistoryQuery = { alarmAssignmentHistory: { endCursor: string | null, hasMore: boolean, results: Array<{ cycleId: string, revision: string, changedAt: string, actor: string | null, previousOwner: string | null, newOwner: string | null }> } };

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

export const AlarmAssignmentsDocument = new TypedDocumentString(`
    query AlarmAssignments($tokens: [String!]!) {
  alarmsByToken(tokens: $tokens) {
    token
    raisedTime
    assignment {
      cycleId
      revision
      owner
      ownerName
      mine
      state
      availability
    }
  }
}
    `) as unknown as TypedDocumentString<AlarmAssignmentsQuery, AlarmAssignmentsQueryVariables>;
export const SetAlarmOwnerDocument = new TypedDocumentString(`
    mutation SetAlarmOwner($token: String!, $cycleId: String!, $expectedRevision: String!, $target: AlarmOwnerTarget!) {
  setAlarmOwner(
    token: $token
    cycleId: $cycleId
    expectedRevision: $expectedRevision
    target: $target
  ) {
    token
  }
}
    `) as unknown as TypedDocumentString<SetAlarmOwnerMutation, SetAlarmOwnerMutationVariables>;
export const AlarmsByOwnerDocument = new TypedDocumentString(`
    query AlarmsByOwner($pageNumber: Int!, $pageSize: Int!, $owner: AlarmOwnerFilter!, $state: String, $severity: String, $acknowledged: Boolean, $raisedDuringSuppression: Boolean) {
  alarms(
    criteria: {
      pageNumber: $pageNumber
      pageSize: $pageSize
      owner: $owner
      state: $state
      severity: $severity
      acknowledged: $acknowledged
      raisedDuringSuppression: $raisedDuringSuppression
    }
  ) {
    results {
      id
      token
      originatorType
      originatorId
      originatorToken
      alarmKey
      metricKey
      state
      acknowledged
      severity
      raisedTime
      clearedTime
      acknowledgedTime
      acknowledgedBy
      lastValue
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<AlarmsByOwnerQuery, AlarmsByOwnerQueryVariables>;
export const AlarmOwnerHistoryDocument = new TypedDocumentString(`
    query AlarmOwnerHistory($token: String!, $after: String, $first: Int!) {
  alarmAssignmentHistory(token: $token, after: $after, first: $first) {
    results {
      cycleId
      revision
      changedAt
      actor
      previousOwner
      newOwner
    }
    endCursor
    hasMore
  }
}
    `) as unknown as TypedDocumentString<AlarmOwnerHistoryQuery, AlarmOwnerHistoryQueryVariables>;