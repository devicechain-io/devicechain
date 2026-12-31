/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** Preview. A new building with a complete draft. */
export type BuildingCreateRequest = {
  /** Plan JSON including the selected frame ID, token and revision. */
  document: string;
  /** Display name. */
  name: string;
  /** Unique building token. */
  token: string;
};

/** Preview. Page through publication history. */
export type BuildingVersionCriteria = {
  /** Maximum entries, capped at 1000. */
  limit?: number | null | undefined;
  /** Entries to skip, newest first. */
  offset?: number | null | undefined;
};

/** Preview. Point in local metres, rounded to millimetres. */
export type LocalPointInput = {
  /** Right. */
  x: number;
  /** Ahead. */
  y: number;
  /** Up. */
  z: number;
};

/** Which page of results to return. */
export type PaginationInput = {
  /** Page to return, starting at 1. Values below 1 are read as 1. */
  pageNumber: number;
  /** Results per page. Below 1 means the default of 100; above 1000 is capped at 1000. */
  pageSize: number;
};

/** Preview. Place a device on the live floor. */
export type PlaceDeviceRequest = {
  /** Building token. */
  building: string;
  /** Device to place. */
  deviceToken: string;
  /** Current placement revision. */
  expectedEpoch: string | number;
  /** Position in local metres. */
  point: LocalPointInput;
  /** Published room containing the point. */
  roomKey: string;
  /** Published version seen by the editor. */
  version: number;
};

