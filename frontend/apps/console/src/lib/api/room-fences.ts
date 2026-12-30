// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Rooms of a published building that alarm rules can use, each through a geofence the building owns.
// Asked for apart from the plan: where this is switched off the server refuses the question, and the
// plan must still be read.
import { GraphQLRequestError, gql, isForbiddenError } from '@devicechain/client';
import { graphql } from '@/gql/buildings';
import type { PreviewBuildingPublicationQuery, RoomFenceRequest, RuleRoomsQuery, ZoneConfirmation } from '@/gql/buildings/graphql';
import { serverErrorCode } from '@/i18n/signInError';
import { listBuildings, thisSession, type Building, type Session } from './buildings';
import { refusedAsUnserved, servedAfterUpgrade, unservedField } from './rolling-upgrade';

type RulePlan = NonNullable<RuleRoomsQuery['publishedBuilding']>;
export type RuleFloor = RulePlan['floors'][number];
export type RuleRoom = RuleFloor['rooms'][number];
export type RoomFence = RulePlan['roomFences'][number];
export type RoomChange = PreviewBuildingPublicationQuery['previewBuildingPublication'][number];
/** The live version, its rooms, and the geofences of those that rules can use. */
export interface RuleRooms {
  version: number;
  floors: RuleFloor[];
  fences: RoomFence[];
}

const RULE_ROOMS = graphql(`
  query RuleRooms($token: String!) {
    publishedBuilding(token: $token) {
      building {
        publishedVersion
      }
      floors {
        key
        name
        z
        height
        rooms {
          key
          name
          polygon {
            x
            y
          }
        }
      }
      roomFences {
        roomKey
        roomName
        fenceToken
      }
    }
  }
`);

const PREVIEW = graphql(`
  query PreviewBuildingPublication($token: String!, $expectedUpdatedAt: String!) {
    previewBuildingPublication(token: $token, expectedUpdatedAt: $expectedUpdatedAt) {
      roomKey
      geometry
      fenceToken
      geometryDigest
      frameId
      frameToken
      frameRevision
      fenceSetVersion
    }
  }
`);

const BIND = graphql(`
  mutation BindRoomFence($request: RoomFenceRequest!) {
    bindRoomFence(request: $request) {
      token
    }
  }
`);

const RETIRE = graphql(`
  mutation RetireRoomFence($request: RoomFenceRequest!) {
    retireRoomFence(request: $request)
  }
`);

// A document of its own: every other building is published with the one an older server knows.
const PUBLISH_ROOMS = graphql(`
  mutation PublishBuildingRooms($token: String!, $expectedUpdatedAt: String!, $expectedEpoch: ID!, $roomConfirmations: [ZoneConfirmation!]) {
    publishBuilding(token: $token, expectedUpdatedAt: $expectedUpdatedAt, expectedEpoch: $expectedEpoch, roomConfirmations: $roomConfirmations) {
      version
    }
  }
`);

/** A refusal whose reason the server keeps to itself. A geofence that moved on, or a rule that still names it, is one. */
export const isUnexplained = (err: unknown) => err instanceof GraphQLRequestError && err.errors?.[0]?.message === 'building change failed' && !serverErrorCode(err);

/** Null when rooms cannot be used in rules here: switched off, not served yet, not allowed, or nothing published. */
export async function readRuleRooms(token: string, session: Session): Promise<RuleRooms | null> {
  try {
    const plan = (await gql('device-management', RULE_ROOMS, { token }, session)).publishedBuilding;
    return plan && { version: plan.building.publishedVersion!, floors: plan.floors, fences: plan.roomFences };
  } catch (err) {
    if (['FEATURE_SWITCHED_OFF', 'NOT_FOUND'].includes(serverErrorCode(err) ?? '') || isForbiddenError(err)
      || refusedAsUnserved(err, [unservedField('BuildingPlan', 'roomFences'), unservedField('Query', 'publishedBuilding')])) return null;
    throw err;
  }
}

/** The rooms used in rules whose shape the draft changes, in the order the server wants them confirmed. */
export const previewRooms = async ({ token, updatedAt }: Building, session: Session): Promise<RoomChange[]> =>
  (await gql('device-management', PREVIEW, { token, expectedUpdatedAt: updatedAt }, session)).previewBuildingPublication;

export const bindRoom = (request: RoomFenceRequest, session: Session) =>
  servedAfterUpgrade(unservedField('Mutation', 'bindRoomFence'), () => gql('device-management', BIND, { request }, session));
export const retireRoom = (request: RoomFenceRequest, session: Session) =>
  servedAfterUpgrade(unservedField('Mutation', 'retireRoomFence'), () => gql('device-management', RETIRE, { request }, session));

const confirmationOf = ({ roomKey: _, geometry: __, ...confirmation }: RoomChange): ZoneConfirmation => confirmation;

/** Publishes with every changed room confirmed. The server compares them one by one, in the order of its own list. */
export const publishRooms = async ({ token, updatedAt }: Building, placementEpoch: string, changes: RoomChange[], session: Session) =>
  (await gql('device-management', PUBLISH_ROOMS, { token, expectedUpdatedAt: updatedAt, expectedEpoch: placementEpoch, roomConfirmations: changes.map(confirmationOf) }, session)).publishBuilding.version;

/** What the server names the geofence of a room. A person can give one such an ID too, so the owner is always looked up. */
const ROOM_TOKEN = /^room-[0-9a-f]{16}$/;

export interface RoomOwner {
  building: Pick<Building, 'token' | 'name'>;
  room: string;
}

/** The building room that owns a geofence, or null. The geofence itself does not say, so the buildings are asked. */
export async function roomOwnerOf(fence: string): Promise<RoomOwner | null> {
  if (!ROOM_TOKEN.test(fence)) return null;
  const session = thisSession();
  for (let pageNumber = 1, seen = 0; ; pageNumber++) {
    const page = await listBuildings({ pageNumber, pageSize: 100 }, session).catch((err: unknown) => {
      if (isForbiddenError(err)) return null;
      throw err;
    });
    if (!page || typeof page === 'string') return null;
    for (const building of page.results) {
      if (building.publishedVersion === null) continue;
      const rooms = await readRuleRooms(building.token, session);
      if (!rooms) return null;
      const owned = rooms.fences.find(({ fenceToken }) => fenceToken === fence);
      if (owned) return { building, room: owned.roomName };
    }
    seen += page.results.length;
    if (page.results.length === 0 || seen >= (page.pagination.totalRecords ?? 0)) return null;
  }
}
