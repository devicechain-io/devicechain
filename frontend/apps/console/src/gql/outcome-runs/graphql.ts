/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
export type ProfileOutcomeQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type ProfileOutcomeQuery = { deviceProfilesByToken: Array<{ token: string, outcome: string | null, configurationDeclaration: Array<{ key: string, valueType: string }>, activeProfileVersion: { version: number, outcome: string | null } | null }> };

export type SetDeviceProfileOutcomeMutationVariables = Exact<{
  token: string;
  declaration: string;
}>;


export type SetDeviceProfileOutcomeMutation = { setDeviceProfileOutcome: { outcome: string | null } };

export type ClearDeviceProfileOutcomeMutationVariables = Exact<{
  token: string;
}>;


export type ClearDeviceProfileOutcomeMutation = { clearDeviceProfileOutcome: { outcome: string | null } };

export type OutcomeDeviceQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type OutcomeDeviceQuery = { devicesByToken: Array<{ token: string, deviceType: { profile: { token: string, name: string | null, activeProfileVersion: { version: number, outcome: string | null } | null } | null } }> };

export type OutcomeGroupMembersQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type OutcomeGroupMembersQuery = { entityGroupsByToken: Array<{ token: string, members: { results: Array<{ token: string }> } }> };

export type OutcomeExecutionsQueryVariables = Exact<{
  token?: string | null | undefined;
  after?: string | null | undefined;
  first: number;
}>;


export type OutcomeExecutionsQuery = { outcomeExecutions: { nextCursor: string | null, rows: Array<{ token: string, version: number, reviewDigest: string, termsDigest: string, spec: string, state: string, expiresAt: string, startedBy: string | null, startedAt: string | null, confirmedUntil: string | null, stoppedAt: string | null, stopCode: string | null, lastBulkChange: string | null, pendingDelivery: boolean }> } };

export type OutcomeStopTargetsQueryVariables = Exact<{
  after?: string | null | undefined;
  first: number;
}>;


export type OutcomeStopTargetsQuery = { outcomeStopTargets: { nextCursor: string | null, rows: Array<{ token: string, version: number, reviewDigest: string }> } };

export type StartOutcomeExecutionMutationVariables = Exact<{
  reviewDigest: string;
  termsDigest: string;
}>;


export type StartOutcomeExecutionMutation = { startOutcomeExecution: string };

export type StopOutcomeExecutionMutationVariables = Exact<{
  reviewDigest: string;
}>;


export type StopOutcomeExecutionMutation = { stopOutcomeExecution: boolean };

export type OutcomeExecutionPolicyQueryVariables = Exact<{ [key: string]: never; }>;


export type OutcomeExecutionPolicyQuery = { intentExecutionPolicy: { available: boolean, enabled: boolean } };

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

export const ProfileOutcomeDocument = new TypedDocumentString(`
    query ProfileOutcome($tokens: [String!]!) {
  deviceProfilesByToken(tokens: $tokens) {
    token
    outcome
    configurationDeclaration {
      key
      valueType
    }
    activeProfileVersion {
      version
      outcome
    }
  }
}
    `) as unknown as TypedDocumentString<ProfileOutcomeQuery, ProfileOutcomeQueryVariables>;
export const SetDeviceProfileOutcomeDocument = new TypedDocumentString(`
    mutation SetDeviceProfileOutcome($token: String!, $declaration: String!) {
  setDeviceProfileOutcome(token: $token, declaration: $declaration) {
    outcome
  }
}
    `) as unknown as TypedDocumentString<SetDeviceProfileOutcomeMutation, SetDeviceProfileOutcomeMutationVariables>;
export const ClearDeviceProfileOutcomeDocument = new TypedDocumentString(`
    mutation ClearDeviceProfileOutcome($token: String!) {
  clearDeviceProfileOutcome(token: $token) {
    outcome
  }
}
    `) as unknown as TypedDocumentString<ClearDeviceProfileOutcomeMutation, ClearDeviceProfileOutcomeMutationVariables>;
export const OutcomeDeviceDocument = new TypedDocumentString(`
    query OutcomeDevice($tokens: [String!]!) {
  devicesByToken(tokens: $tokens) {
    token
    deviceType {
      profile {
        token
        name
        activeProfileVersion {
          version
          outcome
        }
      }
    }
  }
}
    `) as unknown as TypedDocumentString<OutcomeDeviceQuery, OutcomeDeviceQueryVariables>;
export const OutcomeGroupMembersDocument = new TypedDocumentString(`
    query OutcomeGroupMembers($tokens: [String!]!) {
  entityGroupsByToken(tokens: $tokens) {
    token
    members(pagination: { pageNumber: 1, pageSize: 2 }) {
      results {
        token
      }
    }
  }
}
    `) as unknown as TypedDocumentString<OutcomeGroupMembersQuery, OutcomeGroupMembersQueryVariables>;
export const OutcomeExecutionsDocument = new TypedDocumentString(`
    query OutcomeExecutions($token: String, $after: String, $first: Int!) {
  outcomeExecutions(token: $token, after: $after, first: $first) {
    rows {
      token
      version
      reviewDigest
      termsDigest
      spec
      state
      expiresAt
      startedBy
      startedAt
      confirmedUntil
      stoppedAt
      stopCode
      lastBulkChange
      pendingDelivery
    }
    nextCursor
  }
}
    `) as unknown as TypedDocumentString<OutcomeExecutionsQuery, OutcomeExecutionsQueryVariables>;
export const OutcomeStopTargetsDocument = new TypedDocumentString(`
    query OutcomeStopTargets($after: String, $first: Int!) {
  outcomeStopTargets(after: $after, first: $first) {
    rows {
      token
      version
      reviewDigest
    }
    nextCursor
  }
}
    `) as unknown as TypedDocumentString<OutcomeStopTargetsQuery, OutcomeStopTargetsQueryVariables>;
export const StartOutcomeExecutionDocument = new TypedDocumentString(`
    mutation StartOutcomeExecution($reviewDigest: String!, $termsDigest: String!) {
  startOutcomeExecution(reviewDigest: $reviewDigest, termsDigest: $termsDigest)
}
    `) as unknown as TypedDocumentString<StartOutcomeExecutionMutation, StartOutcomeExecutionMutationVariables>;
export const StopOutcomeExecutionDocument = new TypedDocumentString(`
    mutation StopOutcomeExecution($reviewDigest: String!) {
  stopOutcomeExecution(reviewDigest: $reviewDigest)
}
    `) as unknown as TypedDocumentString<StopOutcomeExecutionMutation, StopOutcomeExecutionMutationVariables>;
export const OutcomeExecutionPolicyDocument = new TypedDocumentString(`
    query OutcomeExecutionPolicy {
  intentExecutionPolicy {
    available
    enabled
  }
}
    `) as unknown as TypedDocumentString<OutcomeExecutionPolicyQuery, OutcomeExecutionPolicyQueryVariables>;