/** Preview. Remove a current placement. */
export type UnplaceDeviceRequest = {
  /** Building token. */
  building: string;
  /** Device to remove. */
  deviceToken: string;
  /** Current placement revision. */
  expectedEpoch: string | number;
  /** Published version seen by the editor. */
  version: number;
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


export type PublishedBuildingQuery = { publishedBuilding: { positionWithheld: boolean, building: { token: string, name: string, updatedAt: string, publishedVersion: number | null, placementEpoch: string }, floors: Array<{ key: string, name: string, short: string, order: number, z: number, height: number, picture: { token: string, widthPx: number, heightPx: number, originX: number, originY: number, metresPerPixel: number, turnDegrees: number } | null, rooms: Array<{ key: string, name: string, polygon: Array<{ x: number, y: number }>, devices: Array<{ token: string, name: string | null }> }> }>, placements: Array<{ deviceToken: string, floorKey: string | null, roomKey: string | null, point: { x: number, y: number, z: number } | null }>, equipment: Array<{ key: string, label: string, kind: string, floorKey: string, roomKey: string, yawDegrees: number, base: { x: number, y: number, z: number } | null, size: { width: number, depth: number, height: number }, binding: { metricKey: string, onAt: number | null, staleAfterSeconds: number, min: number | null, max: number | null, device: { token: string } | null, thresholds: Array<{ value: number, level: string }> } }>, pipes: Array<{ key: string, label: string, floorKey: string, diameter: number, from: { equipmentKey: string, port: string }, to: { equipmentKey: string, port: string }, bends: Array<{ x: number, y: number, z: number }> | null, binding: { metricKey: string, onAt: number | null, staleAfterSeconds: number, min: number | null, max: number | null, device: { token: string } | null, thresholds: Array<{ value: number, level: string }> } }> } | null };

export type BuildingViewQueryVariables = Exact<{
  token: string;
}>;


export type BuildingViewQuery = { buildingView: { name: string, version: string, positionWithheld: boolean, floors: Array<{ number: number, rooms: Array<{ key: string, areaToken: string | null, outline: Array<{ x: number, y: number }>, devices: Array<{ token: string, position: { x: number, y: number, z: number } | null }> }> }> } | null };

export type BuildingDraftQueryVariables = Exact<{
  token: string;
}>;


export type BuildingDraftQuery = { buildingDraft: { document: string, updatedAt: string, severalFloors: boolean, equipmentWrites: boolean } | null };

export type BuildingVersionsQueryVariables = Exact<{
  token: string;
  criteria?: BuildingVersionCriteria | null | undefined;
}>;


export type BuildingVersionsQuery = { buildingVersions: Array<{ version: number, publishedAt: string, publishedBy: string }> };

export type CreateBuildingMutationVariables = Exact<{
  request: BuildingCreateRequest;
}>;


export type CreateBuildingMutation = { createBuilding: { token: string, name: string, updatedAt: string, publishedVersion: number | null, placementEpoch: string } };

export type SaveBuildingDraftMutationVariables = Exact<{
  token: string;
  expectedUpdatedAt: string;
  document: string;
}>;


export type SaveBuildingDraftMutation = { saveBuildingDraft: { token: string, name: string, updatedAt: string, publishedVersion: number | null, placementEpoch: string } };

export type PublishBuildingMutationVariables = Exact<{
  token: string;
  expectedUpdatedAt: string;
  expectedEpoch: string | number;
}>;


export type PublishBuildingMutation = { publishBuilding: { version: number } };

export type RollbackBuildingMutationVariables = Exact<{
  token: string;
  version: number;
  expectedUpdatedAt: string;
}>;


export type RollbackBuildingMutation = { rollbackBuilding: { updatedAt: string } };

export type RefreshBuildingFrameMutationVariables = Exact<{
  token: string;
  expectedUpdatedAt: string;
}>;


export type RefreshBuildingFrameMutation = { refreshBuildingFrame: { updatedAt: string } };

export type DeleteBuildingMutationVariables = Exact<{
  token: string;
  expectedUpdatedAt: string;
}>;


export type DeleteBuildingMutation = { deleteBuilding: boolean };

export type PlaceDeviceMutationVariables = Exact<{
  request: PlaceDeviceRequest;
}>;


export type PlaceDeviceMutation = { placeDevice: string };

export type UnplaceDeviceMutationVariables = Exact<{
  request: UnplaceDeviceRequest;
}>;


export type UnplaceDeviceMutation = { unplaceDevice: string };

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
    floors {
      key
      name
      short
      order
      z
      height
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
      floorKey
      roomKey
      point {
        x
        y
        z
      }
    }
    equipment {
      key
      label
      kind
      floorKey
      roomKey
      base {
        x
        y
        z
      }
      yawDegrees
      size {
        width
        depth
        height
      }
      binding {
        device {
          token
        }
        metricKey
        onAt
        thresholds {
          value
          level
        }
        staleAfterSeconds
        min
        max
      }
    }
    pipes {
      key
      label
      floorKey
      diameter
      from {
        equipmentKey
        port
      }
      to {
        equipmentKey
        port
      }
      bends {
        x
        y
        z
      }
      binding {
        device {
          token
        }
        metricKey
        onAt
        thresholds {
          value
          level
        }
        staleAfterSeconds
        min
        max
      }
    }
  }
}
    `) as unknown as TypedDocumentString<PublishedBuildingQuery, PublishedBuildingQueryVariables>;
export const BuildingViewDocument = new TypedDocumentString(`
    query BuildingView($token: String!) {
  buildingView(token: $token) {
    name
    version
    positionWithheld
    floors {
      number
      rooms {
        key
        areaToken
        outline {
          x
          y
        }
        devices {
          token
          position {
            x
            y
            z
          }
        }
      }
    }
  }
}
    `) as unknown as TypedDocumentString<BuildingViewQuery, BuildingViewQueryVariables>;
export const BuildingDraftDocument = new TypedDocumentString(`
    query BuildingDraft($token: String!) {
  buildingDraft(token: $token) {
    document
    updatedAt
    severalFloors
    equipmentWrites
  }
}
    `) as unknown as TypedDocumentString<BuildingDraftQuery, BuildingDraftQueryVariables>;
export const BuildingVersionsDocument = new TypedDocumentString(`
    query BuildingVersions($token: String!, $criteria: BuildingVersionCriteria) {
  buildingVersions(token: $token, criteria: $criteria) {
    version
    publishedAt
    publishedBy
  }
}
    `) as unknown as TypedDocumentString<BuildingVersionsQuery, BuildingVersionsQueryVariables>;
export const CreateBuildingDocument = new TypedDocumentString(`
    mutation CreateBuilding($request: BuildingCreateRequest!) {
  createBuilding(request: $request) {
    token
    name
    updatedAt
    publishedVersion
    placementEpoch
  }
}
    `) as unknown as TypedDocumentString<CreateBuildingMutation, CreateBuildingMutationVariables>;
export const SaveBuildingDraftDocument = new TypedDocumentString(`
    mutation SaveBuildingDraft($token: String!, $expectedUpdatedAt: String!, $document: String!) {
  saveBuildingDraft(
    token: $token
    expectedUpdatedAt: $expectedUpdatedAt
    document: $document
  ) {
    token
    name
    updatedAt
    publishedVersion
    placementEpoch
  }
}
    `) as unknown as TypedDocumentString<SaveBuildingDraftMutation, SaveBuildingDraftMutationVariables>;
export const PublishBuildingDocument = new TypedDocumentString(`
    mutation PublishBuilding($token: String!, $expectedUpdatedAt: String!, $expectedEpoch: ID!) {
  publishBuilding(
    token: $token
    expectedUpdatedAt: $expectedUpdatedAt
    expectedEpoch: $expectedEpoch
  ) {
    version
  }
}
    `) as unknown as TypedDocumentString<PublishBuildingMutation, PublishBuildingMutationVariables>;
export const RollbackBuildingDocument = new TypedDocumentString(`
    mutation RollbackBuilding($token: String!, $version: Int!, $expectedUpdatedAt: String!) {
  rollbackBuilding(
    token: $token
    version: $version
    expectedUpdatedAt: $expectedUpdatedAt
  ) {
    updatedAt
  }
}
    `) as unknown as TypedDocumentString<RollbackBuildingMutation, RollbackBuildingMutationVariables>;
export const RefreshBuildingFrameDocument = new TypedDocumentString(`
    mutation RefreshBuildingFrame($token: String!, $expectedUpdatedAt: String!) {
  refreshBuildingFrame(token: $token, expectedUpdatedAt: $expectedUpdatedAt) {
    updatedAt
  }
}
    `) as unknown as TypedDocumentString<RefreshBuildingFrameMutation, RefreshBuildingFrameMutationVariables>;
export const DeleteBuildingDocument = new TypedDocumentString(`
    mutation DeleteBuilding($token: String!, $expectedUpdatedAt: String!) {
  deleteBuilding(token: $token, expectedUpdatedAt: $expectedUpdatedAt)
}
    `) as unknown as TypedDocumentString<DeleteBuildingMutation, DeleteBuildingMutationVariables>;
export const PlaceDeviceDocument = new TypedDocumentString(`
    mutation PlaceDevice($request: PlaceDeviceRequest!) {
  placeDevice(request: $request)
}
    `) as unknown as TypedDocumentString<PlaceDeviceMutation, PlaceDeviceMutationVariables>;
export const UnplaceDeviceDocument = new TypedDocumentString(`
    mutation UnplaceDevice($request: UnplaceDeviceRequest!) {
  unplaceDevice(request: $request)
}
    `) as unknown as TypedDocumentString<UnplaceDeviceMutation, UnplaceDeviceMutationVariables>;