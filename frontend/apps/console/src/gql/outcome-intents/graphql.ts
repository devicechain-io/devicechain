/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
export type OutcomeIntentsQueryVariables = Exact<{
  token?: string | null | undefined;
  version?: number | null | undefined;
  reviewDigest?: string | null | undefined;
  after?: string | null | undefined;
  first: number;
}>;


export type OutcomeIntentsQuery = { outcomeIntents: { nextCursor: string | null, rows: Array<{ token: string, version: number, spec: string, specDigest: string, publisher: string, publishedAt: string, retired: boolean, evidenceDigest: string | null, trial: { since: string, firstAt: string | null, lastAt: string | null, coveredMinutes: number, longestGapMinutes: number, counts: boolean, fresh: boolean, ownerQualified: boolean | null, resetReason: string | null, refusal: string | null, decisionsDigest: string, baseline: string, requiredApprovals: number, actions: Array<{ code: string, count: number }>, reasons: Array<{ code: string, count: number }> } | null, approval: { digest: string, version: number, round: number, state: string, requestedBy: string, requestedAt: string, reviewBy: string, expiresAt: string | null, revokedAt: string | null, reviewers: Array<string> } | null, reviewedEvidence: { since: string, firstAt: string | null, lastAt: string | null, coveredMinutes: number, longestGapMinutes: number, counts: boolean, fresh: boolean, ownerQualified: boolean | null, resetReason: string | null, refusal: string | null, decisionsDigest: string, baseline: string, requiredApprovals: number, actions: Array<{ code: string, count: number }>, reasons: Array<{ code: string, count: number }> } | null }> } };

export type CheckOutcomeIntentQueryVariables = Exact<{
  token: string;
  spec: string;
}>;


export type CheckOutcomeIntentQuery = { checkOutcomeIntent: { canonicalSpec: string, specDigest: string, nextVersion: number, targetDigest: string, profileVersion: string, trialAllowed: boolean, actingAvailable: boolean, reasons: Array<string> } };

export type PublishOutcomeIntentMutationVariables = Exact<{
  token: string;
  spec: string;
  expectedVersion: number;
  targetDigest: string;
}>;


export type PublishOutcomeIntentMutation = { publishOutcomeIntent: { version: number } };

export type RetireOutcomeIntentMutationVariables = Exact<{
  token: string;
  version: number;
}>;


export type RetireOutcomeIntentMutation = { retireOutcomeIntent: boolean };

export type RequestOutcomeReviewMutationVariables = Exact<{
  token: string;
  version: number;
  digest: string;
}>;


export type RequestOutcomeReviewMutation = { requestIntentActivation: { digest: string, state: string } };

export type DeclineOutcomeReviewMutationVariables = Exact<{
  token: string;
  version: number;
  digest: string;
  round: number;
}>;


export type DeclineOutcomeReviewMutation = { declineOutcomeReview: { state: string } };

export type PrepareOutcomeExecutionMutationVariables = Exact<{
  token: string;
  version: number;
  digest: string;
}>;


export type PrepareOutcomeExecutionMutation = { prepareIntentExecution: { state: string, termsDigest: string } };

export type OutcomeReviewPolicyQueryVariables = Exact<{ [key: string]: never; }>;


export type OutcomeReviewPolicyQuery = { intentActuationPolicy: { enabled: boolean } };

export type OutcomeReviewsWaitingQueryVariables = Exact<{ [key: string]: never; }>;


export type OutcomeReviewsWaitingQuery = { intentApprovalsWaiting: { outcomes: { limited: boolean, reviews: Array<{ token: string, requiredApprovals: number, approval: { digest: string, version: number, requestedBy: string, requestedAt: string, reviewBy: string, reviewers: Array<string> } }> } | null } };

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

