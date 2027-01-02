// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Buildings and the published plan of their floors, served by device-management. Its own module and
// generated documents, so the first download does not carry them.
import { GraphQLRequestError, gql, isForbiddenError, isStaleWrite, resolveAuthToken, type RequestOptions } from '@devicechain/client';
import { graphql } from '@/gql/buildings';
import type { BuildingCreateRequest, BuildingsQuery, BuildingViewQuery, PlaceDeviceRequest, PublishedBuildingQuery, UnplaceDeviceRequest } from '@/gql/buildings/graphql';
import { tenantSessionSignal } from '@/auth/tenantSession';
import { serverErrorCode } from '@/i18n/signInError';
import type { Binding, PublishedEquipment, PublishedPipe } from '@/routes/buildings/live-equipment';
import { refusedAsUnserved, servedAfterUpgrade, unservedArgument, unservedField } from './rolling-upgrade';

export type Building = BuildingsQuery['buildings']['results'][number];
type PlanAnswer = NonNullable<PublishedBuildingQuery['publishedBuilding']>;
export type BuildingPlan = Omit<PlanAnswer, 'equipment' | 'pipes'> & { equipment: PublishedEquipment[]; pipes: PublishedPipe[] };
export type BuildingFloor = BuildingPlan['floors'][number];
export type BuildingRoom = BuildingFloor['rooms'][number];
export type BuildingView = NonNullable<BuildingViewQuery['buildingView']>;
export type FloorPicture = NonNullable<BuildingFloor['picture']>;

/** The session this was called in: a request of an earlier one is neither sent nor answered. */
export type Session = Required<Pick<RequestOptions, 'ownsSession' | 'signal'>>;
export const thisSession = (): Session => sessionOf(tenantSessionSignal());
/** For a caller that noted its session before this module was loaded. */
export const sessionOf = (signal: AbortSignal): Session => ({ signal, ownsSession: () => !signal.aborted });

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
`);

const BUILDING_VIEW = graphql(`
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
`);

const BUILDING_DRAFT = graphql(`
  query BuildingDraft($token: String!) {
    buildingDraft(token: $token) {
      document
      updatedAt
      severalFloors
      equipmentWrites
    }
  }
`);

const BUILDING_VERSIONS = graphql(`
  query BuildingVersions($token: String!, $criteria: BuildingVersionCriteria) {
    buildingVersions(token: $token, criteria: $criteria) {
      version
      publishedAt
      publishedBy
    }
  }
`);

const CREATE_BUILDING = graphql(`
  mutation CreateBuilding($request: BuildingCreateRequest!) {
    createBuilding(request: $request) {
      token
      name
      updatedAt
      publishedVersion
      placementEpoch
    }
  }
`);

const SAVE_BUILDING_DRAFT = graphql(`
  mutation SaveBuildingDraft($token: String!, $expectedUpdatedAt: String!, $document: String!) {
    saveBuildingDraft(token: $token, expectedUpdatedAt: $expectedUpdatedAt, document: $document) {
      token
      name
      updatedAt
      publishedVersion
      placementEpoch
    }
  }
`);

const PUBLISH_BUILDING = graphql(`
  mutation PublishBuilding($token: String!, $expectedUpdatedAt: String!, $expectedEpoch: ID!) {
    publishBuilding(token: $token, expectedUpdatedAt: $expectedUpdatedAt, expectedEpoch: $expectedEpoch) {
      version
    }
  }
`);

const ROLLBACK_BUILDING = graphql(`
  mutation RollbackBuilding($token: String!, $version: Int!, $expectedUpdatedAt: String!) {
    rollbackBuilding(token: $token, version: $version, expectedUpdatedAt: $expectedUpdatedAt) {
      updatedAt
    }
  }
`);

const REFRESH_FRAME = graphql(`
  mutation RefreshBuildingFrame($token: String!, $expectedUpdatedAt: String!) {
    refreshBuildingFrame(token: $token, expectedUpdatedAt: $expectedUpdatedAt) {
      updatedAt
    }
  }
`);

const DELETE_BUILDING = graphql(`
  mutation DeleteBuilding($token: String!, $expectedUpdatedAt: String!) {
    deleteBuilding(token: $token, expectedUpdatedAt: $expectedUpdatedAt)
  }
`);

const PLACE_DEVICE = graphql(`
  mutation PlaceDevice($request: PlaceDeviceRequest!) {
    placeDevice(request: $request)
  }
`);

const UNPLACE_DEVICE = graphql(`
  mutation UnplaceDevice($request: UnplaceDeviceRequest!) {
    unplaceDevice(request: $request)
  }
