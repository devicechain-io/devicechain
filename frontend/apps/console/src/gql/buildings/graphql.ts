/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** Which page of results to return. */
export type PaginationInput = {
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

export type BuildingsQueryVariables = Exact<{
  criteria: PaginationInput;
}>;


export type BuildingsQuery = { buildings: { results: Array<{ token: string, name: string, updatedAt: string, publishedVersion: number | null, placementEpoch: string }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type BuildingByTokenQueryVariables = Exact<{
  tokens: Array<string> | string;
}>;


export type BuildingByTokenQuery = { buildingsByToken: Array<{ token: string, name: string, updatedAt: string, publishedVersion: number | null, placementEpoch: string }> };

export type PublishedBuildingQueryVariables = Exact<{
  token: string;
}>;


export type PublishedBuildingQuery = { publishedBuilding: { positionWithheld: boolean, building: { token: string, name: string, updatedAt: string, publishedVersion: number | null, placementEpoch: string }, floor: { key: string, name: string, picture: { token: string, widthPx: number, heightPx: number, originX: number, originY: number, metresPerPixel: number, turnDegrees: number } | null, rooms: Array<{ key: string, name: string, polygon: Array<{ x: number, y: number }>, devices: Array<{ token: string, name: string | null }> }> }, placements: Array<{ deviceToken: string, roomKey: string | null, point: { x: number, y: number, z: number } | null }> } | null };

export type BuildingDraftQueryVariables = Exact<{
  token: string;
}>;


export type BuildingDraftQuery = { buildingDraft: string | null };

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

export const BuildingsDocument = new TypedDocumentString(`
    query Buildings($criteria: PaginationInput!) {
  buildings(criteria: $criteria) {
    results {
      token
      name
      updatedAt
      publishedVersion
      placementEpoch
    }
    pagination {
      pageStart
      pageEnd
      totalRecords
    }
  }
}
    `) as unknown as TypedDocumentString<BuildingsQuery, BuildingsQueryVariables>;
export const BuildingByTokenDocument = new TypedDocumentString(`
    query BuildingByToken($tokens: [String!]!) {
  buildingsByToken(tokens: $tokens) {
    token
    name
    updatedAt
    publishedVersion
    placementEpoch
  }
}
    `) as unknown as TypedDocumentString<BuildingByTokenQuery, BuildingByTokenQueryVariables>;
export const PublishedBuildingDocument = new TypedDocumentString(`
    query PublishedBuilding($token: String!) {
  publishedBuilding(token: $token) {
    building {
      token
      name
      updatedAt
      publishedVersion
      placementEpoch
    }
    positionWithheld
    floor {
      key
      name
      picture {
        token
        widthPx
        heightPx
        originX
        originY
        metresPerPixel
        turnDegrees
      }
      rooms {
        key
        name
        polygon {
          x
          y
        }
        devices {
          token
          name
        }
      }
    }
    placements {
      deviceToken
      roomKey
      point {
        x
        y
        z
      }
    }
  }
}
    `) as unknown as TypedDocumentString<PublishedBuildingQuery, PublishedBuildingQueryVariables>;
export const BuildingDraftDocument = new TypedDocumentString(`
    query BuildingDraft($token: String!) {
  buildingDraft(token: $token)
}
    `) as unknown as TypedDocumentString<BuildingDraftQuery, BuildingDraftQueryVariables>;