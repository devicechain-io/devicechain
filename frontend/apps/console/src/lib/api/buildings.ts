// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Buildings and the published plan of their floor, served by device-management. Its own module and
// generated documents, so the first download does not carry them.
import { gql, isForbiddenError, resolveAuthToken, type RequestOptions } from '@devicechain/client';
import { graphql } from '@/gql/buildings';
import type { BuildingsQuery, PublishedBuildingQuery } from '@/gql/buildings/graphql';
import { tenantSessionSignal } from '@/auth/tenantSession';
import { serverErrorCode } from '@/i18n/signInError';
import { refusedAsUnserved, unservedField } from './rolling-upgrade';

export type Building = BuildingsQuery['buildings']['results'][number];
export type BuildingPlan = NonNullable<PublishedBuildingQuery['publishedBuilding']>;
export type BuildingRoom = BuildingPlan['floor']['rooms'][number];
export type FloorPicture = NonNullable<BuildingPlan['floor']['picture']>;

/** The session this was called in: a request of an earlier one is neither sent nor answered. */
export type Session = Required<Pick<RequestOptions, 'ownsSession' | 'signal'>>;
export function thisSession(): Session {
  const signal = tenantSessionSignal();
  return { signal, ownsSession: () => !signal.aborted };
}

const BUILDINGS = graphql(`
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
`);

const BUILDING_BY_TOKEN = graphql(`
  query BuildingByToken($tokens: [String!]!) {
    buildingsByToken(tokens: $tokens) {
      token
      name
      updatedAt
      publishedVersion
      placementEpoch
    }
  }
`);

const PUBLISHED_BUILDING = graphql(`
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
`);

/** Why there is nothing to show, when the server itself said so. */
export type BuildingRefusal = 'upgrading' | 'off';

const UNSERVED = ['buildings', 'buildingsByToken', 'publishedBuilding'].map((field) => unservedField('Query', field));

/**
 * The answer, or the refusal every building operation can give. Ask only for a caller who may read
 * devices and is not limited to customers: then FORBIDDEN means that buildings are switched off.
 */
async function answered<T>(ask: () => Promise<T>): Promise<T | BuildingRefusal> {
  try {
    return await ask();
  } catch (err) {
    if (refusedAsUnserved(err, UNSERVED)) return 'upgrading';
    if (isForbiddenError(err)) return 'off';
    throw err;
  }
}

export function listBuildings(criteria: { pageNumber: number; pageSize: number }, session: Session) {
  return answered(async () => (await gql('device-management', BUILDINGS, { criteria }, session)).buildings);
}

/** The live plan; the building alone when nothing was published yet; null when there is no such building. */
export function readBuilding(token: string, session: Session): Promise<BuildingPlan | Building | null | BuildingRefusal> {
  return answered(async () => {
    const building = (await gql('device-management', BUILDING_BY_TOKEN, { tokens: [token] }, session)).buildingsByToken[0];
    if (!building || building.publishedVersion === null) return building ?? null;
    try {
      return (await gql('device-management', PUBLISHED_BUILDING, { token }, session)).publishedBuilding;
    } catch (err) {
      if (serverErrorCode(err) === 'NOT_FOUND') return null;
      throw err;
    }
  });
}

const pictureUrl = (building: string, part: string) =>
  `/api/device-management/buildings/${encodeURIComponent(building)}/pictures/${encodeURIComponent(part)}`;

/** The picture of a floor, read with the caller's own sign-in. */
export async function downloadPicture(building: string, picture: string, session: Session, signal: AbortSignal): Promise<Blob> {
  const bearer = await resolveAuthToken();
  if (!bearer || !session.ownsSession()) throw new Error('session changed');
  const response = await fetch(pictureUrl(building, picture), {
    headers: { Authorization: `Bearer ${bearer}` }, cache: 'no-store', signal: AbortSignal.any([session.signal, signal]),
  });
  if (!response.ok) throw new Error(`picture ${response.status}`);
  const picked = await response.blob();
  if (picked.type !== 'image/png') throw new Error('not a picture');
  return picked;
}
