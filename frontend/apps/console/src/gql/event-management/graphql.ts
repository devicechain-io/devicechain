/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** One device constant a draft calculated-metric formula reads as `device.name`. */
export type CalculatedConstant = {
  /** The constant's name, as the formula spells it after `device.`. */
  key: string;
  /** The number the device's metadata holds under that name, as text such as `1.02`. */
  value: string;
};

/** One input a draft calculated-metric formula reads: a measured metric's key and data type. */
export type CalculatedInput = {
  /** The measured metric's data type: DOUBLE, INT or BOOLEAN. */
  dataType: string;
  /** The measured metric's key, as readings and the formula name it. */
  key: string;
};

/** What to fill. */
export type CalculatedMetricBackfillInput = {
  /** Only these devices, at most 1000; omit to fill every device of the profile. */
  deviceTokens?: Array<string> | null | undefined;
  /** Start of the range, an RFC 3339 timestamp. Not older than retention allows. */
  from: string;
  /**
   * The calculated metrics to fill. Omit to fill the metrics that are new in the version, those
   * its previous published version did not calculate; a version with none then needs them named.
   * A metric whose formula changed since an earlier version may be named, and is flagged in
   * warnings. Naming a metric that uses a window average refuses the request. The default
   * selection skips these metrics with a warning and requires at least one metric it can fill.
   */
  metricKeys?: Array<string> | null | undefined;
  /** The token of the device profile. */
  profileToken: string;
  /** End of the range, an RFC 3339 timestamp, not in the future; after from, by at most 90 days. */
  to: string;
  /** The published version to fill; omit for the active version. A draft is not a version. */
  version?: number | null | undefined;
};

/**
 * Where a calculated-metric backfill job stands. QUEUED and RUNNING are active; a tenant may have
 * one active job. SUCCEEDED, CANCELLED and FAILED are final.
 */
export type CalculatedMetricBackfillStatus =
  /** Cancelled. Rows already written stay. */
  | 'CANCELLED'
  /** Stopped on an error, named in failure. Rows already written stay; start a new job to resume. */
  | 'FAILED'
  /** Accepted and waiting for the worker. */
  | 'QUEUED'
  /** The worker is filling it. */
  | 'RUNNING'
  /** Every device and window was filled or skipped, and the rollup was refreshed. */
  | 'SUCCEEDED';

/** Preview. Inclusive heights above the frame origin in metres. */
export type DwellBandInput = {
  /** Upper height, greater than minZ. */
  maxZ: number;
  /** Lower height. */
  minZ: number;
};

/** A relationship anchor to filter events by: events recorded against this entity. */
export type EventAnchor = {
  /** Token of the entity, unique within the tenant. */
  token: string;
  /** Entity class: one of device, asset, area, customer or group. Any other value is an error. */
  type: string;
};

/**
 * Filters and paging for event searches. All supplied filters must match. Results are newest first
 * by occurred time.
 */
export type EventSearchCriteria = {
  /** Only events recorded against this entity. */
  anchor?: EventAnchor | null | undefined;
  /** Only events from this device. */
  deviceToken?: string | null | undefined;
  /**
   * Only events that occurred at or before this instant (inclusive), as an RFC 3339 timestamp.
   * Omit for no upper bound. A value that is not RFC 3339 is an error.
   */
  endTime?: string | null | undefined;
  /**
   * Only events of these types, as integers (0 new relationship, 1 location, 2 measurement, 3
   * alert, 4 state change, 5 command invocation, 6 command response). An empty list applies no
   * type filter.
   */
  eventTypes?: Array<number> | null | undefined;
  /**
   * Omitted or true: totalRecords is the exact count of matching events (the default).
   * False: no count is run, totalRecords is null, pageStart/pageEnd describe the rows
   * returned, and hasMore says whether another page follows. Use false for large histories.
   * An empty count-free page has pageEnd = pageStart - 1 and hasMore false.
   */
  includeTotal?: boolean | null | undefined;
  /**
   * Page to return in page-number mode, starting at 1. Values below 1 are treated as 1.
   * stateChangeEvents ignores this value when after is supplied.
   */
  pageNumber: number;
  /** Results per page. Values below 1 become 100; values above 1000 are capped at 1000. */
  pageSize: number;
  /**
   * Only events that occurred at or after this instant (inclusive), as an RFC 3339 timestamp.
   * Omit for no lower bound. A value that is not RFC 3339 is an error.
   */
  startTime?: string | null | undefined;
};

