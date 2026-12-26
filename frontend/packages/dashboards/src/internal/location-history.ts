// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A device's stored positions in a time range, oldest first. The store answers newest first, a page at
// a time, so a range with more than the bound keeps its NEWEST positions and says it is not whole.

import { gql, type TypedDocument } from '@devicechain/client';

import type { HistoryWindow } from '../history';
import type { LocationSample } from '../types';

export const LOCATION_HISTORY_PAGES = 5;
export const LOCATION_HISTORY_PAGE_SIZE = 1000;

/** A device's positions over a range, oldest first. `truncated`: older ones in the range were left out. */
export interface LocationHistory {
  locations: LocationSample[];
  truncated: boolean;
}

export const LOCATION_HISTORY = `
  query DashboardLocationHistory($criteria: EventSearchCriteria!) {
    locationEvents(criteria: $criteria) {
      results { id deviceToken latitude longitude elevation accuracy speed heading occurredTime }
      pagination { hasMore }
    }
  }
` as unknown as TypedDocument<
  { locationEvents: { results: LocationSample[]; pagination: { hasMore: boolean } } },
  { criteria: { deviceToken: string; startTime: string; endTime: string; pageNumber: number; pageSize: number; includeTotal: boolean } }
>;

export async function readLocationHistory(
  deviceToken: string, { startTime, endTime }: Pick<HistoryWindow, 'startTime' | 'endTime'>,
): Promise<LocationHistory> {
  // By id: a fix stored while the pages are read moves the rest down, and repeats one across them.
  const found = new Map<string, LocationSample>();
  let truncated = true;
  for (let pageNumber = 1; truncated && pageNumber <= LOCATION_HISTORY_PAGES; pageNumber++) {
    const { locationEvents } = await gql('event-management', LOCATION_HISTORY, {
      criteria: { deviceToken, startTime, endTime, pageNumber, pageSize: LOCATION_HISTORY_PAGE_SIZE, includeTotal: false },
    });
    for (const row of locationEvents.results) found.set(row.id, row);
    truncated = locationEvents.pagination.hasMore;
  }
  const at = (row: LocationSample) => Date.parse(row.occurredTime ?? '');
  const locations = [...found.values()].filter((row) => row.deviceToken === deviceToken && !Number.isNaN(at(row)));
  return { locations: locations.sort((a, b) => at(a) - at(b)), truncated };
}
