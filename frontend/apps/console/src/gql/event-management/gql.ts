/* eslint-disable */
import * as types from './graphql';



/**
 * Map of all GraphQL operations in the project.
 *
 * This map has several performance disadvantages:
 * 1. It is not tree-shakeable, so it will include all operations in the project.
 * 2. It is not minifiable, so the string of a GraphQL query will be multiple times inside the bundle.
 * 3. It does not support dead code elimination, so it will add unused operations.
 *
 * Therefore it is highly recommended to use the babel or swc plugin for production.
 * Learn more about it here: https://the-guild.dev/graphql/codegen/plugins/presets/preset-client#reducing-bundle-size
 */
type Documents = {
    "\n  query Events($criteria: EventSearchCriteria!) {\n    events(criteria: $criteria) {\n      results {\n        id\n        deviceToken\n        eventType\n        occurredTime\n        source\n      }\n      pagination {\n        pageStart\n        pageEnd\n        hasMore\n        totalRecords\n      }\n    }\n  }\n": typeof types.EventsDocument,
    "\n  query EventsLegacy($criteria: EventSearchCriteria!) {\n    events(criteria: $criteria) {\n      results {\n        id\n        deviceToken\n        eventType\n        occurredTime\n        source\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.EventsLegacyDocument,
    "\n  query StateChangeEvents($criteria: EventSearchCriteria!) {\n    stateChangeEvents(criteria: $criteria) {\n      results {\n        deviceToken\n        occurredTime\n        state\n        reason\n        sessionId\n      }\n      pagination {\n        hasMore\n        totalRecords\n      }\n    }\n  }\n": typeof types.StateChangeEventsDocument,
    "\n  query StateChangeEventsLegacy($criteria: EventSearchCriteria!) {\n    stateChangeEvents(criteria: $criteria) {\n      results {\n        deviceToken\n        occurredTime\n        state\n        reason\n        sessionId\n      }\n      pagination {\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.StateChangeEventsLegacyDocument,
    "\n  query CalculatedEvents(\n    $deviceToken: String!\n    $expression: String!\n    $dataType: String!\n    $inputs: [CalculatedInput!]!\n    $minValue: Float\n    $maxValue: Float\n    $constants: [CalculatedConstant!]\n    $from: String!\n    $to: String!\n  ) {\n    calculatedEvents(\n      deviceToken: $deviceToken\n      expression: $expression\n      dataType: $dataType\n      inputs: $inputs\n      minValue: $minValue\n      maxValue: $maxValue\n      constants: $constants\n      from: $from\n      to: $to\n    ) {\n      samples {\n        occurredTime\n        eventId\n        inputs {\n          key\n          value\n        }\n        value\n        skippedReason\n      }\n      computed\n      skipped {\n        reason\n        count\n      }\n      inputDecimalPlaces\n    }\n  }\n": typeof types.CalculatedEventsDocument,
    "\n  query CalculatedWindowEvents(\n    $deviceToken: String!\n    $expression: String!\n    $dataType: String!\n    $inputs: [CalculatedInput!]!\n    $minValue: Float\n    $maxValue: Float\n    $constants: [CalculatedConstant!]\n    $from: String!\n    $to: String!\n  ) {\n    calculatedEvents(\n      deviceToken: $deviceToken\n      expression: $expression\n      dataType: $dataType\n      inputs: $inputs\n      minValue: $minValue\n      maxValue: $maxValue\n      constants: $constants\n      from: $from\n      to: $to\n    ) {\n      samples {\n        occurredTime\n        eventId\n        inputs {\n          key\n          value\n        }\n        value\n        skippedReason\n      }\n      computed\n      skipped {\n        reason\n        count\n      }\n      inputDecimalPlaces\n      windowEstimate\n    }\n  }\n": typeof types.CalculatedWindowEventsDocument,
    "\n  mutation StartCalculatedMetricBackfill($input: CalculatedMetricBackfillInput!) {\n    startCalculatedMetricBackfill(input: $input) {\n      token\n      status\n    }\n  }\n": typeof types.StartCalculatedMetricBackfillDocument,
    "\n  query CalculatedMetricBackfillAvailability {\n    calculatedMetricBackfillAvailability {\n      available\n      reason\n    }\n  }\n": typeof types.CalculatedMetricBackfillAvailabilityDocument,
    "\n  mutation CancelCalculatedMetricBackfill($token: String!) {\n    cancelCalculatedMetricBackfill(token: $token) {\n      token\n      status\n      cancelRequestedAt\n    }\n  }\n": typeof types.CancelCalculatedMetricBackfillDocument,
    "\n  query CalculatedMetricBackfills($profileToken: String, $first: Int) {\n    calculatedMetricBackfills(profileToken: $profileToken, first: $first) {\n      nodes {\n        token\n        status\n        profileToken\n        profileVersion\n        metricKeys\n        warnings\n        from\n        to\n        devicesTotal\n        devicesDone\n        progress\n        samples\n        computed\n        written\n        alreadyPresent\n        windowsCompressed\n        windowsBeyondRetention\n        windowsRefreshed\n        skipped {\n          reason\n          count\n        }\n        storedInputPrecision\n        failure\n        createdAt\n        createdBy\n        startedAt\n        finishedAt\n        cancelRequestedAt\n      }\n      nextCursor\n    }\n  }\n": typeof types.CalculatedMetricBackfillsDocument,
    "\n  query HourlyMeasurementCounts($criteria: MeasurementAggregationCriteria!) {\n    bucketedMeasurements(criteria: $criteria) {\n      bucketStart\n      count\n    }\n  }\n": typeof types.HourlyMeasurementCountsDocument,
    "\n  query DeviceReadingTrends($criteria: MeasurementAggregationCriteria!) {\n    bucketedMeasurements(criteria: $criteria) {\n      name\n      bucketStart\n      avg\n    }\n  }\n": typeof types.DeviceReadingTrendsDocument,
    "\n  query FailedEvents($criteria: FailedEventSearchCriteria!) {\n    failedEvents(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        sourceArea\n        reason\n        reasonCode\n        deviceToken\n        eventType\n        error\n        correlation\n        suppressed\n        overflow\n        payloadStatus\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": typeof types.FailedEventsDocument,
    "\n  query FailedEventSummary($since: String!) {\n    failedEventSummary(since: $since) {\n      reason\n      reasonCode\n      records\n      suppressed\n      devices {\n        deviceToken\n        records\n      }\n    }\n  }\n": typeof types.FailedEventSummaryDocument,
    "\n  query FailedEventCount($deviceToken: String!, $since: String!) {\n    failedEventCount(deviceToken: $deviceToken, since: $since)\n  }\n": typeof types.FailedEventCountDocument,
    "\n  query FailedEventReplayAvailable {\n    failedEventReplayAvailable\n  }\n": typeof types.FailedEventReplayAvailableDocument,
    "\n  mutation ReplayFailedEvents($input: ReplayFailedEventsInput!) {\n    replayFailedEvents(input: $input) {\n      ...ReplayJob\n    }\n  }\n  fragment ReplayJob on FailedEventReplay {\n    id\n    dryRun\n    truncated\n    complete\n    counts {\n      status\n      count\n    }\n    items {\n      failureId\n      status\n      detailCode\n      originalReason\n      newReason\n    }\n  }\n": typeof types.ReplayFailedEventsDocument,
    "\n  query FailedEventReplay($id: ID!) {\n    failedEventReplay(id: $id) {\n      ...ReplayJob\n    }\n  }\n": typeof types.FailedEventReplayDocument,
    "\n  query FailedEventReplays($limit: Int!) {\n    failedEventReplays(limit: $limit) {\n      id\n      createdAt\n      requestedBy\n      complete\n      counts {\n        status\n        count\n      }\n    }\n  }\n": typeof types.FailedEventReplaysDocument,
    "\n  query LocalDwellGrid(\n    $deviceTokens: [String!]!\n    $startTime: String!\n    $endTime: String!\n    $frame: PathFrameInput!\n    $minX: Float!\n    $maxX: Float!\n    $minY: Float!\n    $maxY: Float!\n    $cellSize: Float!\n    $band: DwellBandInput!\n  ) {\n    localDwellGrid(\n      deviceTokens: $deviceTokens\n      startTime: $startTime\n      endTime: $endTime\n      frame: $frame\n      minX: $minX\n      maxX: $maxX\n      minY: $minY\n      maxY: $maxY\n      cellSize: $cellSize\n      band: $band\n    ) {\n      cells {\n        x\n        y\n        deviceSeconds\n      }\n      creditedSeconds\n      coverage\n      excluded {\n        unsupported\n        longGap\n        invalidFix\n        outsideXY\n        outsideZ\n      }\n    }\n  }\n": typeof types.LocalDwellGridDocument,
    "\n  query ParquetAvailable { parquetExport { available } }\n": typeof types.ParquetAvailableDocument,
    "\n  query ParquetExport($after: String, $withGaps: Boolean!, $gapAfter: String) {\n    parquetExport {\n      available expected state schedule holdReason\n      target { endpoint region bucket credentialConfigured tested }\n      runs(first: 1, after: $after) {\n        nodes {\n          cycle state finishedAt readings published missing rootKey\n          gaps(after: $gapAfter) @include(if: $withGaps) {\n            nodes { earliest latest expected missing }\n            nextCursor\n          }\n        }\n        nextCursor\n      }\n    }\n  }\n": typeof types.ParquetExportDocument,
    "\n  mutation SaveParquetDestination($expected: String!, $target: ParquetTargetInput!, $credential: ParquetCredentialInput!) {\n    saveParquetDestination(expected: $expected, target: $target, credential: $credential) { expected }\n  }\n": typeof types.SaveParquetDestinationDocument,
    "\n  mutation TestParquetDestination($expected: String!) {\n    testParquetDestination(expected: $expected) { result }\n  }\n": typeof types.TestParquetDestinationDocument,
    "\n  mutation SetParquetExport($expected: String!, $action: ParquetAction!, $schedule: ParquetSchedule) {\n    setParquetExport(expected: $expected, action: $action, schedule: $schedule) { expected }\n  }\n": typeof types.SetParquetExportDocument,
};
const documents: Documents = {
    "\n  query Events($criteria: EventSearchCriteria!) {\n    events(criteria: $criteria) {\n      results {\n        id\n        deviceToken\n        eventType\n        occurredTime\n        source\n      }\n      pagination {\n        pageStart\n        pageEnd\n        hasMore\n        totalRecords\n      }\n    }\n  }\n": types.EventsDocument,
    "\n  query EventsLegacy($criteria: EventSearchCriteria!) {\n    events(criteria: $criteria) {\n      results {\n        id\n        deviceToken\n        eventType\n        occurredTime\n        source\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.EventsLegacyDocument,
    "\n  query StateChangeEvents($criteria: EventSearchCriteria!) {\n    stateChangeEvents(criteria: $criteria) {\n      results {\n        deviceToken\n        occurredTime\n        state\n        reason\n        sessionId\n      }\n      pagination {\n        hasMore\n        totalRecords\n      }\n    }\n  }\n": types.StateChangeEventsDocument,
    "\n  query StateChangeEventsLegacy($criteria: EventSearchCriteria!) {\n    stateChangeEvents(criteria: $criteria) {\n      results {\n        deviceToken\n        occurredTime\n        state\n        reason\n        sessionId\n      }\n      pagination {\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.StateChangeEventsLegacyDocument,
    "\n  query CalculatedEvents(\n    $deviceToken: String!\n    $expression: String!\n    $dataType: String!\n    $inputs: [CalculatedInput!]!\n    $minValue: Float\n    $maxValue: Float\n    $constants: [CalculatedConstant!]\n    $from: String!\n    $to: String!\n  ) {\n    calculatedEvents(\n      deviceToken: $deviceToken\n      expression: $expression\n      dataType: $dataType\n      inputs: $inputs\n      minValue: $minValue\n      maxValue: $maxValue\n      constants: $constants\n      from: $from\n      to: $to\n    ) {\n      samples {\n        occurredTime\n        eventId\n        inputs {\n          key\n          value\n        }\n        value\n        skippedReason\n      }\n      computed\n      skipped {\n        reason\n        count\n      }\n      inputDecimalPlaces\n    }\n  }\n": types.CalculatedEventsDocument,
    "\n  query CalculatedWindowEvents(\n    $deviceToken: String!\n    $expression: String!\n    $dataType: String!\n    $inputs: [CalculatedInput!]!\n    $minValue: Float\n    $maxValue: Float\n    $constants: [CalculatedConstant!]\n    $from: String!\n    $to: String!\n  ) {\n    calculatedEvents(\n      deviceToken: $deviceToken\n      expression: $expression\n      dataType: $dataType\n      inputs: $inputs\n      minValue: $minValue\n      maxValue: $maxValue\n      constants: $constants\n      from: $from\n      to: $to\n    ) {\n      samples {\n        occurredTime\n        eventId\n        inputs {\n          key\n          value\n        }\n        value\n        skippedReason\n      }\n      computed\n      skipped {\n        reason\n        count\n      }\n      inputDecimalPlaces\n      windowEstimate\n    }\n  }\n": types.CalculatedWindowEventsDocument,
    "\n  mutation StartCalculatedMetricBackfill($input: CalculatedMetricBackfillInput!) {\n    startCalculatedMetricBackfill(input: $input) {\n      token\n      status\n    }\n  }\n": types.StartCalculatedMetricBackfillDocument,
    "\n  query CalculatedMetricBackfillAvailability {\n    calculatedMetricBackfillAvailability {\n      available\n      reason\n    }\n  }\n": types.CalculatedMetricBackfillAvailabilityDocument,
    "\n  mutation CancelCalculatedMetricBackfill($token: String!) {\n    cancelCalculatedMetricBackfill(token: $token) {\n      token\n      status\n      cancelRequestedAt\n    }\n  }\n": types.CancelCalculatedMetricBackfillDocument,
    "\n  query CalculatedMetricBackfills($profileToken: String, $first: Int) {\n    calculatedMetricBackfills(profileToken: $profileToken, first: $first) {\n      nodes {\n        token\n        status\n        profileToken\n        profileVersion\n        metricKeys\n        warnings\n        from\n        to\n        devicesTotal\n        devicesDone\n        progress\n        samples\n        computed\n        written\n        alreadyPresent\n        windowsCompressed\n        windowsBeyondRetention\n        windowsRefreshed\n        skipped {\n          reason\n          count\n        }\n        storedInputPrecision\n        failure\n        createdAt\n        createdBy\n        startedAt\n        finishedAt\n        cancelRequestedAt\n      }\n      nextCursor\n    }\n  }\n": types.CalculatedMetricBackfillsDocument,
    "\n  query HourlyMeasurementCounts($criteria: MeasurementAggregationCriteria!) {\n    bucketedMeasurements(criteria: $criteria) {\n      bucketStart\n      count\n    }\n  }\n": types.HourlyMeasurementCountsDocument,
    "\n  query DeviceReadingTrends($criteria: MeasurementAggregationCriteria!) {\n    bucketedMeasurements(criteria: $criteria) {\n      name\n      bucketStart\n      avg\n    }\n  }\n": types.DeviceReadingTrendsDocument,
    "\n  query FailedEvents($criteria: FailedEventSearchCriteria!) {\n    failedEvents(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        sourceArea\n        reason\n        reasonCode\n        deviceToken\n        eventType\n        error\n        correlation\n        suppressed\n        overflow\n        payloadStatus\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n": types.FailedEventsDocument,
    "\n  query FailedEventSummary($since: String!) {\n    failedEventSummary(since: $since) {\n      reason\n      reasonCode\n      records\n      suppressed\n      devices {\n        deviceToken\n        records\n      }\n    }\n  }\n": types.FailedEventSummaryDocument,
    "\n  query FailedEventCount($deviceToken: String!, $since: String!) {\n    failedEventCount(deviceToken: $deviceToken, since: $since)\n  }\n": types.FailedEventCountDocument,
    "\n  query FailedEventReplayAvailable {\n    failedEventReplayAvailable\n  }\n": types.FailedEventReplayAvailableDocument,
    "\n  mutation ReplayFailedEvents($input: ReplayFailedEventsInput!) {\n    replayFailedEvents(input: $input) {\n      ...ReplayJob\n    }\n  }\n  fragment ReplayJob on FailedEventReplay {\n    id\n    dryRun\n    truncated\n    complete\n    counts {\n      status\n      count\n    }\n    items {\n      failureId\n      status\n      detailCode\n      originalReason\n      newReason\n    }\n  }\n": types.ReplayFailedEventsDocument,
    "\n  query FailedEventReplay($id: ID!) {\n    failedEventReplay(id: $id) {\n      ...ReplayJob\n    }\n  }\n": types.FailedEventReplayDocument,
    "\n  query FailedEventReplays($limit: Int!) {\n    failedEventReplays(limit: $limit) {\n      id\n      createdAt\n      requestedBy\n      complete\n      counts {\n        status\n        count\n      }\n    }\n  }\n": types.FailedEventReplaysDocument,
    "\n  query LocalDwellGrid(\n    $deviceTokens: [String!]!\n    $startTime: String!\n    $endTime: String!\n    $frame: PathFrameInput!\n    $minX: Float!\n    $maxX: Float!\n    $minY: Float!\n    $maxY: Float!\n    $cellSize: Float!\n    $band: DwellBandInput!\n  ) {\n    localDwellGrid(\n      deviceTokens: $deviceTokens\n      startTime: $startTime\n      endTime: $endTime\n      frame: $frame\n      minX: $minX\n      maxX: $maxX\n      minY: $minY\n      maxY: $maxY\n      cellSize: $cellSize\n      band: $band\n    ) {\n      cells {\n        x\n        y\n        deviceSeconds\n      }\n      creditedSeconds\n      coverage\n      excluded {\n        unsupported\n        longGap\n        invalidFix\n        outsideXY\n        outsideZ\n      }\n    }\n  }\n": types.LocalDwellGridDocument,
    "\n  query ParquetAvailable { parquetExport { available } }\n": types.ParquetAvailableDocument,
    "\n  query ParquetExport($after: String, $withGaps: Boolean!, $gapAfter: String) {\n    parquetExport {\n      available expected state schedule holdReason\n      target { endpoint region bucket credentialConfigured tested }\n      runs(first: 1, after: $after) {\n        nodes {\n          cycle state finishedAt readings published missing rootKey\n          gaps(after: $gapAfter) @include(if: $withGaps) {\n            nodes { earliest latest expected missing }\n            nextCursor\n          }\n        }\n        nextCursor\n      }\n    }\n  }\n": types.ParquetExportDocument,
    "\n  mutation SaveParquetDestination($expected: String!, $target: ParquetTargetInput!, $credential: ParquetCredentialInput!) {\n    saveParquetDestination(expected: $expected, target: $target, credential: $credential) { expected }\n  }\n": types.SaveParquetDestinationDocument,
    "\n  mutation TestParquetDestination($expected: String!) {\n    testParquetDestination(expected: $expected) { result }\n  }\n": types.TestParquetDestinationDocument,
    "\n  mutation SetParquetExport($expected: String!, $action: ParquetAction!, $schedule: ParquetSchedule) {\n    setParquetExport(expected: $expected, action: $action, schedule: $schedule) { expected }\n  }\n": types.SetParquetExportDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Events($criteria: EventSearchCriteria!) {\n    events(criteria: $criteria) {\n      results {\n        id\n        deviceToken\n        eventType\n        occurredTime\n        source\n      }\n      pagination {\n        pageStart\n        pageEnd\n        hasMore\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').EventsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query EventsLegacy($criteria: EventSearchCriteria!) {\n    events(criteria: $criteria) {\n      results {\n        id\n        deviceToken\n        eventType\n        occurredTime\n        source\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').EventsLegacyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query StateChangeEvents($criteria: EventSearchCriteria!) {\n    stateChangeEvents(criteria: $criteria) {\n      results {\n        deviceToken\n        occurredTime\n        state\n        reason\n        sessionId\n      }\n      pagination {\n        hasMore\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').StateChangeEventsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query StateChangeEventsLegacy($criteria: EventSearchCriteria!) {\n    stateChangeEvents(criteria: $criteria) {\n      results {\n        deviceToken\n        occurredTime\n        state\n        reason\n        sessionId\n      }\n      pagination {\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').StateChangeEventsLegacyDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CalculatedEvents(\n    $deviceToken: String!\n    $expression: String!\n    $dataType: String!\n    $inputs: [CalculatedInput!]!\n    $minValue: Float\n    $maxValue: Float\n    $constants: [CalculatedConstant!]\n    $from: String!\n    $to: String!\n  ) {\n    calculatedEvents(\n      deviceToken: $deviceToken\n      expression: $expression\n      dataType: $dataType\n      inputs: $inputs\n      minValue: $minValue\n      maxValue: $maxValue\n      constants: $constants\n      from: $from\n      to: $to\n    ) {\n      samples {\n        occurredTime\n        eventId\n        inputs {\n          key\n          value\n        }\n        value\n        skippedReason\n      }\n      computed\n      skipped {\n        reason\n        count\n      }\n      inputDecimalPlaces\n    }\n  }\n"): typeof import('./graphql').CalculatedEventsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CalculatedWindowEvents(\n    $deviceToken: String!\n    $expression: String!\n    $dataType: String!\n    $inputs: [CalculatedInput!]!\n    $minValue: Float\n    $maxValue: Float\n    $constants: [CalculatedConstant!]\n    $from: String!\n    $to: String!\n  ) {\n    calculatedEvents(\n      deviceToken: $deviceToken\n      expression: $expression\n      dataType: $dataType\n      inputs: $inputs\n      minValue: $minValue\n      maxValue: $maxValue\n      constants: $constants\n      from: $from\n      to: $to\n    ) {\n      samples {\n        occurredTime\n        eventId\n        inputs {\n          key\n          value\n        }\n        value\n        skippedReason\n      }\n      computed\n      skipped {\n        reason\n        count\n      }\n      inputDecimalPlaces\n      windowEstimate\n    }\n  }\n"): typeof import('./graphql').CalculatedWindowEventsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation StartCalculatedMetricBackfill($input: CalculatedMetricBackfillInput!) {\n    startCalculatedMetricBackfill(input: $input) {\n      token\n      status\n    }\n  }\n"): typeof import('./graphql').StartCalculatedMetricBackfillDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CalculatedMetricBackfillAvailability {\n    calculatedMetricBackfillAvailability {\n      available\n      reason\n    }\n  }\n"): typeof import('./graphql').CalculatedMetricBackfillAvailabilityDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CancelCalculatedMetricBackfill($token: String!) {\n    cancelCalculatedMetricBackfill(token: $token) {\n      token\n      status\n      cancelRequestedAt\n    }\n  }\n"): typeof import('./graphql').CancelCalculatedMetricBackfillDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CalculatedMetricBackfills($profileToken: String, $first: Int) {\n    calculatedMetricBackfills(profileToken: $profileToken, first: $first) {\n      nodes {\n        token\n        status\n        profileToken\n        profileVersion\n        metricKeys\n        warnings\n        from\n        to\n        devicesTotal\n        devicesDone\n        progress\n        samples\n        computed\n        written\n        alreadyPresent\n        windowsCompressed\n        windowsBeyondRetention\n        windowsRefreshed\n        skipped {\n          reason\n          count\n        }\n        storedInputPrecision\n        failure\n        createdAt\n        createdBy\n        startedAt\n        finishedAt\n        cancelRequestedAt\n      }\n      nextCursor\n    }\n  }\n"): typeof import('./graphql').CalculatedMetricBackfillsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query HourlyMeasurementCounts($criteria: MeasurementAggregationCriteria!) {\n    bucketedMeasurements(criteria: $criteria) {\n      bucketStart\n      count\n    }\n  }\n"): typeof import('./graphql').HourlyMeasurementCountsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeviceReadingTrends($criteria: MeasurementAggregationCriteria!) {\n    bucketedMeasurements(criteria: $criteria) {\n      name\n      bucketStart\n      avg\n    }\n  }\n"): typeof import('./graphql').DeviceReadingTrendsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query FailedEvents($criteria: FailedEventSearchCriteria!) {\n    failedEvents(criteria: $criteria) {\n      results {\n        id\n        occurredTime\n        sourceArea\n        reason\n        reasonCode\n        deviceToken\n        eventType\n        error\n        correlation\n        suppressed\n        overflow\n        payloadStatus\n      }\n      pagination {\n        pageStart\n        pageEnd\n        totalRecords\n      }\n    }\n  }\n"): typeof import('./graphql').FailedEventsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query FailedEventSummary($since: String!) {\n    failedEventSummary(since: $since) {\n      reason\n      reasonCode\n      records\n      suppressed\n      devices {\n        deviceToken\n        records\n      }\n    }\n  }\n"): typeof import('./graphql').FailedEventSummaryDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query FailedEventCount($deviceToken: String!, $since: String!) {\n    failedEventCount(deviceToken: $deviceToken, since: $since)\n  }\n"): typeof import('./graphql').FailedEventCountDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query FailedEventReplayAvailable {\n    failedEventReplayAvailable\n  }\n"): typeof import('./graphql').FailedEventReplayAvailableDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ReplayFailedEvents($input: ReplayFailedEventsInput!) {\n    replayFailedEvents(input: $input) {\n      ...ReplayJob\n    }\n  }\n  fragment ReplayJob on FailedEventReplay {\n    id\n    dryRun\n    truncated\n    complete\n    counts {\n      status\n      count\n    }\n    items {\n      failureId\n      status\n      detailCode\n      originalReason\n      newReason\n    }\n  }\n"): typeof import('./graphql').ReplayFailedEventsDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query FailedEventReplay($id: ID!) {\n    failedEventReplay(id: $id) {\n      ...ReplayJob\n    }\n  }\n"): typeof import('./graphql').FailedEventReplayDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query FailedEventReplays($limit: Int!) {\n    failedEventReplays(limit: $limit) {\n      id\n      createdAt\n      requestedBy\n      complete\n      counts {\n        status\n        count\n      }\n    }\n  }\n"): typeof import('./graphql').FailedEventReplaysDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query LocalDwellGrid(\n    $deviceTokens: [String!]!\n    $startTime: String!\n    $endTime: String!\n    $frame: PathFrameInput!\n    $minX: Float!\n    $maxX: Float!\n    $minY: Float!\n    $maxY: Float!\n    $cellSize: Float!\n    $band: DwellBandInput!\n  ) {\n    localDwellGrid(\n      deviceTokens: $deviceTokens\n      startTime: $startTime\n      endTime: $endTime\n      frame: $frame\n      minX: $minX\n      maxX: $maxX\n      minY: $minY\n      maxY: $maxY\n      cellSize: $cellSize\n      band: $band\n    ) {\n      cells {\n        x\n        y\n        deviceSeconds\n      }\n      creditedSeconds\n      coverage\n      excluded {\n        unsupported\n        longGap\n        invalidFix\n        outsideXY\n        outsideZ\n      }\n    }\n  }\n"): typeof import('./graphql').LocalDwellGridDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ParquetAvailable { parquetExport { available } }\n"): typeof import('./graphql').ParquetAvailableDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ParquetExport($after: String, $withGaps: Boolean!, $gapAfter: String) {\n    parquetExport {\n      available expected state schedule holdReason\n      target { endpoint region bucket credentialConfigured tested }\n      runs(first: 1, after: $after) {\n        nodes {\n          cycle state finishedAt readings published missing rootKey\n          gaps(after: $gapAfter) @include(if: $withGaps) {\n            nodes { earliest latest expected missing }\n            nextCursor\n          }\n        }\n        nextCursor\n      }\n    }\n  }\n"): typeof import('./graphql').ParquetExportDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SaveParquetDestination($expected: String!, $target: ParquetTargetInput!, $credential: ParquetCredentialInput!) {\n    saveParquetDestination(expected: $expected, target: $target, credential: $credential) { expected }\n  }\n"): typeof import('./graphql').SaveParquetDestinationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation TestParquetDestination($expected: String!) {\n    testParquetDestination(expected: $expected) { result }\n  }\n"): typeof import('./graphql').TestParquetDestinationDocument;
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetParquetExport($expected: String!, $action: ParquetAction!, $schedule: ParquetSchedule) {\n    setParquetExport(expected: $expected, action: $action, schedule: $schedule) { expected }\n  }\n"): typeof import('./graphql').SetParquetExportDocument;


export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}
