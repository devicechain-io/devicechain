// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations for local coordinate frames, served by device-management.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/device-management';
import { servedAfterUpgrade, unservedField } from '@/lib/api/rolling-upgrade';
import type {
  LocalFrameCreateRequest,
  LocalFrameRevisionsQuery,
  LocalFramesQuery,
  LocalFrameUpdateRequest,
} from '@/gql/device-management/graphql';

export type LocalFrame = LocalFramesQuery['localFrames']['results'][number];
export type LocalFrameRevision = LocalFrameRevisionsQuery['localFrameRevisions'][number];

const LOCAL_FRAMES = graphql(`
  query LocalFrames($criteria: LocalFrameSearchCriteria!) {
    localFrames(criteria: $criteria) {
      results {
        id
        token
        name
        description
        revision
        latitude
        longitude
        elevationMeters
        yawDegrees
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

export async function listLocalFrames(page: { pageNumber: number; pageSize: number }) {
  return (await servedAfterUpgrade(unservedField('Query', 'localFrames'), () =>
    gql('device-management', LOCAL_FRAMES, { criteria: page }))).localFrames;
}

const LOCAL_FRAME_BY_TOKEN = graphql(`
  query LocalFrameByToken($tokens: [String!]!) {
    localFramesByToken(tokens: $tokens) {
      id
      token
      name
      description
      revision
      latitude
      longitude
      elevationMeters
      yawDegrees
      createdAt
    }
  }
`);

export async function getLocalFrame(token: string): Promise<LocalFrame | null> {
  return (await servedAfterUpgrade(unservedField('Query', 'localFramesByToken'), () =>
    gql('device-management', LOCAL_FRAME_BY_TOKEN, { tokens: [token] }))).localFramesByToken[0] ?? null;
}

const LOCAL_FRAME_REVISIONS = graphql(`
  query LocalFrameRevisions($token: String!) {
    localFrameRevisions(token: $token) {
      revision
      createdAt
      latitude
      longitude
      elevationMeters
      yawDegrees
    }
  }
`);

/** Every placement the frame has had, newest first, up to the server's bound. */
export async function listLocalFrameRevisions(token: string): Promise<LocalFrameRevision[]> {
  return (await servedAfterUpgrade(unservedField('Query', 'localFrameRevisions'), () =>
    gql('device-management', LOCAL_FRAME_REVISIONS, { token }))).localFrameRevisions;
}

const CREATE_LOCAL_FRAME = graphql(`
  mutation CreateLocalFrame($request: LocalFrameCreateRequest!) {
    createLocalFrame(request: $request) {
      token
    }
  }
`);

export async function createLocalFrame(request: LocalFrameCreateRequest) {
  return (await servedAfterUpgrade(unservedField('Mutation', 'createLocalFrame'), () =>
    gql('device-management', CREATE_LOCAL_FRAME, { request }))).createLocalFrame;
}

const UPDATE_LOCAL_FRAME = graphql(`
  mutation UpdateLocalFrame($token: String!, $request: LocalFrameUpdateRequest!) {
    updateLocalFrame(token: $token, request: $request) {
      token
      revision
    }
  }
`);

/** A partial update: a field left out keeps its value. A changed placement adds a revision. */
export async function updateLocalFrame(token: string, request: LocalFrameUpdateRequest) {
  return (await servedAfterUpgrade(unservedField('Mutation', 'updateLocalFrame'), () =>
    gql('device-management', UPDATE_LOCAL_FRAME, { token, request }))).updateLocalFrame;
}

const DELETE_LOCAL_FRAME = graphql(`
  mutation DeleteLocalFrame($token: String!) {
    deleteLocalFrame(token: $token)
  }
`);

export async function deleteLocalFrame(token: string): Promise<boolean> {
  return (await servedAfterUpgrade(unservedField('Mutation', 'deleteLocalFrame'), () =>
    gql('device-management', DELETE_LOCAL_FRAME, { token }))).deleteLocalFrame;
}
