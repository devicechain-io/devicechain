// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations against the device-management service.
import { gql, type RequestOptions } from '@devicechain/client';
import { graphql } from '@/gql/device-management';
import type {
  AreasQuery,
  AreaTypesQuery,
  AreaTypeCreateRequest,
  AreaCreateRequest,
  AreaTypeUpdateRequest,
  AreaUpdateRequest,
} from '@/gql/device-management/graphql';
import {
  listEntityGroups,
  getEntityGroupOfType,
  createEntityGroup,
  updateEntityGroup,
  deleteEntityGroup,
  type EntityGroup,
  type GroupFormRequest,
  type EntityGroupUpdateRequest,
} from './device-management';

// Public types are derived from the generated operation results so they always
// reflect the actual selection sets and can never drift from the schema.
export type Area = AreasQuery['areas']['results'][number];
export type AreaType = AreaTypesQuery['areaTypes']['results'][number];
// Area groups are the uniform EntityGroup filtered to memberType='area' (ADR-061).
export type AreaGroup = EntityGroup;
export type Pagination = AreasQuery['areas']['pagination'];
export type AreaSearchResults = AreasQuery['areas'];
export type AreaTypeSearchResults = AreaTypesQuery['areaTypes'];

// Re-export the generated request inputs so forms can type their request objects
// without reaching into the generated module directly.
export type {
  AreaTypeCreateRequest,
  AreaCreateRequest,
  AreaTypeUpdateRequest,
  AreaUpdateRequest,
};

// ── Areas ───────────────────────────────────────────────────────────────