export const OutcomeIntentsDocument = new TypedDocumentString(`
    query OutcomeIntents($token: String, $version: Int, $reviewDigest: String, $after: String, $first: Int!) {
  outcomeIntents(
    token: $token
    version: $version
    reviewDigest: $reviewDigest
    after: $after
    first: $first
  ) {
    rows {
      token
      version
      spec
      specDigest
      publisher
      publishedAt
      retired
      evidenceDigest
      trial {
        since
        firstAt
        lastAt
        coveredMinutes
        longestGapMinutes
        counts
        fresh
        ownerQualified
        actions {
          code
          count
        }
        reasons {
          code
          count
        }
        resetReason
        refusal
        decisionsDigest
        baseline
        requiredApprovals
      }
      approval {
        digest
        version
        round
        state
        requestedBy
        requestedAt
        reviewBy
        expiresAt
        revokedAt
        reviewers
      }
      reviewedEvidence {
        since
        firstAt
        lastAt
        coveredMinutes
        longestGapMinutes
        counts
        fresh
        ownerQualified
        actions {
          code
          count
        }
        reasons {
          code
          count
        }
        resetReason
        refusal
        decisionsDigest
        baseline
        requiredApprovals
      }
    }
    nextCursor
  }
}
    `) as unknown as TypedDocumentString<OutcomeIntentsQuery, OutcomeIntentsQueryVariables>;
export const CheckOutcomeIntentDocument = new TypedDocumentString(`
    query CheckOutcomeIntent($token: String!, $spec: String!) {
  checkOutcomeIntent(token: $token, spec: $spec) {
    canonicalSpec
    specDigest
    nextVersion
    targetDigest
    profileVersion
    trialAllowed
    actingAvailable
    reasons
  }
}
    `) as unknown as TypedDocumentString<CheckOutcomeIntentQuery, CheckOutcomeIntentQueryVariables>;
export const PublishOutcomeIntentDocument = new TypedDocumentString(`
    mutation PublishOutcomeIntent($token: String!, $spec: String!, $expectedVersion: Int!, $targetDigest: String!) {
  publishOutcomeIntent(
    token: $token
    spec: $spec
    expectedVersion: $expectedVersion
    targetDigest: $targetDigest
  ) {
    version
  }
}
    `) as unknown as TypedDocumentString<PublishOutcomeIntentMutation, PublishOutcomeIntentMutationVariables>;
export const RetireOutcomeIntentDocument = new TypedDocumentString(`
    mutation RetireOutcomeIntent($token: String!, $version: Int!) {
  retireOutcomeIntent(token: $token, version: $version)
}
    `) as unknown as TypedDocumentString<RetireOutcomeIntentMutation, RetireOutcomeIntentMutationVariables>;
export const RequestOutcomeReviewDocument = new TypedDocumentString(`
    mutation RequestOutcomeReview($token: String!, $version: Int!, $digest: String!) {
  requestIntentActivation(
    token: $token
    version: $version
    evidenceDigest: $digest
    renew: false
  ) {
    digest
    state
  }
}
    `) as unknown as TypedDocumentString<RequestOutcomeReviewMutation, RequestOutcomeReviewMutationVariables>;
export const DeclineOutcomeReviewDocument = new TypedDocumentString(`
    mutation DeclineOutcomeReview($token: String!, $version: Int!, $digest: String!, $round: Int!) {
  declineOutcomeReview(
    token: $token
    version: $version
    approvalDigest: $digest
    round: $round
  ) {
    state
  }
}
    `) as unknown as TypedDocumentString<DeclineOutcomeReviewMutation, DeclineOutcomeReviewMutationVariables>;
export const PrepareOutcomeExecutionDocument = new TypedDocumentString(`
    mutation PrepareOutcomeExecution($token: String!, $version: Int!, $digest: String!) {
  prepareIntentExecution(
    token: $token
    version: $version
    approvalDigest: $digest
  ) {
    state
    termsDigest
  }
}
    `) as unknown as TypedDocumentString<PrepareOutcomeExecutionMutation, PrepareOutcomeExecutionMutationVariables>;
export const OutcomeReviewPolicyDocument = new TypedDocumentString(`
    query OutcomeReviewPolicy {
  intentActuationPolicy {
    enabled
  }
}
    `) as unknown as TypedDocumentString<OutcomeReviewPolicyQuery, OutcomeReviewPolicyQueryVariables>;
export const OutcomeReviewsWaitingDocument = new TypedDocumentString(`
    query OutcomeReviewsWaiting {
  intentApprovalsWaiting {
    outcomes {
      reviews {
        token
        requiredApprovals
        approval {
          digest
          version
          requestedBy
          requestedAt
          reviewBy
          reviewers
        }
      }
      limited
    }
  }
}
    `) as unknown as TypedDocumentString<OutcomeReviewsWaitingQuery, OutcomeReviewsWaitingQueryVariables>;