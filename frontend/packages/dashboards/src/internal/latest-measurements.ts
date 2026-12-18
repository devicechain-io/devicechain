// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql, type TypedDocument } from '@devicechain/client';

import type { HistoryWindow } from '../history';
import type { MeasurementSample } from '../types';

const PROJECTED = `
  query DashboardLatestMeasurements($deviceToken: String!) {
    latestMeasurements(deviceToken: $deviceToken) {
      id deviceToken occurredTime name value textValue classifier
    }
  }
` as unknown as TypedDocument<
  { latestMeasurements: Array<Omit<MeasurementSample, 'eventType' | 'classifier'> & { classifier: number | null }> },
  { deviceToken: string }
>;

type Bounds = Pick<HistoryWindow, 'startTime' | 'endTime'>;

/** The bounded historical search ended before it could find every requested reading. */
export class LatestMeasurementPageLimitError extends Error {
  constructor() {
    super('Latest measurement search exceeded its page limit');
    this.name = 'LatestMeasurementPageLimitError';
  }
}

const STORED = `
  query DashboardLatestInPeriod($criteria: EventSearchCriteria!) {
    measurementEvents(criteria: $criteria) {
      results { id deviceToken eventType occurredTime name value textValue classifier }
      pagination { hasMore }
    }
  }
` as unknown as TypedDocument<
  { measurementEvents: { results: MeasurementSample[]; pagination: { hasMore: boolean } } },
  { criteria: Bounds & { deviceToken: string; pageNumber: number; pageSize: number; includeTotal: boolean } }
>;

export async function readLatestMeasurements(
  deviceToken: string,
  measurements: readonly string[],
  bounds?: Bounds,
): Promise<MeasurementSample[]> {
  const names = new Set(measurements);
  if (!bounds) {
    const { latestMeasurements } = await gql('device-state', PROJECTED, { deviceToken });
    return latestMeasurements
      .filter((row) => row.deviceToken === deviceToken && (names.size === 0 || names.has(row.name)))
      .map((row) => ({ ...row, eventType: 2, classifier: row.classifier === null ? null : String(row.classifier) }));
  }

  // The stored query is device- and time-bounded, with no server-side name filter. It
  // comes newest first. Stop when each requested name has a reading or the range ends.
  // Refuse an incomplete search at the page limit instead of treating it as missing data.
  const found = new Map<string, MeasurementSample>();
  for (let pageNumber = 1; pageNumber <= 4; pageNumber++) {
    const { measurementEvents } = await gql('event-management', STORED, {
      criteria: { deviceToken, ...bounds, pageNumber, pageSize: 250, includeTotal: false },
    });
    for (const row of measurementEvents.results) {
      const at = Date.parse(row.occurredTime ?? '');
      if (row.deviceToken !== deviceToken || !(at >= Date.parse(bounds.startTime) && at <= Date.parse(bounds.endTime))) continue;
      if ((names.size === 0 || names.has(row.name)) && !found.has(row.name)) found.set(row.name, row);
    }
    if (!measurementEvents.pagination.hasMore || (names.size > 0 && found.size === names.size)) return [...found.values()];
  }
  throw new LatestMeasurementPageLimitError();
}