/**
 * Whether the original event behind a failure record is still held on the platform's failure stream.
 * The stream keeps records for a bounded time, the same bound that rolls its oldest records off
 * unread, so a held original turns EXPIRED sooner or later; a record that is EXPIRED stays listed
 * here and says so, rather than reading as an error or as empty. This API never returns the
 * original, in any state.
 */
export type FailedEventPayloadStatus =
  /** The stream still holds the original. */
  | 'AVAILABLE'
  /** The stream has discarded the original to make room; only this summary remains. */
  | 'EXPIRED'
  /** The record never held an original (the platform could not read the message and kept nothing of it, or this is the overflow row); it will not become AVAILABLE or EXPIRED. */
  | 'NOT_RETAINED'
  /** The stream could not be asked just now. None of the above is claimed. */
  | 'UNKNOWN';

/**
 * Why the platform refused an event or could not store it. UNKNOWN is a reason this version of the
 * API does not name: either none was given, or a newer part of the platform wrote one, and then
 * reasonCode carries its number. A reason is never reported as a different one.
 */
export type FailedEventReason =
  /** A platform service the event needed could not be reached, or storing the event failed. */
  | 'API_CALL_FAILED'
  /** A payload decoder refused an integration's uplink; the start of the error text names why (for example no_section or invalid_output). */
  | 'DECODE_FAILED'
  /** The device exists and an operator has disabled it. */
  | 'DEVICE_DISABLED'
  /** No device has the token the sender named. */
  | 'DEVICE_NOT_FOUND'
  /** An integration's event named a device that no longer holds the alias it was resolved from. */
  | 'INTEGRATION_ALIAS_MISMATCH'
  /** The message could not be read, or a value in it was refused. */
  | 'INVALID'
  /** A gateway published for a device that is not assigned to it, or that does not exist. */
  | 'NOT_GATEWAY_CHILD'
  /** The credential the device presented was missing or wrong. */
  | 'UNAUTHENTICATED'
  /** No reason, or one this version does not name; see reasonCode. */
  | 'UNKNOWN';

/** Preview. The outcome of one failed event in a replay. */
export type FailedEventReplayStatus =
  /** An event with the same identity was already stored, so nothing new was written. */
  | 'DUPLICATE'
  /** The failure is not one the platform can replay. */
  | 'NOT_REPLAYABLE'
  /** The original event is no longer held on the failure stream. */
  | 'PAYLOAD_GONE'
  /** Accepted and waiting to be replayed. */
  | 'PENDING'
  /** The event was replayed and stored. */
  | 'REPLAYED'
  /** The event was replayed and failed again. */
  | 'STILL_FAILING'
  /** The replay path could not be reached, so the event was not replayed. */
  | 'UNAVAILABLE'
  /** A dry run found the event eligible for replay. */
  | 'WOULD_REPLAY';

/** Filters and paging for the failed-event list. All supplied filters must match. */
export type FailedEventSearchCriteria = {
  /**
   * Only failures for this device token, as the sender named it (a token longer than 128 bytes
   * is matched as the platform stored it, cut to 128). The overflow row has no token and cannot be
   * filtered for: "*" is refused with INVALID_VALUE.
   */
  deviceToken?: string | null | undefined;
  /** Page to return, starting at 1; values below 1 are treated as 1. */
  pageNumber: number;
  /** Results per page. Values below 1 become 100; values above 100 are capped at 100. */
  pageSize: number;
  /** Only failures for this reason. UNKNOWN selects every reason this version does not name. */
  reason?: FailedEventReason | null | undefined;
  /**
   * Only failures recorded at or after this instant, an RFC 3339 timestamp. Defaults to, and is
   * capped at, 31 days ago.
   */
  since?: string | null | undefined;
  /** Only failures recorded at or before this instant, an RFC 3339 timestamp. */
  until?: string | null | undefined;
};

