// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations for prisms and corridors. A person confirms each write of one: reviewZone
// says what would be stored and gives the values the write then compares. They are documents of their
// own, so the writes of every other geofence stay readable to an older server.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/device-management';
import { servedAfterUpgrade, unservedArgument, unservedField } from '@/lib/api/rolling-upgrade';
import type {
  GeoFenceCreateRequest,
  GeoFenceUpdateRequest,
  ReviewZoneQuery,
  ZoneConfirmation,
} from '@/gql/device-management/graphql';

export type ZoneReview = ReviewZoneQuery['reviewZone'];

const REVIEW_ZONE = graphql(`
  query ReviewZone($fenceToken: String!, $geometry: String) {
    reviewZone(fenceToken: $fenceToken, geometry: $geometry) {
      geometry
      geometryDigest
      frameToken
      frameId
      frameRevision
      fenceSetVersion
    }
  }
`);

/** What a write of this zone would store. Without a geometry it is the zone stored under the token. */
export async function reviewZone(fenceToken: string, geometry?: string): Promise<ZoneReview> {
  return (await servedAfterUpgrade(unservedField('Query', 'reviewZone'), () =>
    gql('device-management', REVIEW_ZONE, { fenceToken, geometry }))).reviewZone;
}

/** A review sent back as the person's approval. A stored zone has no live frame, so its id stays empty. */
export const confirmationOf = (fenceToken: string, review: ZoneReview): ZoneConfirmation => ({
  fenceToken,
  geometryDigest: review.geometryDigest,
  frameToken: review.frameToken,
  frameId: review.frameId ?? '',
  frameRevision: review.frameRevision,
  fenceSetVersion: review.fenceSetVersion,
});

const CREATE_ZONE = graphql(`
  mutation CreateZone($request: GeoFenceCreateRequest!, $zoneConfirmation: ZoneConfirmation!) {
    createGeoFence(request: $request, zoneConfirmation: $zoneConfirmation) {
      token
    }
  }
`);

export async function createZone(request: GeoFenceCreateRequest, zoneConfirmation: ZoneConfirmation) {
  await servedAfterUpgrade(unservedArgument('Mutation', 'createGeoFence', 'zoneConfirmation'), () =>
    gql('device-management', CREATE_ZONE, { request, zoneConfirmation }));
}

const UPDATE_ZONE = graphql(`
  mutation UpdateZone($token: String!, $request: GeoFenceUpdateRequest!, $zoneConfirmation: ZoneConfirmation!) {
    updateGeoFence(token: $token, request: $request, zoneConfirmation: $zoneConfirmation) {
      token
    }
  }
`);

/** A partial update, like updateGeoFence. */
export async function updateZone(token: string, request: GeoFenceUpdateRequest, zoneConfirmation: ZoneConfirmation) {
  await servedAfterUpgrade(unservedArgument('Mutation', 'updateGeoFence', 'zoneConfirmation'), () =>
    gql('device-management', UPDATE_ZONE, { token, request, zoneConfirmation }));
}
