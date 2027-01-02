/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** Preview: may change in a minor release. Choose one action. */
export type AlarmOwnerTarget = {
  /** Preview: may change in a minor release. Hand off to this membership reference. Requires member:read. */
  member?: string | null | undefined;
  /** Preview: may change in a minor release. True removes the current owner. */
  release?: boolean | null | undefined;
  /** Preview: may change in a minor release. True takes a vacant alarm. */
  self?: boolean | null | undefined;
};

export type AlarmAssignmentsQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type AlarmAssignmentsQuery = { alarmsByToken: Array<{ token: string, raisedTime: string | null, assignment: { cycleId: string, revision: string, owner: string | null, ownerName: string | null, mine: boolean | null, state: string, availability: string } | null }> };

export type SetAlarmOwnerMutationVariables = Exact<{
  token: string;
  cycleId: string;
  expectedRevision: string;
  target: AlarmOwnerTarget;
}>;


export type SetAlarmOwnerMutation = { setAlarmOwner: { token: string } };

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

export const AlarmAssignmentsDocument = new TypedDocumentString(`
    query AlarmAssignments($tokens: [String!]!) {
  alarmsByToken(tokens: $tokens) {
    token
    raisedTime
    assignment {
      cycleId
      revision
      owner
      ownerName
      mine
      state
      availability
    }
  }
}
    `) as unknown as TypedDocumentString<AlarmAssignmentsQuery, AlarmAssignmentsQueryVariables>;
export const SetAlarmOwnerDocument = new TypedDocumentString(`
    mutation SetAlarmOwner($token: String!, $cycleId: String!, $expectedRevision: String!, $target: AlarmOwnerTarget!) {
  setAlarmOwner(
    token: $token
    cycleId: $cycleId
    expectedRevision: $expectedRevision
    target: $target
  ) {
    token
  }
}
    `) as unknown as TypedDocumentString<SetAlarmOwnerMutation, SetAlarmOwnerMutationVariables>;