/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
export type FavouriteDevicesQueryVariables = Exact<{
  ids: Array<string | number> | string | number;
}>;


export type FavouriteDevicesQuery = { devicesById: Array<{ id: string, token: string, name: string | null }> };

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

export const FavouriteDevicesDocument = new TypedDocumentString(`
    query FavouriteDevices($ids: [ID!]!) {
  devicesById(ids: $ids) {
    id
    token
    name
  }
}
    `) as unknown as TypedDocumentString<FavouriteDevicesQuery, FavouriteDevicesQueryVariables>;