/**
 * Filters for a server-side, time-bucketed measurement aggregation. The device, event type, time
 * range and anchor filters work as in EventSearchCriteria, with an added filter on measurement
 * name. startTime is required; a range that would produce more than 10,000 buckets, or a
 * result of more than 50,000 rows (one per bucket per measurement name), is refused with
 * LIMIT_EXCEEDED, so narrow the range, filter on a name or widen intervalSeconds.
 */
export type MeasurementAggregationCriteria = {
  /**
   * Only measurements recorded against this entity. Anchored aggregations are computed from the
   * individual readings.
   */
  anchor?: EventAnchor | null | undefined;
  /** Only measurements from this device. */
  deviceToken?: string | null | undefined;
  /**
   * Only readings that occurred at or before this instant, as an RFC 3339 timestamp. Omit to use
   * the current time. Must not be before startTime. When the aggregation is served from one-minute summaries (see intervalSeconds)
   * the bound is applied at whole-minute granularity, so readings later in the same minute are
   * included.
   */
  endTime?: string | null | undefined;
  /**
   * Only readings whose event type is in this list, as integers. An empty list applies no type
   * filter.
   */
  eventTypes?: Array<number> | null | undefined;
  /**
   * Width of each time bucket in seconds; must be 1 or more (smaller is an error). A width that
   * is a multiple of 60 without an anchor filter is normally served from pre-computed one-minute
   * summaries (an operator setting can turn that off); any other width is computed from the
   * individual readings. Bucket boundaries are fixed instants shared by every query of the same width, not aligned to startTime.
   */
  intervalSeconds: number;
  /** Only measurements with this name. Omit to aggregate every measurement name separately. */
  name?: string | null | undefined;
  /**
   * Only readings that occurred at or after this instant, as an RFC 3339 timestamp. Required;
   * omitting it is an error. When the aggregation is served from one-minute summaries (see intervalSeconds)
   * the bound is applied at whole-minute granularity, so readings earlier in the same minute are
   * included.
   */
  startTime?: string | null | undefined;
};

/** Preview: may change in a minor release. Delivery change. */
export type ParquetAction =
  /** Preview: may change in a minor release. Stop capture and discard pending work after restore or when a run is on HOLD in ACTIVE, PAUSED or DRAINING. Published files and receipts remain. */
  | 'ABANDON'
  /** Preview: may change in a minor release. Start coverage with the tested destination. */
  | 'ENABLE'
  /** Preview: may change in a minor release. Suspend delivery while capturing readings. */
  | 'PAUSE'
  /** Preview: may change in a minor release. Resume paused delivery, or retry a held run at once in ACTIVE, PAUSED or DRAINING. */
  | 'RESUME'
  /** Preview: may change in a minor release. End coverage and drain pending readings. A held run blocks draining until RESUME or ABANDON. */
  | 'STOP';

/** Preview: may change in a minor release. Write-only storage credentials. */
export type ParquetCredentialInput = {
  /** Preview: may change in a minor release. Access key identifier. */
  accessKeyId: string;
  /** Preview: may change in a minor release. Secret access key. */
  secretAccessKey: string;
};

/** Preview: may change in a minor release. UTC publication cadence. */
export type ParquetSchedule =
  /** Preview: may change in a minor release. Every day. */
  | 'DAILY'
  /** Preview: may change in a minor release. Every hour. */
  | 'HOURLY';

/** Preview: may change in a minor release. Object storage destination. */
export type ParquetTargetInput = {
  /** Preview: may change in a minor release. Storage bucket. */
  bucket: string;
  /** Preview: may change in a minor release. Allowed HTTPS origin. */
  endpoint: string;
  /** Preview: may change in a minor release. Signing region. */
  region: string;
};

/**
 * Preview. Where a local coordinate frame sits. Copy the numbers from a device-management LocalFrame or
 * one of its revisions.
 */
