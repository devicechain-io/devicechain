/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
export type ProposeAssistantAlarmAckMutationVariables = Exact<{
  alarmToken: string;
  requestId: string;
  dryRun: boolean;
  expectedDigest?: string | null | undefined;
}>;


export type ProposeAssistantAlarmAckMutation = { proposeAssistantAlarmAck: { status: string, verdict: string, reasons: Array<string>, digest: string, requiredApprovals: number, expiresAt: string | null, proposalToken: string | null, proposalState: string | null, preview: { alarmToken: string, deviceToken: string | null, deviceName: string | null, raisedTime: string, severity: string } | null } };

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

export const ProposeAssistantAlarmAckDocument = new TypedDocumentString(`
    mutation ProposeAssistantAlarmAck($alarmToken: String!, $requestId: String!, $dryRun: Boolean!, $expectedDigest: String) {
  proposeAssistantAlarmAck(
    alarmToken: $alarmToken
    requestId: $requestId
    dryRun: $dryRun
    expectedDigest: $expectedDigest
  ) {
    status
    verdict
    reasons
    digest
    requiredApprovals
    expiresAt
    proposalToken
    proposalState
    preview {
      alarmToken
      deviceToken
      deviceName
      raisedTime
      severity
    }
  }
}
    `) as unknown as TypedDocumentString<ProposeAssistantAlarmAckMutation, ProposeAssistantAlarmAckMutationVariables>;