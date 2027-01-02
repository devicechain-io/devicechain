// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  decodeToken, errorCode, getAuthSessionGeneration, gql, GraphQLRequestError, hasAuthority, isForbiddenError,
  isSchemaSkewError, isScoped, resolveAuthToken, type TypedDocument,
} from '@devicechain/client';

import { matchesSchemaRefusal } from './internal/schema-fallback';

export interface FleetHistoryRequest {
  groupToken: string;
  name: string;
  unit: string;
  intervalSeconds: number;
  maxAgeSeconds: number;
  from: string;
  to: string;
}

export interface FleetHistory {
  calculatedAt: string;
  emptyGroup: boolean;
  points: {
    at: string;
    expected: number;
    count: number;
    stale: number;
    missing: number;
    partial: boolean;
    statistics: Record<'sum' | 'avg' | 'min' | 'max', number> | null;
  }[];
}

const SERIES = `
  query DashboardFleetHistory($groupToken: String!, $name: String!, $unit: String!, $from: String!, $to: String!,
      $intervalSeconds: Int!, $maxAgeSeconds: Int!) {
    fleetMeasurementSeries(groupToken: $groupToken, name: $name, unit: $unit, from: $from, to: $to,
        intervalSeconds: $intervalSeconds, maxAgeSeconds: $maxAgeSeconds) {
      calculatedAt emptyGroup
      points { at expected count stale missing partial statistics { sum avg: average min max } }
    }
  }
` as unknown as TypedDocument<{ fleetMeasurementSeries: FleetHistory | null }, FleetHistoryRequest>;

// The server runs one history read per tenant at a time, so a second chart or viewer is told FLEET_BUSY.
const BUSY_RETRY_MS = [300, 600, 1200, 1400, 1500];

export async function readFleetHistory(request: FleetHistoryRequest, generation: number): Promise<FleetHistory | null> {
  const ownsSession = () => generation === getAuthSessionGeneration();
  const token = await resolveAuthToken();
  if (!ownsSession()) return null;
  const claims = token && decodeToken(token);
  if (!claims || claims.typ !== 'access' || !claims.tenant || !claims.username || claims.agentOrigin || isScoped(claims) ||
      !hasAuthority(claims, 'device:read') || !hasAuthority(claims, 'event:read')) return null;
  for (let attempt = 0; ; attempt++) {
    try {
      const result = await gql('event-management', SERIES, request, { ownsSession });
      return ownsSession() ? result.fleetMeasurementSeries : null;
    } catch (err) {
      if (!ownsSession() || isForbiddenError(err) || (isSchemaSkewError(err) && err.kind === 'unsupported') ||
          matchesSchemaRefusal(err, /^(?:cannot query field|unknown field).*fleetMeasurementSeries/i)) return null;
      if (errorCode(err) !== 'FLEET_BUSY' || attempt >= BUSY_RETRY_MS.length) throw err;
      // Jittered, so charts that collided do not all come back together.
      await new Promise((resolve) => setTimeout(resolve, BUSY_RETRY_MS[attempt] * (0.75 + Math.random() / 2)));
      if (!ownsSession()) return null;
    }
  }
}

// The field exists even when Preview is off. Only an enabled tenant and a human session
// reach grid validation. A blank measurement refuses the probe before any roster or event read.
export async function fleetHistoryAvailable(generation: number): Promise<boolean> {
  const epoch = new Date(0).toISOString();
  try {
    await readFleetHistory({ groupToken: '', name: '', unit: '', from: epoch, to: epoch, intervalSeconds: 60, maxAgeSeconds: 60 }, generation);
    return false;
  } catch (err) {
    return generation === getAuthSessionGeneration() && err instanceof GraphQLRequestError &&
      err.message === 'invalid roster size, measurement name or unit';
  }
}
