/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** (Preview: may change in a minor release.) A kind of action an AI agent may ask for. */
export type AgentActionKind =
  /** (Preview: may change in a minor release.) Acknowledge an alarm. */
  | 'ALARM_ACK'
  /** (Preview: may change in a minor release.) Clear an alarm. */
  | 'ALARM_CLEAR'
  /** (Preview: may change in a minor release.) Add a note to a device, asset or alarm. */
  | 'ANNOTATION'
  /** (Preview: may change in a minor release.) Create and start one bulk change over a list of devices. */
  | 'BULK_CHANGE'
  /** (Preview: may change in a minor release.) Send a command to several devices. */
  | 'COMMAND_BATCH'
  /** (Preview: may change in a minor release.) Send a command to one device. */
  | 'COMMAND_SEND'
  /** (Preview: may change in a minor release.) Create one intent and publish it to observe only. */
  | 'INTENT_PUBLISH'
  /** (Preview: may change in a minor release.) Start a firmware update rollout. */
  | 'ROLLOUT_CREATE'
  /** (Preview: may change in a minor release.) Change detection rules. */
  | 'RULE_CHANGESET';

export type ApprovalStandingQueryVariables = Exact<{ [key: string]: never; }>;


export type ApprovalStandingQuery = { agentApprovalAccess: { instanceEnabled: boolean, canApprove: boolean, canApproveKinds: Array<AgentActionKind>, mayConfirmOwn: boolean } };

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
    canApproveKinds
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