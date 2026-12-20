// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations against the event-management service.
import { gql, GraphQLRequestError, type RequestOptions } from '@devicechain/client';
import { graphql } from '@/gql/event-management';
import type {
  EventsQuery,
  StateChangeEventsQuery,
  CalculatedEventsQuery,
  CalculatedEventsQueryVariables,
  CalculatedMetricBackfillsQuery,
  StartCalculatedMetricBackfillMutationVariables,
} from '@/gql/event-management/graphql';

// Public type derived from the generated operation result so it always reflects
// the actual selection set and can never drift from the schema.
export type DeviceEvent = EventsQuery['events']['results'][number];
export type PresenceTransition = StateChangeEventsQuery['stateChangeEvents']['results'][number];

// An older pod rejects both the new input and selection. Once encountered, keep
// both event lists on the compatible documents for the rest of this session.
let useLegacyEventLists = false;

// Exactly the two validation refusals an older server gives for the new fields: an unknown
// input field and an unknown selection. Any other error that merely names them is not one.
const LEGACY_REFUSALS = [
  /Field "includeTotal" is not defined by type "EventSearchCriteria"/,
  /Cannot query field "hasMore" on type "SearchResultsPagination"/,
];

function isLegacyEventListError(error: unknown): boolean {
  return error instanceof GraphQLRequestError &&
    !!error.errors?.some(({ message }) => LEGACY_REFUSALS.some((refusal) => refusal.test(message)));
}

/** A relationship anchor: events recorded against this entity (asset, area, customer or group). */
export type EventAnchorFilter = { type: string; token: string };

/**
 * An event-history search. Every filter is optional; the device too, so a tenant-wide search
 * is one with no deviceToken. Times are RFC 3339 and inclusive at both ends.
 */
export type EventSearchOptions = {
  pageNumber: number;
  pageSize: number;
  deviceToken?: string;
  eventTypes?: number[];
  startTime?: string;
  endTime?: string;
  anchor?: EventAnchorFilter;
};

const EVENTS = graphql(`
  query Events($criteria: EventSearchCriteria!) {
    events(criteria: $criteria) {
      results {
        id
        deviceToken
        eventType
        occurredTime
        source
      }
      pagination {
        pageStart
        pageEnd
        hasMore
        totalRecords
      }
    }
  }
`);

