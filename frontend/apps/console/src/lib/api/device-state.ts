// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations against the device-state service.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/device-state';
import { isForbiddenError } from '@/lib/api/errors';
import { refusedAsUnserved, unservedField, unservedInputField } from '@/lib/api/rolling-upgrade';
import type {
  DeviceStatesByDeviceTokenQuery,
  LatestMeasurementsQuery,
  LatestLocationQuery,
  DroppedMeasurementsQuery,
} from '@/gql/device-state/graphql';

// Public types derived from the generated operation results so they always
// reflect the actual selection set and can never drift from the schema.
export type DeviceState = DeviceStatesByDeviceTokenQuery['deviceStatesByDeviceToken'][number];
export type LatestMeasurement = LatestMeasurementsQuery['latestMeasurements'][number];
export type LatestLocation = NonNullable<LatestLocationQuery['latestLocation']>;
export type DroppedMeasurement = DroppedMeasurementsQuery['droppedMeasurements'][number];

// 🔴 `presenceSource` is not decoration. It discriminates a REPORTED disconnect
// (ASSERTED — a transport told us the device went away) from mere silence (INFERRED —
// nothing has arrived inside the inactivity window). Without it every screen reads
// `active: false` as the former, which is a claim about the DEVICE the platform cannot
// support for an inferred row. lib/presence.ts is the one place that folds the two
// fields into an answer; do not re-derive it from `active` alone. `presenceTime` and
// `sessionId` are the last-applied transition's stamp (when, and under which transport
// session); the device page shows them so asserted and inferred rows can be told apart.
//
// The explanation lives here rather than inside the document because the client preset
// keys its generated lookup tables on the document's LITERAL TEXT — a comment in the
// template is copied verbatim into three generated string keys and ships in the bundle.
const DEVICE_STATES_BY_DEVICE_TOKEN = graphql(`
  query DeviceStatesByDeviceToken($deviceTokens: [String!]!) {
    deviceStatesByDeviceToken(deviceTokens: $deviceTokens) {
      id
      deviceToken
      active
      lastConnectTime
      lastDisconnectTime
      lastActivityTime
      presenceSource
      presenceTime
      sessionId
    }
  }
`);

export async function getDeviceState(deviceToken: string): Promise<DeviceState | null> {
  const data = await gql('device-state', DEVICE_STATES_BY_DEVICE_TOKEN, { deviceTokens: [deviceToken] });
  return data.deviceStatesByDeviceToken[0] ?? null;
}

// getDeviceStates batch-fetches state for several devices at once — used to
// annotate a device list with online/offline status in one round-trip.
export async function getDeviceStates(deviceTokens: string[]): Promise<DeviceState[]> {
  if (deviceTokens.length === 0) return [];
  const data = await gql('device-state', DEVICE_STATES_BY_DEVICE_TOKEN, { deviceTokens });
  return data.deviceStatesByDeviceToken;
}

const LATEST_MEASUREMENTS = graphql(`
  query LatestMeasurements($deviceToken: String!) {
    latestMeasurements(deviceToken: $deviceToken) {
      id
      name
      value
      textValue
      occurredTime
    }
  }
`);

// The same read for a device-state older than text readings, whose validator refuses a document
// that selects textValue. During a rolling upgrade such a pod can answer any request.
const LATEST_MEASUREMENTS_WITHOUT_TEXT = graphql(`
  query LatestMeasurementsWithoutText($deviceToken: String!) {
    latestMeasurements(deviceToken: $deviceToken) {
      id
      name
      value
      occurredTime
    }
  }
`);

const TEXT_VALUE_REFUSAL = [unservedField('LatestMeasurement', 'textValue')];

/**
 * A device's latest readings. `textServed` is false when the device-state that answered is older
 * than text readings: a reading with no value then has text that could not be read yet (it is
 * served once the upgrade completes), not no value at all.
 */
export interface LatestMeasurements {
  readings: LatestMeasurement[];
  textServed: boolean;
}

// getLatestMeasurements returns the current value of every measurement name for a
// device — the live "current readings" projection. Requires state:read.
export async function getLatestMeasurements(deviceToken: string): Promise<LatestMeasurements> {
  try {
    const data = await gql('device-state', LATEST_MEASUREMENTS, { deviceToken });
    return { readings: data.latestMeasurements, textServed: true };
  } catch (err) {
    if (!refusedAsUnserved(err, TEXT_VALUE_REFUSAL)) throw err;
  }
  // Not remembered: the next read asks the full question again, so the panel heals as soon as
  // the upgrade completes.
  const data = await gql('device-state', LATEST_MEASUREMENTS_WITHOUT_TEXT, { deviceToken });
  return {
    readings: data.latestMeasurements.map((m) => ({ ...m, textValue: null })),
    textServed: false,
  };
}

