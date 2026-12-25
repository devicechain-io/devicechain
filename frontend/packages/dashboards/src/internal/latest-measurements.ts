// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql, type TypedDocument } from '@devicechain/client';

import type { HistoryWindow } from '../history';
import { MAX_ABSOLUTE_SPAN_SECONDS } from '../time-range';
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

export const RAW_MEASUREMENT_ROW_LIMIT = 1000;

// The stored endpoint cannot filter by measurement name. A single newest-first page
// bounds the entire read, and its hasMore flag covers even rows for other names.
export async function readRawMeasurementValues(deviceToken: string, name: string, bounds: Bounds) {
  const start = Date.parse(bounds.startTime);
  const end = Date.parse(bounds.endTime);
  if (!deviceToken.trim() || !name.trim() || !(end > start && end - start <= MAX_ABSOLUTE_SPAN_SECONDS * 1000)) {
    throw new RangeError('A bounded raw measurement read requires a device, a name and a range of up to 31 days');
  }
  const { measurementEvents } = await gql('event-management', STORED, {
    criteria: { ...bounds, deviceToken, pageNumber: 1, pageSize: RAW_MEASUREMENT_ROW_LIMIT, includeTotal: false },
  });
  const { results, pagination } = measurementEvents;
  if (typeof pagination.hasMore !== 'boolean' || results.length > RAW_MEASUREMENT_ROW_LIMIT) {
    throw new Error('Invalid raw measurement page');
  }
  const values = results.flatMap((row) => {
    const at = Date.parse(row.occurredTime ?? '');
    return row.deviceToken === deviceToken && row.name === name && at >= start && at <= end &&
      typeof row.value === 'number' && Number.isFinite(row.value) ? [row.value] : [];
  });
  return { values, truncated: pagination.hasMore };
}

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
