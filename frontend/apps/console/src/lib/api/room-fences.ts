// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Rooms of a published building that alarm rules can use, each through a geofence the building owns.
// Asked for apart from the plan: where this is switched off the server refuses the question, and the
// plan must still be read.
import { GraphQLRequestError, gql, isForbiddenError } from '@devicechain/client';
import { graphql } from '@/gql/buildings';
import type { PreviewBuildingPublicationQuery, RoomFenceRequest, RoomOwnerQuery, RuleRoomsQuery, ZoneConfirmation } from '@/gql/buildings/graphql';
import { serverErrorCode } from '@/i18n/signInError';
import { sessionOf, type Building, type Session } from './buildings';
import { getGeoFenceKinds } from './geofences';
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
  /** False: switched off here. Rooms already used in rules are still listed, and can only be given up. */
  takesRooms: boolean;
}
export type RoomOwner = NonNullable<RoomOwnerQuery['geoFencesByToken'][number]['roomOwner']>;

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

// Apart from the plan and the draft: a server from before it refuses the question.
const ROOM_RULES = graphql(`
  query RoomRules($token: String!) {
    buildingDraft(token: $token) {
      roomRules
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

// Apart from the geofence itself, which an older server must still show.
const ROOM_OWNER = graphql(`
  query RoomOwner($token: String!) {
    geoFencesByToken(tokens: [$token]) {
      roomOwner {
        buildingToken
        buildingName
        roomName
        floorName
      }
    }
  }
`);

/** Rooms are not taken into rules here, though buildings are on. */
export const isSwitchedOff = (err: unknown) => serverErrorCode(err) === 'FEATURE_SWITCHED_OFF';

/** The local frame moved after the draft was made. The draft has to take its new place before its rooms can be confirmed. */
export const isFrameMoved = (err: unknown) => hasReason(err, 'FRAME_MOVED');
/** The draft has the frame's new place, and the live plan does not yet. */
export const isFrameUnpublished = (err: unknown) => hasReason(err, 'FRAME_NOT_PUBLISHED');
const hasReason = (err: unknown, reason: string) => err instanceof GraphQLRequestError && err.errors?.[0]?.extensions?.reason === reason;

/** A refusal whose reason the server keeps to itself. A geofence that moved on, or a rule that still names it, is one. */
export const isUnexplained = (err: unknown) => err instanceof GraphQLRequestError && err.errors?.[0]?.message === 'building change failed' && !serverErrorCode(err);

async function takesRooms(token: string, fences: readonly RoomFence[], session: Session): Promise<boolean> {
  try {
    return (await gql('device-management', ROOM_RULES, { token }, session)).buildingDraft?.roomRules ?? false;
  } catch (err) {
    if (!refusedAsUnserved(err, [unservedField('BuildingDraft', 'roomRules')])) throw err;
    // An older server serves a list without a room only where rooms are taken. With one, only the kinds of zones tell, and only of their own switch.
    return fences.length === 0 || getGeoFenceKinds().then((kinds) => kinds.includes('PRISM_3D'), () => true);
  }
}

/** Null when rooms cannot be used in rules here: switched off, not served yet, not allowed, or nothing published. */
export async function readRuleRooms(token: string, session: Session): Promise<RuleRooms | null> {
  try {
    const plan = (await gql('device-management', RULE_ROOMS, { token }, session)).publishedBuilding;
    if (!plan) return null;
    return { version: plan.building.publishedVersion!, floors: plan.floors, fences: plan.roomFences, takesRooms: await takesRooms(token, plan.roomFences, session) };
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

/** The published room that owns a geofence, or null: nobody does, or this person is not told. Older servers refuse the question. */
export const roomOwnerOf = async (token: string, signal: AbortSignal): Promise<RoomOwner | null> =>
  (await gql('device-management', ROOM_OWNER, { token }, sessionOf(signal))).geoFencesByToken[0]?.roomOwner ?? null;

/** The room a geofence belongs to now, and the version of the plan that says so. A key alone may be that of a later room. */
export async function roomOfFence(building: string, fence: string, session: Session): Promise<{ version: number | null; roomKey: string | undefined }> {
  const plan = (await gql('device-management', RULE_ROOMS, { token: building }, session)).publishedBuilding;
  return { version: plan?.building.publishedVersion ?? null, roomKey: plan?.roomFences.find((of) => of.fenceToken === fence)?.roomKey };
}