export type PathFrameInput = {
  /** Height of the origin in metres above the WGS84 ellipsoid. */
  elevationMeters: number;
  /** Latitude of the origin, WGS84 decimal degrees. */
  latitude: number;
  /** Longitude of the origin, WGS84 decimal degrees. */
  longitude: number;
  /** Compass heading of the y axis, 0 up to but not including 360. Omitted means 0. */
  yawDegrees?: number | null | undefined;
};

/** Preview. Selects failed events to recover. At least one selector is required, and all supplied selectors intersect. */
export type ReplayFailedEventsInput = {
  /** Preview. Only failed events for this device token are selected. */
  deviceToken?: string | null | undefined;
  /** Preview. When true, reports what would be replayed without writing events or queueing a job. Each dry run consumes a durable per-tenant allowance. */
  dryRun?: boolean | null | undefined;
  /** Preview. Only these failure ids are selected. At most 100, duplicates are ignored. */
  ids?: Array<string | number> | null | undefined;
  /** Preview. The most events to select, from 1 to 100. */
  limit?: number | null | undefined;
  /** Preview. Only failed events with this reason are selected. */
  reason?: FailedEventReason | null | undefined;
  /** Required for live submissions. Reusing it with the same selectors returns the original job. */
  requestId?: string | number | null | undefined;
  /** Preview. Only failed events recorded at or after this RFC 3339 instant are selected. Must not be later than until. */
  since?: string | null | undefined;
  /** Preview. Only failed events recorded by this service area (for example device-management) are selected. */
  sourceArea?: string | null | undefined;
  /** Preview. Only failed events recorded at or before this RFC 3339 instant are selected. Must not be earlier than since. */
  until?: string | null | undefined;
};

export type EventsQueryVariables = Exact<{
  criteria: EventSearchCriteria;
}>;


export type EventsQuery = { events: { results: Array<{ id: string, deviceToken: string, eventType: number, occurredTime: string | null, source: string }>, pagination: { pageStart: number | null, pageEnd: number | null, hasMore: boolean | null, totalRecords: number | null } } };

export type EventsLegacyQueryVariables = Exact<{
  criteria: EventSearchCriteria;
}>;