const DROPPED_MEASUREMENTS = graphql(`
  query DroppedMeasurements($deviceToken: String!) {
    droppedMeasurements(deviceToken: $deviceToken) {
      id
      name
      reason
      lastValue
      count
      lastTime
    }
  }
`);

// getDroppedMeasurements returns the measurement keys a device sent that the platform
// discarded while it stored the rest of the message (the drop record). Requires state:read,
// and is visible to the same readers as the device's latest readings.
export async function getDroppedMeasurements(deviceToken: string): Promise<DroppedMeasurement[]> {
  const data = await gql('device-state', DROPPED_MEASUREMENTS, { deviceToken });
  return data.droppedMeasurements;
}

const LATEST_LOCATION = graphql(`
  query LatestLocation($deviceToken: String!) {
    latestLocation(deviceToken: $deviceToken) {
      id
      deviceToken
      latitude
      longitude
      elevation
      accuracy
      speed
      heading
      occurredTime
    }
  }
`);

/**
 * The three distinct answers to "where is this device?", as a value rather than
 * as an exception.
 *
 * 🔴 `forbidden` is not an error case. A device's POSITION is gated on its own
 * `location:read` authority, deliberately absent from the read-only viewer
 * baseline, so an ordinary member who can see all of a device's telemetry is
 * routinely refused here. Folding that into `never-located` would tell the
 * operator the device has no position — a claim about the DEVICE — when the
 * truth is a claim about the CALLER. Folding it into a thrown error would show
 * an outage where the platform is working exactly as designed.
 */
export type LatestLocationResult =
  | { kind: 'located'; location: LatestLocation }
  | { kind: 'never-located' }
  | { kind: 'forbidden' };

/**
 * getLatestLocation returns a device's last-known position — the O(1)
 * projection, not a scan of its history. Requires location:read.
 */
export async function getLatestLocation(deviceToken: string): Promise<LatestLocationResult> {
  try {
    const data = await gql('device-state', LATEST_LOCATION, { deviceToken });
    return data.latestLocation
      ? { kind: 'located', location: data.latestLocation }
      : { kind: 'never-located' };
  } catch (err) {
    // Only a refusal becomes a value; every other failure stays a failure, so a
    // broken service is never dressed up as a permission boundary.
    if (isForbiddenError(err)) return { kind: 'forbidden' };
    throw err;
  }
}

const DEVICE_STATE_COUNT = graphql(`
  query DeviceStateCount($criteria: DeviceStateSearchCriteria!) {
    deviceStates(criteria: $criteria) {
      pagination {
        totalRecords
      }
    }
  }
`);

// countDeviceStates counts the device-state rows whose active flag equals `active`, reading only
// the pagination total of a one-row page. Devices that have never reported have no row and are
// in neither count. Requires state:read.
export async function countDeviceStates(active: boolean): Promise<number | undefined> {
  const data = await gql('device-state', DEVICE_STATE_COUNT, {
    criteria: { pageNumber: 1, pageSize: 1, active },
  });
  return data.deviceStates.pagination.totalRecords ?? undefined;
}

/** Which devices a presence-filtered list keeps: see {@link listDeviceStates}. */
export type PresenceFilter = 'online' | 'offline' | 'disconnected';

/** Thrown when the device-state that answered is older than the disconnected filter. */
export class PresenceFilterUnavailable extends Error {}

const DEVICE_STATES_PAGE = graphql(`
  query DeviceStatesPage($criteria: DeviceStateSearchCriteria!) {
    deviceStates(criteria: $criteria) {
      results {
        deviceToken
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

const PRESENCE_SOURCE_REFUSAL = [unservedInputField('DeviceStateSearchCriteria', 'presenceSource')];

/**
 * One page of the device-state rows matching a presence filter, newest first, with the SERVER's
 * total. Online is active; offline is inactive (silence and reported disconnects alike);
 * disconnected is inactive and ASSERTED, a transport's own report. The filter runs where the
 * rows live, so a page and its total are right at any page. Requires state:read.
 */
export async function listDeviceStates(opts: { pageNumber: number; pageSize: number; presence: PresenceFilter }) {
  const { pageNumber, pageSize, presence } = opts;
  const criteria = {
    pageNumber,
    pageSize,
    active: presence === 'online',
    // Omitted unless asked for, so every other filter still works against an older service.
    ...(presence === 'disconnected' ? { presenceSource: 'ASSERTED' } : {}),
  };
  try {
    const data = await gql('device-state', DEVICE_STATES_PAGE, { criteria });
    return data.deviceStates;
  } catch (err) {
    if (refusedAsUnserved(err, PRESENCE_SOURCE_REFUSAL)) throw new PresenceFilterUnavailable();
    throw err;
  }
}
