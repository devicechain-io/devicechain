/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** (Preview: may change in a minor release.) Automation review Kind vocabulary. */
export type AutomationReviewKind =
  /** (Preview: may change in a minor release.) No automation change. */
  | 'NO_AUTOMATION_CHANGE'
  /** (Preview: may change in a minor release.) Rule change. */
  | 'RULE_CHANGE'
  /** (Preview: may change in a minor release.) Unreviewable. */
  | 'UNREVIEWABLE';

/** (Preview: may change in a minor release.) Automation review Outcome vocabulary. */
export type AutomationReviewOutcome =
  /** (Preview: may change in a minor release.) Failed. */
  | 'FAILED'
  /** (Preview: may change in a minor release.) Inconclusive. */
  | 'INCONCLUSIVE'
  /** (Preview: may change in a minor release.) No automation change. */
  | 'NO_AUTOMATION_CHANGE'
  /** (Preview: may change in a minor release.) Passed. */
  | 'PASSED';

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

export type AutomationApprovalsWaitingQueryVariables = Exact<{ [key: string]: never; }>;


export type AutomationApprovalsWaitingQuery = { automationApprovalsWaiting: { limited: boolean, reviews: Array<{ token: string, profileToken: string, ruleToken: string | null, kind: AutomationReviewKind, outcome: AutomationReviewOutcome, createdBy: string, createdAt: string, approvals: number, requiredApprovals: number }>, policyChanges: Array<{ token: string, profileToken: string, proposedBy: string, proposedAt: string, effectiveAt: string | null }> } };

export type BulkChangesWaitingQueryVariables = Exact<{
  criteria: BulkChangeSearchCriteria;
}>;


export type BulkChangesWaitingQuery = { bulkChanges: { results: Array<{ token: string, name: string, kind: string, dispatch: BulkChangeDispatch, targetKind: string, targetCount: number, initiator: string, createdAt: string | null, expiresAt: string | null }>, pagination: { totalRecords: number | null } } };

export type BulkChangeWaitingQueryVariables = Exact<{
  token: string;
}>;


export type BulkChangeWaitingQuery = { bulkChange: { token: string, name: string, kind: string, dispatch: BulkChangeDispatch, targetKind: string, targetCount: number, initiator: string, createdAt: string | null, expiresAt: string | null } | null };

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

export const AutomationApprovalsWaitingDocument = new TypedDocumentString(`
    query AutomationApprovalsWaiting {
  automationApprovalsWaiting {
    reviews {
      token
      profileToken
      ruleToken
      kind
      outcome
      createdBy
      createdAt
      approvals
      requiredApprovals
    }
    policyChanges {
      token
      profileToken
      proposedBy
      proposedAt
      effectiveAt
    }
    limited
  }
}
    `) as unknown as TypedDocumentString<AutomationApprovalsWaitingQuery, AutomationApprovalsWaitingQueryVariables>;
export const BulkChangesWaitingDocument = new TypedDocumentString(`
    query BulkChangesWaiting($criteria: BulkChangeSearchCriteria!) {
  bulkChanges(criteria: $criteria) {
    results {
      token
      name
      kind
      dispatch
      targetKind
      targetCount
      initiator
      createdAt
      expiresAt
    }
    pagination {
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<BulkChangesWaitingQuery, BulkChangesWaitingQueryVariables>;
export const BulkChangeWaitingDocument = new TypedDocumentString(`
    query BulkChangeWaiting($token: String!) {
  bulkChange(token: $token) {
    token
    name
    kind
    dispatch
    targetKind
    targetCount
    initiator
    createdAt
    expiresAt
  }
}
    `) as unknown as TypedDocumentString<BulkChangeWaitingQuery, BulkChangeWaitingQueryVariables>;