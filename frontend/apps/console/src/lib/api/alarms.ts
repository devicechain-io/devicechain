// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations for raised alarms (ADR-041) against device-management:
// the paginated alarm query, the operator ack/clear mutations, and the live
// alarm-events subscription document (consumed by useAlarmStream).
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/device-management';
import type { AlarmsQuery, AlarmsNamedQuery, AlarmStreamSubscription } from '@/gql/device-management/graphql';
import { refusedAsUnserved, unservedField } from '@/lib/api/rolling-upgrade';
// Only the retry-window class is taken from the dashboards source: it is shared with the hub's
// own fallbacks and is deliberately not a public export of @devicechain/dashboards.
import { SchemaFallback } from '../../../../../packages/dashboards/src/internal/schema-fallback';

// Public types derive from the generated operation results so they always reflect
// the actual selection sets and can never drift from the schema.
export type Alarm = AlarmsQuery['alarms']['results'][number];
export type AlarmSearchResults = AlarmsQuery['alarms'];
// The full subscription payload and the single event within it — the hook sink
// receives the former, the page merge logic consumes the latter.
export type AlarmStreamData = AlarmStreamSubscription;
export type AlarmEvent = AlarmStreamSubscription['alarmStream'];

// ── Query ───────────────────────────────────────────────────────────────

