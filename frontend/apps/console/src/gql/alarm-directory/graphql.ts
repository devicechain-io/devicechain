/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
export type AlarmOwnerAccessQueryVariables = Exact<{ [key: string]: never; }>;


export type AlarmOwnerAccessQuery = { alarmOwnerSession: { canWrite: boolean, canReadMembers: boolean } };

export type AlarmOwnerCandidatesQueryVariables = Exact<{
  pageNumber: number;
  pageSize: number;
}>;


export type AlarmOwnerCandidatesQuery = { alarmOwnerCandidates: { hasMore: boolean, members: Array<{ reference: string, displayName: string | null, available: boolean }> } };

export type AlarmOwnerMembersQueryVariables = Exact<{
  references: Array<string> | string;
}>;


export type AlarmOwnerMembersQuery = { alarmOwnerMembers: Array<{ reference: string, displayName: string | null }> };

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

export const AlarmOwnerAccessDocument = new TypedDocumentString(`
    query AlarmOwnerAccess {
  alarmOwnerSession {
    canWrite
    canReadMembers
  }
}
    `) as unknown as TypedDocumentString<AlarmOwnerAccessQuery, AlarmOwnerAccessQueryVariables>;
export const AlarmOwnerCandidatesDocument = new TypedDocumentString(`
    query AlarmOwnerCandidates($pageNumber: Int!, $pageSize: Int!) {
  alarmOwnerCandidates(pageNumber: $pageNumber, pageSize: $pageSize) {
    members {
      reference
      displayName
      available
    }
    hasMore
  }
}
    `) as unknown as TypedDocumentString<AlarmOwnerCandidatesQuery, AlarmOwnerCandidatesQueryVariables>;
export const AlarmOwnerMembersDocument = new TypedDocumentString(`
    query AlarmOwnerMembers($references: [String!]!) {
  alarmOwnerMembers(references: $references) {
    reference
    displayName
  }
}
    `) as unknown as TypedDocumentString<AlarmOwnerMembersQuery, AlarmOwnerMembersQueryVariables>;