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

const BUILDING_DRAFT = graphql(`
  query BuildingDraft($token: String!) {
    buildingDraft(token: $token)
  }
`);

/** Why there is nothing to show, when the server itself said so. */
export type BuildingRefusal = 'upgrading' | 'off';

const UNSERVED = ['buildings', 'buildingsByToken', 'publishedBuilding', 'buildingDraft'].map((field) => unservedField('Query', field));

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

/** The plan being worked on. The building is read first: when someone saves in between, a save over it is refused. */
export function readEditor(token: string, session: Session): Promise<{ building: Building; draft: string } | null | BuildingRefusal> {
  return answered(async () => {
    const building = (await gql('device-management', BUILDING_BY_TOKEN, { tokens: [token] }, session)).buildingsByToken[0];
    const draft = building && (await gql('device-management', BUILDING_DRAFT, { token }, session)).buildingDraft;
    return draft ? { building, draft } : null;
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

/** A picture as the building holds it now. */
export interface StoredPicture {
  token: string;
  widthPx: number;
  heightPx: number;
}

export type UploadProblem = 'gone' | 'forbidden' | 'refused' | 'unavailable' | 'unreachable';
const TRIES = 4;
const AGAIN = [408, 409, 502, 503, 504];

/**
 * Stores a cleaned picture. The address names its content, so sending it again after a lost or busy
 * answer finds the same stored picture and never makes a second one.
 */
export async function uploadPicture(
  building: string, picture: { png: Blob; sha256: string }, session: Session, signal: AbortSignal, waitMs = 5_000,
): Promise<StoredPicture | UploadProblem> {
  let problem: UploadProblem = 'unreachable';
  for (let turn = 0; turn < TRIES; turn++) {
    if (turn > 0) await new Promise((resolve) => setTimeout(resolve, waitMs));
    const bearer = await resolveAuthToken().catch(() => null);
    if (signal.aborted || !session.ownsSession()) return 'unreachable';
    if (!bearer) return 'forbidden';
    try {
      const response = await fetch(pictureUrl(building, picture.sha256), {
        method: 'PUT', body: picture.png, headers: { Authorization: `Bearer ${bearer}`, 'Content-Type': 'image/png' }, signal,
      });
      if (response.ok) {
        const { token, widthPx, heightPx } = (await response.json()) as StoredPicture;
        return { token, widthPx, heightPx };
      }
      if (!AGAIN.includes(response.status)) {
        return response.status === 404 ? 'gone' : response.status === 401 || response.status === 403 ? 'forbidden' : 'refused';
      }
      problem = 'unavailable';
    } catch {
      problem = 'unreachable';
    }
  }
  return problem;
}
