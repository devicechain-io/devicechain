/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** (Preview: may change in a minor release.) The kind of destination pinned by a member. */
export type FavouriteKind =
  /** (Preview: may change in a minor release.) A dashboard record. */
  | 'DASHBOARD'
  /** (Preview: may change in a minor release.) A device record. */
  | 'DEVICE'
  /** (Preview: may change in a minor release.) A Console navigation destination. */
  | 'PAGE';

/** (Preview: may change in a minor release.) A canonical destination in the current tenant. */
export type FavouriteTarget = {
  /** (Preview: may change in a minor release.) A page key of up to 64 ASCII letters, digits, underscores or hyphens starting with a letter, or a positive decimal record ID without leading zeros. */
  key: string;
  /** (Preview: may change in a minor release.) The category that determines how to interpret the key. */
  kind: FavouriteKind;
};

export type MyFavouritesQueryVariables = Exact<{ [key: string]: never; }>;


export type MyFavouritesQuery = { myFavourites: Array<{ kind: FavouriteKind, key: string }> };

export type SetFavouriteMutationVariables = Exact<{
  target: FavouriteTarget;
  pinned: boolean;
}>;


export type SetFavouriteMutation = { setFavourite: Array<{ kind: FavouriteKind, key: string }> };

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

export const MyFavouritesDocument = new TypedDocumentString(`
    query MyFavourites {
  myFavourites {
    kind
    key
  }
}
    `) as unknown as TypedDocumentString<MyFavouritesQuery, MyFavouritesQueryVariables>;
export const SetFavouriteDocument = new TypedDocumentString(`
    mutation SetFavourite($target: FavouriteTarget!, $pinned: Boolean!) {
  setFavourite(target: $target, pinned: $pinned) {
    kind
    key
  }
}
    `) as unknown as TypedDocumentString<SetFavouriteMutation, SetFavouriteMutationVariables>;