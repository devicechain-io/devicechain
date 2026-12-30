// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Where devices report they are, placed in the rooms of a building by device-management. The server is
// given the devices to look up, and says itself what it cannot place.
import { gql, isForbiddenError } from '@devicechain/client';
import { graphql } from '@/gql/buildings';
import type { BuildingReportedPositionsQuery } from '@/gql/buildings/graphql';
import type { Session } from './buildings';
import { refusedAsUnserved, unservedField } from './rolling-upgrade';

export type ReportedPosition = NonNullable<BuildingReportedPositionsQuery['buildingReportedPositions']>[number];
export interface ReportedPositions {
  devices: (ReportedPosition & { name: string | null })[];
  asked: number;
  /** How many devices there are to ask about. Those beyond `asked` were left out. */
  total: number;
}

/** The server takes no more in one call. */
const BATCH = 100;
/** Five calls each minute. A building page is no fleet map. */
export const MAX_REPORTED = 5 * BATCH;

const DEVICES = graphql(`
  query DevicesToLocate($criteria: DeviceSearchCriteria!) {
    devices(criteria: $criteria) {
      results {
        token
        name
      }
      pagination {
        totalRecords
      }
    }
  }
`);

const POSITIONS = graphql(`
  query BuildingReportedPositions($token: String!, $deviceTokens: [String!]!) {
    buildingReportedPositions(token: $token, deviceTokens: $deviceTokens) {
      token
      version
      status
      room
      position {
        x
        y
      }
      accuracy
      fixTime
    }
  }
`);

/** `first`: the devices of the plan, asked about before any other. Null when this is not to be had here: switched off, not served yet, or not allowed. */
export async function readReportedPositions(building: string, first: readonly string[], session: Session): Promise<ReportedPositions | null> {
  try {
    const { results, pagination } = (await gql('device-management', DEVICES, { criteria: { pageNumber: 1, pageSize: MAX_REPORTED } }, session)).devices;
    const names = new Map(results.map(({ token, name }) => [token, name ?? null]));
    const all = [...new Set([...first, ...names.keys()])];
    const tokens = all.slice(0, MAX_REPORTED);
    const batches = Array.from({ length: Math.ceil(tokens.length / BATCH) }, (_, i) => tokens.slice(i * BATCH, (i + 1) * BATCH));
    // One that fails fails them all: a part would look like the whole.
    const answers = await Promise.all(batches.map(async (deviceTokens) => (await gql('device-management', POSITIONS, { token: building, deviceTokens }, session)).buildingReportedPositions));
    if (answers.includes(null)) return null;
    return { devices: answers.flatMap((rows) => rows ?? []).map((row) => ({ ...row, name: names.get(row.token) ?? null })), asked: tokens.length, total: Math.max(all.length, pagination.totalRecords ?? 0) };
  } catch (err) {
    if (isForbiddenError(err) || refusedAsUnserved(err, [unservedField('Query', 'buildingReportedPositions'), unservedField('BuildingReportedPosition', 'version')])) return null;
    throw err;
  }
}
