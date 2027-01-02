/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
export type AssistantStatusQueryVariables = Exact<{ [key: string]: never; }>;


export type AssistantStatusQuery = { assistantStatus: { instanceEnabled: boolean, tenantEnabled: boolean } };

export type SetAssistantEnabledMutationVariables = Exact<{
  enabled: boolean;
}>;


export type SetAssistantEnabledMutation = { setAssistantEnabled: { instanceEnabled: boolean, tenantEnabled: boolean } };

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

export const AssistantStatusDocument = new TypedDocumentString(`
    query AssistantStatus {
  assistantStatus {
    instanceEnabled
    tenantEnabled
  }
}
    `) as unknown as TypedDocumentString<AssistantStatusQuery, AssistantStatusQueryVariables>;
export const SetAssistantEnabledDocument = new TypedDocumentString(`
    mutation SetAssistantEnabled($enabled: Boolean!) {
  setAssistantEnabled(enabled: $enabled) {
    instanceEnabled
    tenantEnabled
  }
}
    `) as unknown as TypedDocumentString<SetAssistantEnabledMutation, SetAssistantEnabledMutationVariables>;