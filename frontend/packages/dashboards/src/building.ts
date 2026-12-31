// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// One building as the signed-in viewer may see it, for the building widget. The rooms come from
// device-management's buildingView, which answers for the caller's own access: a member limited to some
// customers gets those rooms alone. Nothing of the answer is kept here, so one viewer's rooms can never
// be handed to the next.
//
// Preview: this read and its types may change in a minor release.

import { errorCode, getAuthSessionGeneration, gql, isForbiddenError, type TypedDocument } from '@devicechain/client';

import { matchesSchemaRefusal } from './internal/schema-fallback';
import { DEVICE_NAMES } from './queries';

/** Preview. Rooms are drawn one by one: each outline starts at that room's own corner. */
export interface BuildingRoomView {
  key: string;
  areaToken: string | null;
  outline: { x: number; y: number }[];
  devices: { token: string; position: { x: number; y: number; z: number } | null }[];
}

/** Preview. */
export interface BuildingView {
  name: string;
  positionWithheld: boolean;
  floors: { number: number; rooms: BuildingRoomView[] }[];
}

/**
 * Preview. `unavailable`: gone, not published, or no room of it is visible to this viewer; the server does
 * not say which. `off`: buildings are switched off, told only to a viewer who may read every device.
 * `unsupported`: the server does not serve building views yet. A read that failed rejects.
 */
export type BuildingRead =
  | { status: 'ready'; view: BuildingView; areaNames: ReadonlyMap<string, string>; deviceNames: ReadonlyMap<string, string> }
  | { status: 'unavailable' | 'off' | 'forbidden' | 'unsupported' };

const VIEW = `
  query DashboardBuildingView($token: String!) {
    buildingView(token: $token) {
      name
      positionWithheld
      floors {
        number
        rooms {
          key
          areaToken
          outline { x y }
          devices { token position { x y z } }
        }
      }
    }
  }
` as unknown as TypedDocument<{ buildingView: BuildingView | null }, { token: string }>;

const SWITCHED_ON = `
  query DashboardBuildingsOn($token: String!) {
    buildingsByToken(tokens: [$token]) { token }
  }
` as unknown as TypedDocument<{ buildingsByToken: { token: string }[] }, { token: string }>;

type Named = { token: string; name?: string | null };
const AREA_NAMES = `
  query DashboardAreaNames($tokens: [String!]!) {
    areasByToken(tokens: $tokens) { token name }
  }
` as unknown as TypedDocument<{ areasByToken: Named[] }, { tokens: string[] }>;

const NOT_SERVED = /\bcannot query field ["']buildingView["'] on type ["']Query["']/i;
const LOOKUP = 1000;

/** What these are called. One without an answer, or without a name, goes by its ID. */
async function namesOf(tokens: Iterable<string>, read: (batch: string[]) => Promise<Named[]>): Promise<ReadonlyMap<string, string>> {
  const all = [...new Set(tokens)].sort();
  const batches = Array.from({ length: Math.ceil(all.length / LOOKUP) }, (_, i) => all.slice(i * LOOKUP, (i + 1) * LOOKUP));
  const rows = await Promise.all(batches.map((batch) => read(batch).catch((): Named[] => [])));
  return new Map(rows.flat().map(({ token, name }) => [token, name?.trim() || token]));
}

/** `signal` ends the requests of a read whose answer is no longer wanted. It then rejects, or answers without names. `generation`: the sign-in it is for. */
export async function readBuilding(token: string, { signal, generation = getAuthSessionGeneration() }: { signal?: AbortSignal; generation?: number } = {}): Promise<BuildingRead> {
  const session = { ownsSession: () => getAuthSessionGeneration() === generation, signal };
  let view: BuildingView | null;
  try {
    view = (await gql('device-management', VIEW, { token }, session)).buildingView;
  } catch (err) {
    if (matchesSchemaRefusal(err, NOT_SERVED)) return { status: 'unsupported' };
    if (isForbiddenError(err)) return { status: 'forbidden' };
    throw err;
  }
  if (!view?.floors.length) {
    const off = await gql('device-management', SWITCHED_ON, { token }, session).then(() => false, (err: unknown) => errorCode(err) === 'FEATURE_SWITCHED_OFF');
    return { status: off ? 'off' : 'unavailable' };
  }
  const rooms = view.floors.flatMap((floor) => floor.rooms);
  const [areaNames, deviceNames] = await Promise.all([
    namesOf(rooms.flatMap(({ areaToken }) => areaToken ?? []), async (tokens) => (await gql('device-management', AREA_NAMES, { tokens }, session)).areasByToken),
    namesOf(rooms.flatMap(({ devices }) => devices.map((device) => device.token)), async (tokens) => (await gql('device-management', DEVICE_NAMES, { tokens }, session)).devicesByToken),
  ]);
  return { status: 'ready', view, areaNames, deviceNames };
}
