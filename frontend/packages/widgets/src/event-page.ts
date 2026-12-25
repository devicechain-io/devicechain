// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql, type TypedDocument } from '@devicechain/client';
import type { RangeWindow } from '@devicechain/dashboards';

export const EVENT_PAGE_SIZE = 50;

export interface DeviceEventRow {
  id: string;
  eventType: number;
  occurredTime: string | null;
  source: string;
}

export interface DeviceEventPage {
  results: readonly DeviceEventRow[];
  hasMore: boolean | null;
  endCursor: string | null;
}

export type EventPageReader = (
  request: RangeWindow & { deviceToken: string; after?: string },
  ownsRequest: () => boolean,
) => Promise<DeviceEventPage>;

type EventPageResult = {
  events: Pick<DeviceEventPage, 'results' | 'endCursor'> & { pagination: { hasMore: boolean | null } };
};
type EventPageVariables = {
  criteria: RangeWindow & { deviceToken: string; pageNumber: number; pageSize: number; includeTotal: boolean };
  after?: string;
};
const EVENTS = `
  query DashboardEventPage($criteria: EventSearchCriteria!, $after: String) {
    events(criteria: $criteria, after: $after) {
      results { id eventType occurredTime source }
      pagination { hasMore }
      endCursor
    }
  }
` as unknown as TypedDocument<EventPageResult, EventPageVariables>;

/** Read one page using the viewer's ordinary event-management authorization. */
export const readDeviceEventPage: EventPageReader = async ({ deviceToken, startTime, endTime, after }, ownsRequest) => {
  const start = Date.parse(startTime);
  const end = Date.parse(endTime);
  if (!deviceToken.trim() || !Number.isFinite(start) || !Number.isFinite(end) || start >= end) {
    throw new Error('A device and a time window are required to read events');
  }
  const { events } = await gql('event-management', EVENTS, {
    criteria: { deviceToken, startTime, endTime, pageNumber: 1, pageSize: EVENT_PAGE_SIZE, includeTotal: false },
    after,
  }, { ownsSession: ownsRequest });
  return { results: events.results, hasMore: events.pagination.hasMore, endCursor: events.endCursor };
};
