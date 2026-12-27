/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** (Preview: may change in a minor release.) The kind of action an agent proposal asks for. */
export type AgentProposalKind =
  /** (Preview: may change in a minor release.) Create one intent and publish it. A published intent only observes. */
  | 'INTENT_PUBLISH';

/** (Preview: may change in a minor release.) Filters for listing agent proposals. */
export type AgentProposalSearchCriteria = {
  /** (Preview: may change in a minor release.) Only proposals of this kind. */
  kind?: AgentProposalKind | null | undefined;
  /** (Preview: may change in a minor release.) The page to return, starting at 1. */
  pageNumber: number;
  /** (Preview: may change in a minor release.) How many proposals a page holds. */
  pageSize: number;
  /** (Preview: may change in a minor release.) Only proposals in this state. */
  state?: AgentProposalState | null | undefined;
};

/** (Preview: may change in a minor release.) Where an agent proposal is in its life. */
export type AgentProposalState =
  /** (Preview: may change in a minor release.) Withdrawn by the agent that proposed it. */
  | 'CANCELLED'
  /** (Preview: may change in a minor release.) Approved and carried out. */
  | 'EXECUTED'
  /** (Preview: may change in a minor release.) Nobody approved it before it expired. */
  | 'EXPIRED'
  /** (Preview: may change in a minor release.) Ended by an agent-actions switch being turned off. */
  | 'KILLED'
  /** (Preview: may change in a minor release.) Waiting for people to approve it. The only state that changes. */
  | 'PROPOSED'
  /** (Preview: may change in a minor release.) The tenant's agent policy, or a check made when a person approved it, refused it. The reasons say why. */
  | 'REFUSED'
  /** (Preview: may change in a minor release.) A person rejected it. */
  | 'REJECTED';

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

export type IntentAgentProposalsQueryVariables = Exact<{
  criteria: AgentProposalSearchCriteria;
}>;


export type IntentAgentProposalsQuery = { agentProposals: { results: Array<{ token: string, kind: AgentProposalKind, state: AgentProposalState, targets: Array<string>, digest: string, impact: string, targetCount: number, proposerPrincipal: string, proposerClient: string, clientAttested: boolean, rationale: string | null, policyVersion: number, requiredApprovals: number, reasons: Array<string>, createdAt: string, expiresAt: string, decidedAt: string | null, decidedBy: string | null, note: string | null, resultRef: string | null, approvals: Array<{ principal: string, approvedAt: string }> }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type IntentAgentProposalDetailQueryVariables = Exact<{
  token: string;
}>;


export type IntentAgentProposalDetailQuery = { agentProposal: { token: string, kind: AgentProposalKind, state: AgentProposalState, targets: Array<string>, digest: string, impact: string, targetCount: number, proposerPrincipal: string, proposerClient: string, clientAttested: boolean, rationale: string | null, policyVersion: number, requiredApprovals: number, reasons: Array<string>, createdAt: string, expiresAt: string, decidedAt: string | null, decidedBy: string | null, note: string | null, resultRef: string | null, payload: string, approvals: Array<{ principal: string, approvedAt: string }>, intent: { token: string, name: string, description: string | null, spec: string, specDigest: string } } };

export type ApproveIntentAgentProposalMutationVariables = Exact<{
  token: string;
  digest: string;
  approvalsSeen?: number | null | undefined;
  requiredSeen?: number | null | undefined;
}>;


export type ApproveIntentAgentProposalMutation = { approveAgentProposal: { token: string, state: AgentProposalState, reasons: Array<string> } };

export type RejectIntentAgentProposalMutationVariables = Exact<{
  token: string;
  note?: string | null | undefined;
}>;


export type RejectIntentAgentProposalMutation = { rejectAgentProposal: { token: string } };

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
export const IntentAgentProposalsDocument = new TypedDocumentString(`
    query IntentAgentProposals($criteria: AgentProposalSearchCriteria!) {
  agentProposals(criteria: $criteria) {
    results {
      token
      kind
      state
      targets
      digest
      impact
      targetCount
      proposerPrincipal
      proposerClient
      clientAttested
      rationale
      policyVersion
      requiredApprovals
      approvals {
        principal
        approvedAt
      }
      reasons
      createdAt
      expiresAt
      decidedAt
      decidedBy
      note
      resultRef
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<IntentAgentProposalsQuery, IntentAgentProposalsQueryVariables>;
export const IntentAgentProposalDetailDocument = new TypedDocumentString(`
    query IntentAgentProposalDetail($token: String!) {
  agentProposal(token: $token) {
    token
    kind
    state
    targets
    digest
    impact
    targetCount
    proposerPrincipal
    proposerClient
    clientAttested
    rationale
    policyVersion
    requiredApprovals
    approvals {
      principal
      approvedAt
    }
    reasons
    createdAt
    expiresAt
    decidedAt
    decidedBy
    note
    resultRef
    payload
    intent {
      token
      name
      description
      spec
      specDigest
    }
  }
}
    `) as unknown as TypedDocumentString<IntentAgentProposalDetailQuery, IntentAgentProposalDetailQueryVariables>;
export const ApproveIntentAgentProposalDocument = new TypedDocumentString(`
    mutation ApproveIntentAgentProposal($token: String!, $digest: String!, $approvalsSeen: Int, $requiredSeen: Int) {
  approveAgentProposal(
    token: $token
    digest: $digest
    approvalsSeen: $approvalsSeen
    requiredSeen: $requiredSeen
  ) {
    token
    state
    reasons
  }
}
    `) as unknown as TypedDocumentString<ApproveIntentAgentProposalMutation, ApproveIntentAgentProposalMutationVariables>;
export const RejectIntentAgentProposalDocument = new TypedDocumentString(`
    mutation RejectIntentAgentProposal($token: String!, $note: String) {
  rejectAgentProposal(token: $token, note: $note) {
    token
  }
}
    `) as unknown as TypedDocumentString<RejectIntentAgentProposalMutation, RejectIntentAgentProposalMutationVariables>;