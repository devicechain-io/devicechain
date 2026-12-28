// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations for the ingest-failures view, served by the event-management schema.
//
// The events the platform refused or could not store, newest first: the answer to "why is my
// device's data not showing up". A record is a report, not a queue; listing one never retries it. Replay is
// a separate request, offered only when the instance says it accepts them.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/event-management';
import { refusedAsUnserved, unservedField } from '@/lib/api/rolling-upgrade';
import type {
  FailedEventsQuery,
  FailedEventsQueryVariables,
  FailedEventSummaryQuery,
  ReplayFailedEventsMutation,
  ReplayFailedEventsMutationVariables,
} from '@/gql/event-management/graphql';

export type FailedEvent = FailedEventsQuery['failedEvents']['results'][number];
export type FailedEventReason = FailedEvent['reason'];
export type FailedEventReasonCount = FailedEventSummaryQuery['failedEventSummary'][number];
export type ReplayJob = ReplayFailedEventsMutation['replayFailedEvents'];
export type ReplayInput = ReplayFailedEventsMutationVariables['input'];

const FAILED_EVENTS = graphql(`
  query FailedEvents($criteria: FailedEventSearchCriteria!) {
    failedEvents(criteria: $criteria) {
      results {
        id
        occurredTime
        sourceArea
        reason
        reasonCode
        deviceToken
        eventType
        error
        correlation
        suppressed
        overflow
        payloadStatus
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

/** One page of the tenant's failed events, optionally narrowed by reason, device token and time. */
export async function listFailedEvents(criteria: FailedEventsQueryVariables['criteria']) {
  return (await gql('event-management', FAILED_EVENTS, { criteria })).failedEvents;
}

const FAILED_EVENT_SUMMARY = graphql(`
  query FailedEventSummary($since: String!) {
    failedEventSummary(since: $since) {
      reason
      reasonCode
      records
      suppressed
      devices {
        deviceToken
        records
      }
    }
  }
`);

/** Failures per reason since an instant, with the devices with the most of each. */
export async function getFailedEventSummary(since: string): Promise<FailedEventReasonCount[]> {
  return (await gql('event-management', FAILED_EVENT_SUMMARY, { since })).failedEventSummary;
}

const FAILED_EVENT_COUNT = graphql(`
  query FailedEventCount($deviceToken: String!, $since: String!) {
    failedEventCount(deviceToken: $deviceToken, since: $since)
  }
`);

/** How many events were refused for one claimed device token since an instant. */
export async function getFailedEventCount(deviceToken: string, since: string): Promise<number> {
  return (await gql('event-management', FAILED_EVENT_COUNT, { deviceToken, since })).failedEventCount;
}

const REPLAY_AVAILABLE = graphql(`
  query FailedEventReplayAvailable {
    failedEventReplayAvailable
  }
`);

// A server that predates these fields accepts no replays and lists none.
const REPLAY_REFUSALS = ['failedEventReplayAvailable', 'failedEventReplays'].map((field) => unservedField('Query', field));

/** Whether this instance accepts replays now. */
export async function getReplayAvailable(): Promise<boolean> {
  try {
    return (await gql('event-management', REPLAY_AVAILABLE)).failedEventReplayAvailable;
  } catch (err) {
    if (!refusedAsUnserved(err, REPLAY_REFUSALS)) throw err;
    return false;
  }
}

const REPLAY_FAILED_EVENTS = graphql(`
  mutation ReplayFailedEvents($input: ReplayFailedEventsInput!) {
    replayFailedEvents(input: $input) {
      ...ReplayJob
    }
  }
  fragment ReplayJob on FailedEventReplay {
    id
    dryRun
    truncated
    complete
    counts {
      status
      count
    }
    items {
      failureId
      status
      detailCode
      originalReason
      newReason
    }
  }
`);

/** Previews (dryRun) or submits a replay. Repeating a requestId returns the first job. */
export async function replayFailedEvents(input: ReplayInput): Promise<ReplayJob> {
  return (await gql('event-management', REPLAY_FAILED_EVENTS, { input })).replayFailedEvents;
}

const REPLAY_JOB = graphql(`
  query FailedEventReplay($id: ID!) {
    failedEventReplay(id: $id) {
      ...ReplayJob
    }
  }
`);

/** One stored replay job with its events, or null when it does not exist. */
export async function getReplay(id: string): Promise<ReplayJob | null> {
  return (await gql('event-management', REPLAY_JOB, { id })).failedEventReplay ?? null;
}

const REPLAY_JOBS = graphql(`
  query FailedEventReplays($limit: Int!) {
    failedEventReplays(limit: $limit) {
      id
      createdAt
      requestedBy
      complete
      counts {
        status
        count
      }
    }
  }
`);

/** The tenant's newest replay jobs. */
export async function listReplays(limit = 10) {
  try {
    return (await gql('event-management', REPLAY_JOBS, { limit })).failedEventReplays;
  } catch (err) {
    if (!refusedAsUnserved(err, REPLAY_REFUSALS)) throw err;
    return [];
  }
}