export type EventsLegacyQuery = { events: { results: Array<{ id: string, deviceToken: string, eventType: number, occurredTime: string | null, source: string }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type StateChangeEventsQueryVariables = Exact<{
  criteria: EventSearchCriteria;
}>;


export type StateChangeEventsQuery = { stateChangeEvents: { results: Array<{ deviceToken: string, occurredTime: string | null, state: string, reason: string | null, sessionId: string }>, pagination: { hasMore: boolean | null, totalRecords: number | null } } };

export type StateChangeEventsLegacyQueryVariables = Exact<{
  criteria: EventSearchCriteria;
}>;


export type StateChangeEventsLegacyQuery = { stateChangeEvents: { results: Array<{ deviceToken: string, occurredTime: string | null, state: string, reason: string | null, sessionId: string }>, pagination: { pageEnd: number | null, totalRecords: number | null } } };

export type CalculatedEventsQueryVariables = Exact<{
  deviceToken: string;
  expression: string;
  dataType: string;
  inputs: Array<CalculatedInput> | CalculatedInput;
  minValue?: number | null | undefined;
  maxValue?: number | null | undefined;
  constants?: Array<CalculatedConstant> | CalculatedConstant | null | undefined;
  from: string;
  to: string;
}>;


export type CalculatedEventsQuery = { calculatedEvents: { computed: number, inputDecimalPlaces: number, samples: Array<{ occurredTime: string, eventId: string, value: string | null, skippedReason: string | null, inputs: Array<{ key: string, value: string }> }>, skipped: Array<{ reason: string, count: number }> } };

export type CalculatedWindowEventsQueryVariables = Exact<{
  deviceToken: string;
  expression: string;
  dataType: string;
  inputs: Array<CalculatedInput> | CalculatedInput;
  minValue?: number | null | undefined;
  maxValue?: number | null | undefined;
  constants?: Array<CalculatedConstant> | CalculatedConstant | null | undefined;
  from: string;
  to: string;
}>;


export type CalculatedWindowEventsQuery = { calculatedEvents: { computed: number, inputDecimalPlaces: number, windowEstimate: string | null, samples: Array<{ occurredTime: string, eventId: string, value: string | null, skippedReason: string | null, inputs: Array<{ key: string, value: string }> }>, skipped: Array<{ reason: string, count: number }> } };

export type StartCalculatedMetricBackfillMutationVariables = Exact<{
  input: CalculatedMetricBackfillInput;
}>;


export type StartCalculatedMetricBackfillMutation = { startCalculatedMetricBackfill: { token: string, status: CalculatedMetricBackfillStatus } };

export type CalculatedMetricBackfillAvailabilityQueryVariables = Exact<{ [key: string]: never; }>;


export type CalculatedMetricBackfillAvailabilityQuery = { calculatedMetricBackfillAvailability: { available: boolean, reason: string | null } };

export type CancelCalculatedMetricBackfillMutationVariables = Exact<{
  token: string;
}>;


export type CancelCalculatedMetricBackfillMutation = { cancelCalculatedMetricBackfill: { token: string, status: CalculatedMetricBackfillStatus, cancelRequestedAt: string | null } };

export type CalculatedMetricBackfillsQueryVariables = Exact<{
  profileToken?: string | null | undefined;
  first?: number | null | undefined;
}>;


export type CalculatedMetricBackfillsQuery = { calculatedMetricBackfills: { nextCursor: string | null, nodes: Array<{ token: string, status: CalculatedMetricBackfillStatus, profileToken: string, profileVersion: number, metricKeys: Array<string>, warnings: Array<string>, from: string, to: string, devicesTotal: number | null, devicesDone: number, progress: number | null, samples: number, computed: number, written: number, alreadyPresent: number, windowsCompressed: number, windowsBeyondRetention: number, windowsRefreshed: number, storedInputPrecision: string, failure: string | null, createdAt: string, createdBy: string | null, startedAt: string | null, finishedAt: string | null, cancelRequestedAt: string | null, skipped: Array<{ reason: string, count: number }> }> } };

export type HourlyMeasurementCountsQueryVariables = Exact<{
  criteria: MeasurementAggregationCriteria;
}>;


export type HourlyMeasurementCountsQuery = { bucketedMeasurements: Array<{ bucketStart: string, count: number }> };

export type DeviceReadingTrendsQueryVariables = Exact<{
  criteria: MeasurementAggregationCriteria;
}>;


export type DeviceReadingTrendsQuery = { bucketedMeasurements: Array<{ name: string, bucketStart: string, avg: number | null }> };

export type FailedEventsQueryVariables = Exact<{
  criteria: FailedEventSearchCriteria;
}>;


export type FailedEventsQuery = { failedEvents: { results: Array<{ id: string, occurredTime: string, sourceArea: string, reason: FailedEventReason, reasonCode: number, deviceToken: string | null, eventType: number | null, error: string, correlation: string, suppressed: number, overflow: boolean, payloadStatus: FailedEventPayloadStatus }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type FailedEventSummaryQueryVariables = Exact<{
  since: string;
}>;


export type FailedEventSummaryQuery = { failedEventSummary: Array<{ reason: FailedEventReason, reasonCode: number, records: number, suppressed: number, devices: Array<{ deviceToken: string, records: number }> }> };

export type FailedEventCountQueryVariables = Exact<{
  deviceToken: string;
  since: string;
}>;


export type FailedEventCountQuery = { failedEventCount: number };

export type FailedEventReplayAvailableQueryVariables = Exact<{ [key: string]: never; }>;


export type FailedEventReplayAvailableQuery = { failedEventReplayAvailable: boolean };

export type ReplayFailedEventsMutationVariables = Exact<{
  input: ReplayFailedEventsInput;
}>;


export type ReplayFailedEventsMutation = { replayFailedEvents: { id: string | null, dryRun: boolean, truncated: boolean, complete: boolean, counts: Array<{ status: FailedEventReplayStatus, count: number }>, items: Array<{ failureId: string, status: FailedEventReplayStatus, detailCode: string, originalReason: FailedEventReason | null, newReason: FailedEventReason | null }> } };

export type ReplayJobFragment = { id: string | null, dryRun: boolean, truncated: boolean, complete: boolean, counts: Array<{ status: FailedEventReplayStatus, count: number }>, items: Array<{ failureId: string, status: FailedEventReplayStatus, detailCode: string, originalReason: FailedEventReason | null, newReason: FailedEventReason | null }> };

export type FailedEventReplayQueryVariables = Exact<{
  id: string | number;
}>;


export type FailedEventReplayQuery = { failedEventReplay: { id: string | null, dryRun: boolean, truncated: boolean, complete: boolean, counts: Array<{ status: FailedEventReplayStatus, count: number }>, items: Array<{ failureId: string, status: FailedEventReplayStatus, detailCode: string, originalReason: FailedEventReason | null, newReason: FailedEventReason | null }> } | null };

export type FailedEventReplaysQueryVariables = Exact<{
  limit: number;
}>;


export type FailedEventReplaysQuery = { failedEventReplays: Array<{ id: string, createdAt: string, requestedBy: string, complete: boolean, counts: Array<{ status: FailedEventReplayStatus, count: number }> }> };

export type LocalDwellGridQueryVariables = Exact<{
  deviceTokens: Array<string> | string;
  startTime: string;
  endTime: string;
  frame: PathFrameInput;
  minX: number;
  maxX: number;
  minY: number;
  maxY: number;
  cellSize: number;
  band: DwellBandInput;
}>;


export type LocalDwellGridQuery = { localDwellGrid: { creditedSeconds: number, coverage: number, cells: Array<{ x: number, y: number, deviceSeconds: number }>, excluded: { unsupported: number, longGap: number, invalidFix: number, outsideXY: number, outsideZ: number } } };

export type ParquetAvailableQueryVariables = Exact<{ [key: string]: never; }>;


export type ParquetAvailableQuery = { parquetExport: { available: boolean } };

export type ParquetExportQueryVariables = Exact<{
  after?: string | null | undefined;
  withGaps: boolean;
  gapAfter?: string | null | undefined;
}>;


export type ParquetExportQuery = { parquetExport: { available: boolean, expected: string, state: string, schedule: string | null, holdReason: string | null, target: { endpoint: string, region: string, bucket: string, credentialConfigured: boolean, tested: boolean } | null, runs: { nextCursor: string | null, nodes: Array<{ cycle: string, state: string, finishedAt: string | null, readings: number, published: number, missing: number, rootKey: string | null, gaps?: { nextCursor: string | null, nodes: Array<{ earliest: string, latest: string, expected: number, missing: number }> } }> } } };

export type SaveParquetDestinationMutationVariables = Exact<{
  expected: string;
  target: ParquetTargetInput;
  credential: ParquetCredentialInput;
}>;


export type SaveParquetDestinationMutation = { saveParquetDestination: { expected: string } };

export type TestParquetDestinationMutationVariables = Exact<{
  expected: string;
}>;


export type TestParquetDestinationMutation = { testParquetDestination: { result: string } };

export type SetParquetExportMutationVariables = Exact<{
  expected: string;
  action: ParquetAction;
  schedule?: ParquetSchedule | null | undefined;
}>;


export type SetParquetExportMutation = { setParquetExport: { expected: string } };

export class TypedDocumentString<TResult, TVariables>
  extends String
  implements DocumentTypeDecoration<TResult, TVariables>
{
  __apiType?: NonNullable<DocumentTypeDecoration<TResult, TVariables>['__apiType']>;
  private value: string;
  public __meta__?: Record<string, any> | undefined;

  constructor(value: string, __meta__?: Record<string, any> | undefined) {
    super(value);
    this.value = value;
    this.__meta__ = __meta__;
  }

  override toString(): string & DocumentTypeDecoration<TResult, TVariables> {
    return this.value;
  }
}
export const ReplayJobFragmentDoc = new TypedDocumentString(`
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
    `, {"fragmentName":"ReplayJob"}) as unknown as TypedDocumentString<ReplayJobFragment, unknown>;
export const EventsDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<EventsQuery, EventsQueryVariables>;
export const EventsLegacyDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<EventsLegacyQuery, EventsLegacyQueryVariables>;
export const StateChangeEventsDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<StateChangeEventsQuery, StateChangeEventsQueryVariables>;
export const StateChangeEventsLegacyDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<StateChangeEventsLegacyQuery, StateChangeEventsLegacyQueryVariables>;
export const CalculatedEventsDocument = new TypedDocumentString(`
    query CalculatedEvents($deviceToken: String!, $expression: String!, $dataType: String!, $inputs: [CalculatedInput!]!, $minValue: Float, $maxValue: Float, $constants: [CalculatedConstant!], $from: String!, $to: String!) {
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
    `) as unknown as TypedDocumentString<CalculatedEventsQuery, CalculatedEventsQueryVariables>;
export const CalculatedWindowEventsDocument = new TypedDocumentString(`
    query CalculatedWindowEvents($deviceToken: String!, $expression: String!, $dataType: String!, $inputs: [CalculatedInput!]!, $minValue: Float, $maxValue: Float, $constants: [CalculatedConstant!], $from: String!, $to: String!) {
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
    windowEstimate
  }
}
    `) as unknown as TypedDocumentString<CalculatedWindowEventsQuery, CalculatedWindowEventsQueryVariables>;
export const StartCalculatedMetricBackfillDocument = new TypedDocumentString(`
    mutation StartCalculatedMetricBackfill($input: CalculatedMetricBackfillInput!) {
  startCalculatedMetricBackfill(input: $input) {
    token
    status
  }
}
    `) as unknown as TypedDocumentString<StartCalculatedMetricBackfillMutation, StartCalculatedMetricBackfillMutationVariables>;
export const CalculatedMetricBackfillAvailabilityDocument = new TypedDocumentString(`
    query CalculatedMetricBackfillAvailability {
  calculatedMetricBackfillAvailability {
    available
    reason
  }
}
    `) as unknown as TypedDocumentString<CalculatedMetricBackfillAvailabilityQuery, CalculatedMetricBackfillAvailabilityQueryVariables>;
export const CancelCalculatedMetricBackfillDocument = new TypedDocumentString(`
    mutation CancelCalculatedMetricBackfill($token: String!) {
  cancelCalculatedMetricBackfill(token: $token) {
    token
    status
    cancelRequestedAt
  }
}
    `) as unknown as TypedDocumentString<CancelCalculatedMetricBackfillMutation, CancelCalculatedMetricBackfillMutationVariables>;
export const CalculatedMetricBackfillsDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<CalculatedMetricBackfillsQuery, CalculatedMetricBackfillsQueryVariables>;
export const HourlyMeasurementCountsDocument = new TypedDocumentString(`
    query HourlyMeasurementCounts($criteria: MeasurementAggregationCriteria!) {
  bucketedMeasurements(criteria: $criteria) {
    bucketStart
    count
  }
}
    `) as unknown as TypedDocumentString<HourlyMeasurementCountsQuery, HourlyMeasurementCountsQueryVariables>;
export const DeviceReadingTrendsDocument = new TypedDocumentString(`
    query DeviceReadingTrends($criteria: MeasurementAggregationCriteria!) {
  bucketedMeasurements(criteria: $criteria) {
    name
    bucketStart
    avg
  }
}
    `) as unknown as TypedDocumentString<DeviceReadingTrendsQuery, DeviceReadingTrendsQueryVariables>;
export const FailedEventsDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<FailedEventsQuery, FailedEventsQueryVariables>;
export const FailedEventSummaryDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<FailedEventSummaryQuery, FailedEventSummaryQueryVariables>;
export const FailedEventCountDocument = new TypedDocumentString(`
    query FailedEventCount($deviceToken: String!, $since: String!) {
  failedEventCount(deviceToken: $deviceToken, since: $since)
}
    `) as unknown as TypedDocumentString<FailedEventCountQuery, FailedEventCountQueryVariables>;
export const FailedEventReplayAvailableDocument = new TypedDocumentString(`
    query FailedEventReplayAvailable {
  failedEventReplayAvailable
}
    `) as unknown as TypedDocumentString<FailedEventReplayAvailableQuery, FailedEventReplayAvailableQueryVariables>;
export const ReplayFailedEventsDocument = new TypedDocumentString(`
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
}`) as unknown as TypedDocumentString<ReplayFailedEventsMutation, ReplayFailedEventsMutationVariables>;
export const FailedEventReplayDocument = new TypedDocumentString(`
    query FailedEventReplay($id: ID!) {
  failedEventReplay(id: $id) {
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
}`) as unknown as TypedDocumentString<FailedEventReplayQuery, FailedEventReplayQueryVariables>;
export const FailedEventReplaysDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<FailedEventReplaysQuery, FailedEventReplaysQueryVariables>;
export const LocalDwellGridDocument = new TypedDocumentString(`
    query LocalDwellGrid($deviceTokens: [String!]!, $startTime: String!, $endTime: String!, $frame: PathFrameInput!, $minX: Float!, $maxX: Float!, $minY: Float!, $maxY: Float!, $cellSize: Float!, $band: DwellBandInput!) {
  localDwellGrid(
    deviceTokens: $deviceTokens
    startTime: $startTime
    endTime: $endTime
    frame: $frame
    minX: $minX
    maxX: $maxX
    minY: $minY
    maxY: $maxY
    cellSize: $cellSize
    band: $band
  ) {
    cells {
      x
      y
      deviceSeconds
    }
    creditedSeconds
    coverage
    excluded {
      unsupported
      longGap
      invalidFix
      outsideXY
      outsideZ
    }
  }
}
    `) as unknown as TypedDocumentString<LocalDwellGridQuery, LocalDwellGridQueryVariables>;
export const ParquetAvailableDocument = new TypedDocumentString(`
    query ParquetAvailable {
  parquetExport {
    available
  }
}
    `) as unknown as TypedDocumentString<ParquetAvailableQuery, ParquetAvailableQueryVariables>;
export const ParquetExportDocument = new TypedDocumentString(`
    query ParquetExport($after: String, $withGaps: Boolean!, $gapAfter: String) {
  parquetExport {
    available
    expected
    state
    schedule
    holdReason
    target {
      endpoint
      region
      bucket
      credentialConfigured
      tested
    }
    runs(first: 1, after: $after) {
      nodes {
        cycle
        state
        finishedAt
        readings
        published
        missing
        rootKey
        gaps(after: $gapAfter) @include(if: $withGaps) {
          nodes {
            earliest
            latest
            expected
            missing
          }
          nextCursor
        }
      }
      nextCursor
    }
  }
}
    `) as unknown as TypedDocumentString<ParquetExportQuery, ParquetExportQueryVariables>;
export const SaveParquetDestinationDocument = new TypedDocumentString(`
    mutation SaveParquetDestination($expected: String!, $target: ParquetTargetInput!, $credential: ParquetCredentialInput!) {
  saveParquetDestination(
    expected: $expected
    target: $target
    credential: $credential
  ) {
    expected
  }
}
    `) as unknown as TypedDocumentString<SaveParquetDestinationMutation, SaveParquetDestinationMutationVariables>;
export const TestParquetDestinationDocument = new TypedDocumentString(`
    mutation TestParquetDestination($expected: String!) {
  testParquetDestination(expected: $expected) {
    result
  }
}
    `) as unknown as TypedDocumentString<TestParquetDestinationMutation, TestParquetDestinationMutationVariables>;
export const SetParquetExportDocument = new TypedDocumentString(`
    mutation SetParquetExport($expected: String!, $action: ParquetAction!, $schedule: ParquetSchedule) {
  setParquetExport(expected: $expected, action: $action, schedule: $schedule) {
    expected
  }
}
    `) as unknown as TypedDocumentString<SetParquetExportMutation, SetParquetExportMutationVariables>;