`);

/** Why there is nothing to show, when the server itself said so. */
export type BuildingRefusal = 'upgrading' | 'off';

const UNSERVED = ['buildings', 'buildingsByToken', 'publishedBuilding', 'buildingDraft', 'buildingVersions'].map((field) => unservedField('Query', field))
  .concat(['createBuilding', 'saveBuildingDraft', 'publishBuilding', 'rollbackBuilding', 'refreshBuildingFrame', 'deleteBuilding', 'placeDevice', 'unplaceDevice'].map((field) => unservedField('Mutation', field)))
  // A release that keeps no geofences for rooms.
  .concat(unservedField('Query', 'previewBuildingPublication'), unservedArgument('Mutation', 'publishBuilding', 'roomConfirmations'))
  // A release that knows only one floor, or no equipment.
  .concat(unservedField('BuildingPlan', 'floors'), unservedField('BuildingPlan', 'equipment'), unservedField('BuildingPlan', 'pipes'), unservedField('BuildingDraft', 'severalFloors'), unservedField('BuildingDraft', 'equipmentWrites'));

/** The server's code when the buildings preview is off, given to a caller who has the rights. */
const switchedOff = (err: unknown) => serverErrorCode(err) === 'FEATURE_SWITCHED_OFF';

/** The answer, or the refusal every building operation can give. */
async function answered<T>(ask: () => Promise<T>): Promise<T | BuildingRefusal> {
  try {
    return await ask();
  } catch (err) {
    if (refusedAsUnserved(err, UNSERVED)) return 'upgrading';
    if (switchedOff(err)) return 'off';
    throw err;
  }
}

export function listBuildings(criteria: { pageNumber: number; pageSize: number }, session: Session) {
  return answered(async () => (await gql('device-management', BUILDINGS, { criteria }, session)).buildings);
}

type Point = NonNullable<PlanAnswer['equipment'][number]['base']>;
const metres = ({ x, y, z }: Point): [number, number, number] => [x, y, z];
const linked = ({ onAt, min, max, ...binding }: PlanAnswer['pipes'][number]['binding']): Binding =>
  ({ ...binding, onAt: onAt ?? undefined, min: min ?? undefined, max: max ?? undefined }) as Binding;

/** Points and sizes as the drafts have them. A place the server withheld stays null: it is not the corner of the plan. */
const planOf = ({ equipment, pipes, ...plan }: PlanAnswer): BuildingPlan => ({
  ...plan,
  equipment: equipment.map(({ base, size: { width, depth, height }, ...body }) =>
    ({ ...body, base: base && metres(base), size: [width, depth, height], binding: linked(body.binding) }) as PublishedEquipment),
  pipes: pipes.map(({ from, to, bends, ...pipe }) => {
    // During an upgrade an older pod still sends both ports with positionWithheld.
    const path = plan.positionWithheld || !from || !to
      ? { from: null, to: null, bends: null }
      : { from, to, bends: bends && bends.map(metres) };
    return { ...pipe, ...path, binding: linked(pipe.binding) } as PublishedPipe;
  }),
});

/** The live plan; the building alone when nothing was published yet; null when there is no such building. */
export function readBuilding(token: string, session: Session): Promise<BuildingPlan | Building | null | BuildingRefusal> {
  return answered(async () => {
    const building = (await gql('device-management', BUILDING_BY_TOKEN, { tokens: [token] }, session)).buildingsByToken[0];
    if (!building || building.publishedVersion === null) return building ?? null;
    try {
      const { publishedBuilding } = await gql('device-management', PUBLISHED_BUILDING, { token }, session);
      return publishedBuilding && planOf(publishedBuilding);
    } catch (err) {
      if (serverErrorCode(err) === 'NOT_FOUND') return null;
      throw err;
    }
  });
}

/** The part of the live plan a member limited to some customers may see. Null without saying why. */
export async function readBuildingView(token: string, session: Session): Promise<BuildingView | null> {
  return (await servedAfterUpgrade(new RegExp(`${unservedField('Query', 'buildingView').source}|${unservedField('BuildingView', 'version').source}`), () => gql('device-management', BUILDING_VIEW, { token }, session))).buildingView;
}

/**
 * The plan being worked on, and the building it belongs to. They are two reads: only the same edit time
 * says that both are of one building at one moment, and not of one that was deleted and made anew
 * under its ID in between. Otherwise both are read again.
 * `forbidden`: the building may be read and its draft may not.
 */
export function readEditor(token: string, session: Session): Promise<{ building: Building; draft: string; severalFloors: boolean; equipmentWrites: boolean } | 'forbidden' | null | BuildingRefusal> {
  return answered(async () => {
    for (let turn = 0; turn < TRIES; turn++) {
      const building = (await gql('device-management', BUILDING_BY_TOKEN, { tokens: [token] }, session)).buildingsByToken[0];
      if (!building) return null;
      const draft = await gql('device-management', BUILDING_DRAFT, { token }, session).then((data) => data.buildingDraft, (err: unknown) => {
        if (isForbiddenError(err)) return 'forbidden' as const;
        throw err;
      });
      if (!draft || draft === 'forbidden') return draft;
      if (draft.updatedAt === building.updatedAt) return { building, draft: draft.document, severalFloors: draft.severalFloors, equipmentWrites: draft.equipmentWrites };
    }
    throw new Error('the building kept changing while it was read');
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

export type UploadProblem = 'gone' | 'forbidden' | 'full' | 'refused' | 'unavailable' | 'unreachable';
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
        return response.status === 404 ? 'gone' : response.status === 507 ? 'full' : response.status === 401 || response.status === 403 ? 'forbidden' : 'refused';
      }
      problem = 'unavailable';
    } catch {
      problem = 'unreachable';
    }
  }
  return problem;
}

export async function listVersions(token: string, session: Session) {
  return (await gql('device-management', BUILDING_VERSIONS, { token, criteria: { limit: 50 } }, session)).buildingVersions;
}

/**
 * Why a change was not made. `unknown`: no answer came, so it may have been made.
 * `room`: the server refused one room of the plan and says which and why. `invalid`: it says in its own
 * words what it does not accept.
 */
export type WriteProblem = { is: 'conflict' | 'upgrading' | 'off' | 'forbidden' | 'picture' | 'elsewhere' | 'refused' | 'unknown' } | { is: 'room'; room: string; reason: string } | { is: 'invalid'; reason: string };

export function writeProblem(err: unknown): WriteProblem {
  if (isStaleWrite(err)) return { is: 'conflict' };
  if (refusedAsUnserved(err, UNSERVED)) return { is: 'upgrading' };
  if (switchedOff(err)) return { is: 'off' };
  if (isForbiddenError(err)) return { is: 'forbidden' };
  if (serverErrorCode(err) === 'DEVICE_PLACED_ELSEWHERE') return { is: 'elsewhere' };
  if (!(err instanceof GraphQLRequestError) || !err.errors?.length) return { is: 'unknown' };
  const [{ message, extensions }] = err.errors;
  if (typeof extensions?.room === 'string') return { is: 'room', room: extensions.room, reason: String(extensions.reason) };
  if (extensions?.code === 'INVALID_VALUE') return { is: 'invalid', reason: message };
  // These two have no code of their own.
  if (message.includes('confirmed single-release pod inventory')) return { is: 'upgrading' };
  return { is: message.includes('building picture is unavailable') ? 'picture' : 'refused' };
}

async function written<T>(write: Promise<T>): Promise<{ done: T; problem?: undefined } | { problem: WriteProblem }> {
  try {
    return { done: await write };
  } catch (err) {
    return { problem: writeProblem(err) };
  }
}

export const createBuilding = (request: BuildingCreateRequest, session: Session) =>
  written(gql('device-management', CREATE_BUILDING, { request }, session).then((data) => data.createBuilding));

export const saveDraft = ({ token, updatedAt }: Building, document: string, session: Session) =>
  written(gql('device-management', SAVE_BUILDING_DRAFT, { token, expectedUpdatedAt: updatedAt, document }, session).then((data) => data.saveBuildingDraft));

/** Refused when the draft is not the one this building was read with, or devices were moved since `placementEpoch`. */
export const publishBuilding = ({ token, updatedAt }: Building, placementEpoch: string, session: Session) =>
  written(gql('device-management', PUBLISH_BUILDING, { token, expectedUpdatedAt: updatedAt, expectedEpoch: placementEpoch }, session).then((data) => data.publishBuilding.version));

/** Copies a published version into the draft, and says when. Nothing goes live by it. */
export const rollbackBuilding = ({ token, updatedAt }: Building, version: number, session: Session) =>
  written(gql('device-management', ROLLBACK_BUILDING, { token, version, expectedUpdatedAt: updatedAt }, session).then((data) => data.rollbackBuilding.updatedAt));

/** Moves the draft to where its local frame is now, and says when. Nothing goes live by it. */
export const refreshFrame = ({ token, updatedAt }: Building, session: Session) =>
  written(gql('device-management', REFRESH_FRAME, { token, expectedUpdatedAt: updatedAt }, session).then((data) => data.refreshBuildingFrame.updatedAt));

/** Only a building that was never published can be deleted. One that is gone already is as good as deleted. */
export const deleteBuilding = ({ token, updatedAt }: Building, session: Session) =>
  written(gql('device-management', DELETE_BUILDING, { token, expectedUpdatedAt: updatedAt }, session));

export const placeDevice = (request: PlaceDeviceRequest, session: Session) => written(gql('device-management', PLACE_DEVICE, { request }, session));
export const unplaceDevice = (request: UnplaceDeviceRequest, session: Session) => written(gql('device-management', UNPLACE_DEVICE, { request }, session));