const EVENTS_LEGACY = graphql(`
  query EventsLegacy($criteria: EventSearchCriteria!) {
    events(criteria: $criteria) {
      results {
        id
        deviceToken
        eventType
        occurredTime
        source
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

const STATE_CHANGE_EVENTS = graphql(`
  query StateChangeEvents($criteria: EventSearchCriteria!) {
    stateChangeEvents(criteria: $criteria) {
      results {
        deviceToken
        occurredTime
        state
        reason
        sessionId
      }
      pagination {
        hasMore
        totalRecords
      }
    }
  }
`);

const STATE_CHANGE_EVENTS_LEGACY = graphql(`
  query StateChangeEventsLegacy($criteria: EventSearchCriteria!) {
    stateChangeEvents(criteria: $criteria) {
      results {
        deviceToken
        occurredTime
        state
        reason
        sessionId
      }
      pagination {
        pageEnd
        totalRecords
      }
    }
  }
`);

// An omitted filter is left out of the criteria rather than sent empty, so a search with no
// type, time or anchor filter is exactly the unfiltered read.
function eventCriteria(opts: EventSearchOptions) {
  const { pageNumber, pageSize, deviceToken, eventTypes, startTime, endTime, anchor } = opts;
  return {
    pageNumber,
    pageSize,
    ...(deviceToken ? { deviceToken } : {}),
    ...(eventTypes && eventTypes.length > 0 ? { eventTypes } : {}),
    ...(startTime ? { startTime } : {}),
    ...(endTime ? { endTime } : {}),
    ...(anchor ? { anchor } : {}),
  };
}

// One page of events, newest first. Count-free: the page says whether another follows
// (hasMore) instead of counting every match, which is what keeps a long history cheap.
export async function listEvents(search: EventSearchOptions, options?: RequestOptions): Promise<EventsQuery['events']> {
  const opts = eventCriteria(search);
  if (!useLegacyEventLists) {
    try {
      return (await gql('event-management', EVENTS, {
        criteria: { ...opts, includeTotal: false },
      }, options)).events;
    } catch (error) {
      if (!isLegacyEventListError(error)) throw error;
      useLegacyEventLists = true;
    }
  }
  const page = (await gql('event-management', EVENTS_LEGACY, { criteria: opts }, options)).events;
  const { pageEnd, totalRecords } = page.pagination;
  return {
    ...page,
    pagination: {
      ...page.pagination,
      hasMore: pageEnd != null && totalRecords != null && pageEnd < totalRecords,
    },
  };
}

// Presence history, newest first. Omit the device to read the tenant's visible history.
// Requires event:read.
export async function listPresenceTransitions(search: EventSearchOptions): Promise<StateChangeEventsQuery['stateChangeEvents']> {
  const opts = eventCriteria(search);
  if (!useLegacyEventLists) {
    try {
      return (await gql('event-management', STATE_CHANGE_EVENTS, {
        criteria: { ...opts, includeTotal: false },
      })).stateChangeEvents;
    } catch (error) {
      if (!isLegacyEventListError(error)) throw error;
      useLegacyEventLists = true;
    }
  }
  const page = (await gql('event-management', STATE_CHANGE_EVENTS_LEGACY, { criteria: opts })).stateChangeEvents;
  const { pageEnd, totalRecords } = page.pagination;
  return {
    ...page,
    pagination: {
      ...page.pagination,
      hasMore: pageEnd != null && totalRecords != null && pageEnd < totalRecords,
    },
  };
}

// ── Draft-formula history preview ─────────────────────────────────────────
// A calculated metric's DRAFT formula evaluated over one device's stored readings. Inputs are
// read back from storage (to inputDecimalPlaces places), so a value can differ from the one
// computed from the device's full-precision reading when it is recorded. Nothing is stored.

const CALCULATED_EVENTS = graphql(`
  query CalculatedEvents(
    $deviceToken: String!
    $expression: String!
    $dataType: String!
    $inputs: [CalculatedInput!]!
    $minValue: Float
    $maxValue: Float
    $constants: [CalculatedConstant!]
    $from: String!
    $to: String!
  ) {
    calculatedEvents(
      deviceToken: $deviceToken
      expression: $expression
      dataType: $dataType
      inputs: $inputs
      minValue: $minValue
      maxValue: $maxValue
      constants: $constants
      from: $from
      to: $to
    ) {
      samples {
        occurredTime
        eventId
        inputs {
          key
          value
        }
        value
        skippedReason
      }
      computed
      skipped {
        reason
        count
      }
      inputDecimalPlaces
    }
  }
`);

export type CalculatedEventsResult = CalculatedEventsQuery['calculatedEvents'];

/** Evaluates a draft formula over a device's stored readings in [from, to]. Stores nothing. */
export async function calculatedEvents(vars: CalculatedEventsQueryVariables): Promise<CalculatedEventsResult> {
  const data = await gql('event-management', CALCULATED_EVENTS, vars);
  return data.calculatedEvents;
}

// Calculated-metric backfill: fills calculated metrics for stored readings that have none.

export type CalculatedMetricBackfillJob = CalculatedMetricBackfillsQuery['calculatedMetricBackfills']['nodes'][number];

const START_BACKFILL = graphql(`
  mutation StartCalculatedMetricBackfill($input: CalculatedMetricBackfillInput!) {
    startCalculatedMetricBackfill(input: $input) {
      token
      status
    }
  }
`);

/** Queues a backfill job and returns its token. Throws UNAVAILABLE when the worker is off. */
export async function startCalculatedMetricBackfill(
  input: StartCalculatedMetricBackfillMutationVariables['input'],
): Promise<string> {
  const data = await gql('event-management', START_BACKFILL, { input });
  return data.startCalculatedMetricBackfill.token;
}

const BACKFILL_AVAILABILITY = graphql(`
  query CalculatedMetricBackfillAvailability {
    calculatedMetricBackfillAvailability {
      available
      reason
    }
  }
`);

/**
 * Whether this instance can run a backfill at all. When it cannot, reason is the same text a
 * refused start (UNAVAILABLE) would carry. Asked once, up front, so the control can be disabled
 * before anyone presses it.
 */
export async function getCalculatedMetricBackfillAvailability(): Promise<{ available: boolean; reason: string | null }> {
  const data = await gql('event-management', BACKFILL_AVAILABILITY);
  const a = data.calculatedMetricBackfillAvailability;
  return { available: a.available, reason: a.reason ?? null };
}

const CANCEL_BACKFILL = graphql(`
  mutation CancelCalculatedMetricBackfill($token: String!) {
    cancelCalculatedMetricBackfill(token: $token) {
      token
      status
      cancelRequestedAt
    }
  }
`);

export async function cancelCalculatedMetricBackfill(token: string): Promise<void> {
  await gql('event-management', CANCEL_BACKFILL, { token });
}

const BACKFILLS = graphql(`
  query CalculatedMetricBackfills($profileToken: String, $first: Int) {
    calculatedMetricBackfills(profileToken: $profileToken, first: $first) {
      nodes {
        token
        status
        profileToken
        profileVersion
        metricKeys
        warnings
        from
        to
        devicesTotal
        devicesDone
        progress
        samples
        computed
        written
        alreadyPresent
        windowsCompressed
        windowsBeyondRetention
        windowsRefreshed
        skipped {
          reason
          count
        }
        storedInputPrecision
        failure
        createdAt
        createdBy
        startedAt
        finishedAt
        cancelRequestedAt
      }
      nextCursor
    }
  }
`);

/** The newest backfill jobs of a profile, newest first. */
export async function listCalculatedMetricBackfills(
  profileToken: string,
  first = 20,
): Promise<CalculatedMetricBackfillJob[]> {
  const data = await gql('event-management', BACKFILLS, { profileToken, first });
  return data.calculatedMetricBackfills.nodes;
}

// ── Hourly reading counts ─────────────────────────────────────────────────
// How many stored readings carry one metric name per hour, tenant-wide. Served from the
// one-minute rollups, so the start bound is honoured to the minute.

const HOURLY_COUNTS = graphql(`
  query HourlyMeasurementCounts($criteria: MeasurementAggregationCriteria!) {
    bucketedMeasurements(criteria: $criteria) {
      bucketStart
      count
    }
  }
`);

export type HourlyCount = { bucketStart: string; count: number };

/** Hourly counts of readings named `name`, from `startTime` (inclusive, to the minute) up to now. */
export async function getHourlyCounts(name: string, startTime: Date): Promise<HourlyCount[]> {
  const data = await gql('event-management', HOURLY_COUNTS, {
    criteria: { name, startTime: startTime.toISOString(), intervalSeconds: 3600 },
  });
  return data.bucketedMeasurements;
}

const DEVICE_READING_TRENDS = graphql(`
  query DeviceReadingTrends($criteria: MeasurementAggregationCriteria!) {
    bucketedMeasurements(criteria: $criteria) {
      name
      bucketStart
      avg
    }
  }
`);

export const DEVICE_TREND_HOURS = 6;
export const DEVICE_TREND_BUCKET_SECONDS = 900;

export async function getDeviceReadingTrends(deviceToken: string, now: number) {
  const data = await gql('event-management', DEVICE_READING_TRENDS, {
    criteria: {
      deviceToken,
      startTime: new Date(now - DEVICE_TREND_HOURS * 3600000).toISOString(),
      endTime: new Date(now).toISOString(),
      intervalSeconds: DEVICE_TREND_BUCKET_SECONDS,
    },
  });
  return data.bucketedMeasurements;
}
