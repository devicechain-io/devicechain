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

export type AutomationApprovalsWaitingQueryVariables = Exact<{ [key: string]: never; }>;


export type AutomationApprovalsWaitingQuery = { automationApprovalsWaiting: { limited: boolean, reviews: Array<{ token: string, profileToken: string, ruleToken: string | null, kind: AutomationReviewKind, outcome: AutomationReviewOutcome, createdBy: string, createdAt: string, approvals: number, requiredApprovals: number }>, policyChanges: Array<{ token: string, profileToken: string, proposedBy: string, proposedAt: string, effectiveAt: string | null }> } };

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