const AREAS = graphql(`
  query Areas($criteria: AreaSearchCriteria!) {
    areas(criteria: $criteria) {
      results {
        id
        token
        name
        description
        metadata
        createdAt
        updatedAt
        areaType {
          id
          token
          name
          icon
          backgroundColor
          foregroundColor
          borderColor
        }
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

export async function listAreas(opts: {
  pageNumber: number;
  pageSize: number;
}): Promise<AreaSearchResults> {
  const data = await gql('device-management', AREAS, {
    criteria: {
      pageNumber: opts.pageNumber,
      pageSize: opts.pageSize,
    },
  });
  return data.areas;
}

const AREA_BY_TOKEN = graphql(`
  query AreaByToken($tokens: [String!]!) {
    areasByToken(tokens: $tokens) {
      id
      token
      name
      description
      metadata
      createdAt
      updatedAt
      areaType {
        id
        token
        name
        icon
        backgroundColor
        foregroundColor
        borderColor
      }
    }
  }
`);

export async function getArea(token: string): Promise<Area | null> {
  const data = await gql('device-management', AREA_BY_TOKEN, { tokens: [token] });
  return data.areasByToken[0] ?? null;
}

/** What these areas are called. One that is gone or that the caller may not read is left out. */
export async function getAreaNames(tokens: string[], session: RequestOptions): Promise<Pick<Area, 'token' | 'name'>[]> {
  return (await gql('device-management', AREA_BY_TOKEN, { tokens }, session)).areasByToken;
}

const CREATE_AREA = graphql(`
  mutation CreateArea($request: AreaCreateRequest) {
    createArea(request: $request) {
      id
      token
      name
      description
      metadata
      createdAt
      updatedAt
      areaType {
        id
        token
        name
        icon
        backgroundColor
        foregroundColor
        borderColor
      }
    }
  }
`);

export async function createArea(request: AreaCreateRequest): Promise<Area> {
  const data = await gql('device-management', CREATE_AREA, { request });
  return data.createArea;
}

const UPDATE_AREA = graphql(`
  mutation UpdateArea($token: String!, $request: AreaUpdateRequest!, $expectedUpdatedAt: String) {
    updateArea(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {
      id
      token
      name
      description
      metadata
      createdAt
      updatedAt
      areaType {
        id
        token
        name
        icon
        backgroundColor
        foregroundColor
        borderColor
      }
    }
  }
`);

// updateArea is a PARTIAL update: pass only the fields being changed. An omitted
// field is left alone, an explicit null clears it.
//
// 🔴 Callers must NOT carry forward the fields they do not edit. The `areaPreserved`
// projection that used to sit here was the right fix for a full replace and is the
// WRONG one now: a form that re-sends fields it never showed is writing them back
// from a snapshot it read minutes ago, so two operators on two tabs each silently
// overwrite the other. Absence is the carry-forward.
// expectedUpdatedAt is an optimistic-concurrency precondition: pass the updatedAt the
// caller loaded and the update is refused (STALE_WRITE) if another writer changed it since.
// Omitted (undefined or null), the update is last-write-wins, as before.
export async function updateArea(
  token: string,
  request: AreaUpdateRequest,
  expectedUpdatedAt?: string | null,
): Promise<Area> {
  const data = await gql('device-management', UPDATE_AREA, {
    token,
    request,
    expectedUpdatedAt: expectedUpdatedAt ?? null,
  });
  return data.updateArea;
}


const DELETE_AREA = graphql(`
  mutation DeleteArea($token: String!) {
    deleteArea(token: $token)
  }
`);

export async function deleteArea(token: string): Promise<boolean> {
  const data = await gql('device-management', DELETE_AREA, { token });
  return data.deleteArea;
}

// ── Area types ──────────────────────────────────────────────────────────

const AREA_TYPES = graphql(`
  query AreaTypes($criteria: AreaTypeSearchCriteria!) {
    areaTypes(criteria: $criteria) {
      results {
        id
        token
        name
        description
        icon
        backgroundColor
        foregroundColor
        borderColor
        imageUrl
        metadata
        createdAt
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

export async function listAreaTypes(opts: {
  pageNumber: number;
  pageSize: number;
}): Promise<AreaTypeSearchResults> {
  const data = await gql('device-management', AREA_TYPES, {
    criteria: {
      pageNumber: opts.pageNumber,
      pageSize: opts.pageSize,
    },
  });
  return data.areaTypes;
}

// The area-type getter and mutations select the same shape as the AreaTypes
// query so their results stay assignable to the shared AreaType type.
const AREA_TYPE_BY_TOKEN = graphql(`
  query AreaTypeByToken($tokens: [String!]!) {
    areaTypesByToken(tokens: $tokens) {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      metadata
      createdAt
    }
  }
`);

export async function getAreaType(token: string): Promise<AreaType | null> {
  const data = await gql('device-management', AREA_TYPE_BY_TOKEN, { tokens: [token] });
  return data.areaTypesByToken[0] ?? null;
}

const CREATE_AREA_TYPE = graphql(`
  mutation CreateAreaType($request: AreaTypeCreateRequest) {
    createAreaType(request: $request) {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      metadata
      createdAt
    }
  }
`);

export async function createAreaType(request: AreaTypeCreateRequest): Promise<AreaType> {
  const data = await gql('device-management', CREATE_AREA_TYPE, { request });
  return data.createAreaType;
}

const UPDATE_AREA_TYPE = graphql(`
  mutation UpdateAreaType($token: String!, $request: AreaTypeUpdateRequest!) {
    updateAreaType(token: $token, request: $request) {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      metadata
      createdAt
    }
  }
`);

export async function updateAreaType(
  token: string,
  request: AreaTypeUpdateRequest,
): Promise<AreaType> {
  const data = await gql('device-management', UPDATE_AREA_TYPE, { token, request });
  return data.updateAreaType;
}


const DELETE_AREA_TYPE = graphql(`
  mutation DeleteAreaType($token: String!) {
    deleteAreaType(token: $token)
  }
`);

export async function deleteAreaType(token: string): Promise<boolean> {
  const data = await gql('device-management', DELETE_AREA_TYPE, { token });
  return data.deleteAreaType;
}

// ── Area groups (memberType = 'area') ───────────────────────────────────────
// Thin wrappers over the uniform EntityGroup operations (ADR-061), baking in the
// area member family. See device-management.ts for the canonical group ops.

export const listAreaGroups = (opts: { pageNumber: number; pageSize: number }) =>
  listEntityGroups({ ...opts, memberType: 'area' });
export const getAreaGroup = (token: string) => getEntityGroupOfType(token, 'area');
export const createAreaGroup = (request: GroupFormRequest) =>
  createEntityGroup({ ...request, memberType: 'area' });
export const updateAreaGroup = (
  token: string,
  request: EntityGroupUpdateRequest,
  expectedUpdatedAt?: string | null,
) => updateEntityGroup(token, request, expectedUpdatedAt);
export const deleteAreaGroup = deleteEntityGroup;
