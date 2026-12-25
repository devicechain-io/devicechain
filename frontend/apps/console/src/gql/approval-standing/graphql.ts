/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
export type ApprovalStandingQueryVariables = Exact<{ [key: string]: never; }>;


export type ApprovalStandingQuery = { agentApprovalAccess: { instanceEnabled: boolean, canApprove: boolean, canApproveCommands: boolean, mayConfirmOwn: boolean } };

export type ApprovalStandingAlarmsOnlyQueryVariables = Exact<{ [key: string]: never; }>;


export type ApprovalStandingAlarmsOnlyQuery = { agentApprovalAccess: { instanceEnabled: boolean, canApprove: boolean } };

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

export const ApprovalStandingDocument = new TypedDocumentString(`
    query ApprovalStanding {
  agentApprovalAccess {
    instanceEnabled
    canApprove
    canApproveCommands
    mayConfirmOwn
  }
}
    `) as unknown as TypedDocumentString<ApprovalStandingQuery, ApprovalStandingQueryVariables>;
export const ApprovalStandingAlarmsOnlyDocument = new TypedDocumentString(`
    query ApprovalStandingAlarmsOnly {
  agentApprovalAccess {
    instanceEnabled
    canApprove
  }
}
    `) as unknown as TypedDocumentString<ApprovalStandingAlarmsOnlyQuery, ApprovalStandingAlarmsOnlyQueryVariables>;