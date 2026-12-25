/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
export type IntentApprovalsWaitingQueryVariables = Exact<{ [key: string]: never; }>;


export type IntentApprovalsWaitingQuery = { intentApprovalsWaiting: { limited: boolean, reviews: Array<{ token: string, cohortSize: number, requiredApprovals: number, approval: { digest: string, version: number, requestedBy: string, requestedAt: string, reviewBy: string, reviewers: Array<string> } }> } };

export type IntentReviewQueryVariables = Exact<{
  token: string;
  version: number;
  digest: string;
}>;


export type IntentReviewQuery = { intent: { token: string, name: string, description: string | null, owner: string }, intentVersions: { results: Array<{ version: number, spec: string, specDigest: string, publishedBy: string, createdAt: string }> }, previewIntentActivation: { digest: string, version: number, specDigest: string, cohortSize: number, requiredApprovals: number, maxDevicesPerWave: number, maxWavesPerHour: number, maxOpenWaves: number, shadowReport: { from: string, to: string, plansRecorded: number, wouldBeBulkChanges: number, wouldBeLines: number, refusals: Array<{ code: string, count: number }> }, approval: { digest: string, version: number, round: number, state: string, requestedBy: string, requestedAt: string, reviewBy: string, expiresAt: string | null, reviewers: Array<string> } | null } };

export type ApproveIntentActivationMutationVariables = Exact<{
  token: string;
  version: number;
  digest: string;
  round: number;
}>;


export type ApproveIntentActivationMutation = { approveIntentActivation: { state: string } };

export type RevokeIntentApprovalMutationVariables = Exact<{
  token: string;
  digest: string;
}>;


export type RevokeIntentApprovalMutation = { revokeIntentApproval: { state: string } };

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

export const IntentApprovalsWaitingDocument = new TypedDocumentString(`
    query IntentApprovalsWaiting {
  intentApprovalsWaiting {
    reviews {
      token
      cohortSize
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
    `) as unknown as TypedDocumentString<IntentApprovalsWaitingQuery, IntentApprovalsWaitingQueryVariables>;
export const IntentReviewDocument = new TypedDocumentString(`
    query IntentReview($token: String!, $version: Int!, $digest: String!) {
  intent(token: $token) {
    token
    name
    description
    owner
  }
  intentVersions(token: $token, criteria: { pageNumber: 1, pageSize: 100 }) {
    results {
      version
      spec
      specDigest
      publishedBy
      createdAt
    }
  }
  previewIntentActivation(
    token: $token
    version: $version
    approvalDigest: $digest
  ) {
    digest
    version
    specDigest
    cohortSize
    requiredApprovals
    maxDevicesPerWave
    maxWavesPerHour
    maxOpenWaves
    shadowReport {
      from
      to
      plansRecorded
      wouldBeBulkChanges
      wouldBeLines
      refusals {
        code
        count
      }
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
      reviewers
    }
  }
}
    `) as unknown as TypedDocumentString<IntentReviewQuery, IntentReviewQueryVariables>;
export const ApproveIntentActivationDocument = new TypedDocumentString(`
    mutation ApproveIntentActivation($token: String!, $version: Int!, $digest: String!, $round: Int!) {
  approveIntentActivation(
    token: $token
    version: $version
    approvalDigest: $digest
    round: $round
  ) {
    state
  }
}
    `) as unknown as TypedDocumentString<ApproveIntentActivationMutation, ApproveIntentActivationMutationVariables>;
export const RevokeIntentApprovalDocument = new TypedDocumentString(`
    mutation RevokeIntentApproval($token: String!, $digest: String!) {
  revokeIntentApproval(token: $token, approvalDigest: $digest) {
    state
  }
}
    `) as unknown as TypedDocumentString<RevokeIntentApprovalMutation, RevokeIntentApprovalMutationVariables>;