const ALARMS = graphql(`
  query Alarms($criteria: AlarmSearchCriteria!) {
    alarms(criteria: $criteria) {
      results {
        id
        token
        originatorType
        originatorId
        originatorToken
        alarmKey
        metricKey
        state
        acknowledged
        severity
        raisedTime
        clearedTime
        acknowledgedTime
        acknowledgedBy
        lastValue
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

interface AlarmListOptions {
  pageNumber: number;
  pageSize: number;
  state?: string;
  severity?: string;
  acknowledged?: boolean;
  /** Only alarms raised on this one entity: both fields together, e.g. ('device', 'pump-1'). */
  originatorType?: string;
  originatorToken?: string;
}

export async function listAlarms(opts: AlarmListOptions): Promise<AlarmSearchResults> {
  const data = await gql('device-management', ALARMS, {
    criteria: {
      pageNumber: opts.pageNumber,
      pageSize: opts.pageSize,
      state: opts.state ?? null,
      severity: opts.severity ?? null,
      acknowledged: opts.acknowledged ?? null,
      ...(opts.originatorToken ? { originatorType: opts.originatorType, originatorToken: opts.originatorToken } : {}),
    },
  });
  return data.alarms;
}

// An alarm page that also names the alarm and its device. The service fills the names only for a
// caller with tenant-wide device:read, so they can be null on a current service, and an older
// service does not define them at all: its refusal of exactly those fields repeats the read
// without them until the next capability check. The caller shows the alarm key and device token.
const ALARMS_NAMED = graphql(`
  query AlarmsNamed($criteria: AlarmSearchCriteria!) {
    alarms(criteria: $criteria) {
      results {
        id
        token
        originatorType
        originatorId
        originatorToken
        alarmKey
        alarmName
        originatorName
        metricKey
        state
        acknowledged
        acknowledgedTime
        clearedTime
        severity
        raisedTime
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

const ALARM_NAME_REFUSALS = [unservedField('Alarm', 'alarmName'), unservedField('Alarm', 'originatorName')];
const alarmNames = new SchemaFallback();

/** Forget what was learned about the service (a new session may reach a newer one). */
export function resetAlarmNamesSupport(): void {
  alarmNames.reset();
}

export type NamedAlarm = AlarmsNamedQuery['alarms']['results'][number];

/** The newest-first page of alarms for an overview: names when the service has them, else null names. */
export async function listAlarmsWithNames(opts: AlarmListOptions): Promise<{ results: NamedAlarm[]; pagination: AlarmSearchResults['pagination'] }> {
  const criteria = { ...opts, state: opts.state ?? null };
  return alarmNames.read(
    async () => (await gql('device-management', ALARMS_NAMED, { criteria })).alarms,
    async () => {
      const page = await listAlarms(opts);
      return { ...page, results: page.results.map((row) => ({ ...row, alarmName: null, originatorName: null })) };
    },
    (err) => refusedAsUnserved(err, ALARM_NAME_REFUSALS),
  );
}

// The names of a page of alarms, read apart from the page so every list that shows alarms can
// name them the way the dashboard does (the authored alarm name, the device's name) without each
// list's own document growing two fields. Names are decoration: a service that does not define
// them, a caller without tenant-wide device:read (the service answers null) and a failed read all
// leave the page showing the alarm key and the originator token.
const ALARM_NAMES = graphql(`
  query AlarmNames($tokens: [String!]!) {
    alarmsByToken(tokens: $tokens) {
      token
      alarmName
      originatorName
    }
  }
`);

export interface AlarmNames {
  alarmName: string | null;
  originatorName: string | null;
}

/** Names for the alarms with these tokens, keyed by token. Never throws: no names is a valid answer. */
export async function readAlarmNames(tokens: string[]): Promise<Map<string, AlarmNames>> {
  const unique = [...new Set(tokens)];
  const names = new Map<string, AlarmNames>();
  if (!unique.length) return names;
  const read = async () => {
    for (let i = 0; i < unique.length; i += 200) {
      const page = await gql('device-management', ALARM_NAMES, { tokens: unique.slice(i, i + 200) });
      for (const row of page.alarmsByToken) {
        names.set(row.token, { alarmName: row.alarmName ?? null, originatorName: row.originatorName ?? null });
      }
    }
  };
  try {
    await alarmNames.read(read, async () => undefined, (err) => refusedAsUnserved(err, ALARM_NAME_REFUSALS));
  } catch {
    names.clear();
  }
  return names;
}

// ── Operator mutations ────────────────────────────────────────────────────
// The acknowledging identity is recorded server-side from the authenticated
// subject; the client supplies only the alarm token. Both return the updated Alarm,
// but the console reconciles by re-running the query, so only the id is selected.

const ACKNOWLEDGE_ALARM = graphql(`
  mutation AcknowledgeAlarm($token: String!) {
    acknowledgeAlarm(token: $token) {
      id
    }
  }
`);

export async function acknowledgeAlarm(token: string): Promise<void> {
  await gql('device-management', ACKNOWLEDGE_ALARM, { token });
}

const ACKNOWLEDGE_ALARMS = graphql(`
  mutation AcknowledgeAlarms($tokens: [String!]!) {
    acknowledgeAlarms(tokens: $tokens) {
      acknowledged {
        token
      }
      refusals {
        token
        code
        reason
      }
    }
  }
`);

/** The most tokens one acknowledgeAlarms request may name; more is refused outright. */
export const ACKNOWLEDGE_BATCH_LIMIT = 2000;

export interface BulkAcknowledgeOutcome {
  /** Alarms that are now acknowledged, including any that already were. */
  acknowledged: number;
  /** Tokens that named no alarm, with the server's reason. */
  refusals: { token: string; reason: string }[];
}

/**
 * Acknowledges many alarms in one go. An empty list acknowledges nothing (the server never
 * reads it as "all"), so nothing is sent for one. A selection past the server's per-request
 * limit is sent in successive requests and the outcomes added up; a request that fails stops
 * the run, and what the earlier requests did stays done.
 */
export async function acknowledgeAlarms(tokens: string[]): Promise<BulkAcknowledgeOutcome> {
  const unique = [...new Set(tokens)];
  const outcome: BulkAcknowledgeOutcome = { acknowledged: 0, refusals: [] };
  for (let i = 0; i < unique.length; i += ACKNOWLEDGE_BATCH_LIMIT) {
    const data = await gql('device-management', ACKNOWLEDGE_ALARMS, {
      tokens: unique.slice(i, i + ACKNOWLEDGE_BATCH_LIMIT),
    });
    outcome.acknowledged += data.acknowledgeAlarms.acknowledged.length;
    outcome.refusals.push(...data.acknowledgeAlarms.refusals.map((r) => ({ token: r.token, reason: r.reason })));
  }
  return outcome;
}

const CLEAR_ALARM = graphql(`
  mutation ClearAlarm($token: String!) {
    clearAlarm(token: $token) {
      id
    }
  }
`);

export async function clearAlarm(token: string): Promise<void> {
  await gql('device-management', CLEAR_ALARM, { token });
}

// ── Live subscription ───────────────────────────────────────────────────
// The alarm-events stream (ADR-037). Delivery is best-effort (at-most-once): the
// stored Alarm row is the source of truth, so a consumer merging this stream must
// reconcile against the query. The console treats each event as a reconcile trigger,
// not the row source of truth (see useAlarmStream / AlarmsPage). Exported (unlike the
// query/mutation documents) because the hook passes it to the SDK subscribe().
export const ALARM_STREAM = graphql(`
  subscription AlarmStream(
    $originatorType: String
    $originatorToken: String
    $state: String
    $severity: String
    $alarmKey: String
  ) {
    alarmStream(
      originatorType: $originatorType
      originatorToken: $originatorToken
      state: $state
      severity: $severity
      alarmKey: $alarmKey
    ) {
      eventType
      alarmToken
      originatorType
      originatorId
      originatorToken
      alarmKey
      metricKey
      state
      severity
      previousSeverity
      acknowledged
      acknowledgedBy
      lastValue
      raisedTime
      occurredTime
    }
  }
`);
