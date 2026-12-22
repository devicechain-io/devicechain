// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql, type TypedDocument } from '@devicechain/client';

import type { RangeWindow } from '../time-range';
import type { AlarmRow } from '../types';
import { readAlarmCursorPage, readAlarmPage } from './alarm-read';
import { matchesSchemaRefusal, SchemaFallback } from './schema-fallback';

export interface IncidentPage<Row> {
  rows: Row[];
  truncated: boolean;
}

export interface PresenceTransition {
  occurredTime: string;
  state: 'CONNECTED' | 'DISCONNECTED';
}

// A range is read page by page, newest first, until it is exhausted or MAX_PAGES pages are in. A
// single page could not show an incident with more rows than it held, and narrowing the range
// does not always help: a hundred alarms active through the whole incident overlap every window
// inside it. The ceiling keeps one widget from reading without bound; `truncated` says it was hit.
const PAGE_SIZE = 200;
const MAX_PAGES = 5;

type StateChangeRow = { deviceToken: string; occurredTime: string | null; state: string };
type StateChangeCriteria = RangeWindow & { deviceToken: string; pageNumber: number; pageSize: number; includeTotal: boolean };

interface StateChangePage {
  stateChangeEvents: {
    results: StateChangeRow[];
    pagination: { hasMore: boolean | null };
  };
}

// A cursor page names its last row in endCursor for every nonempty page, and pagination.hasMore alone
// says whether to continue, as on the events read.
interface CursorPage<Row> {
  results: Row[];
  endCursor: string | null;
  pagination: { hasMore: boolean | null };
}

const STATE_CHANGE_EVENTS = `
  query DashboardPresenceTransitions($criteria: EventSearchCriteria!) {
    stateChangeEvents(criteria: $criteria) {
      results { deviceToken occurredTime state }
      pagination { hasMore }
    }
  }
` as unknown as TypedDocument<StateChangePage, { criteria: StateChangeCriteria }>;

const STATE_CHANGE_CURSOR = `
  query DashboardPresenceCursor($criteria: EventSearchCriteria!, $after: String!) {
    stateChangeEvents(criteria: $criteria, after: $after) {
      results { deviceToken occurredTime state }
      endCursor
      pagination { hasMore }
    }
  }
` as unknown as TypedDocument<{ stateChangeEvents: CursorPage<StateChangeRow> }, { criteria: StateChangeCriteria; after: string }>;

const alarmCursorSupport = /* @__PURE__ */ new SchemaFallback();
const presenceCursorSupport = /* @__PURE__ */ new SchemaFallback();
// Any of the three additions an older pod lacks. device-management's pagination has no hasMore before this release.
const ALARM_CURSOR_REFUSAL = /\b(?:unknown argument ["']after["'] on field ["'](?:Query\.)?alarms["']|cannot query field ["']endCursor["'] on type ["']AlarmSearchResults["']|cannot query field ["']hasMore["'] on type ["']SearchResultsPagination["'])/i;
const PRESENCE_CURSOR_REFUSAL = /\b(?:unknown argument ["']after["'] on field ["'](?:Query\.)?stateChangeEvents["']|cannot query field ["']endCursor["'] on type ["']StateChangeEventSearchResults["'])/i;

async function readCursorPages<Row>(read: (after: string) => Promise<CursorPage<Row>>): Promise<IncidentPage<Row>> {
  const rows: Row[] = [];
  const seen = new Set<string>();
  let after = '';
  for (let pageNumber = 1; pageNumber <= MAX_PAGES; pageNumber++) {
    const { results, endCursor, pagination } = await read(after);
    if (typeof pagination?.hasMore !== 'boolean') throw new Error('Incident page has invalid pagination');
    rows.push(...results);
    if (!pagination.hasMore) return { rows, truncated: false };
    if (typeof endCursor !== 'string' || !endCursor || seen.has(endCursor)) {
      throw new Error('Incident page has an invalid continuation');
    }
    seen.add(endCursor);
    after = endCursor;
  }
  return { rows, truncated: true };
}

// Validate the scope before making either query. An omitted device or timestamp would broaden it.
function checkScope(deviceToken: string, { startTime, endTime }: RangeWindow): void {
  if (!deviceToken.trim() || !(Date.parse(startTime) < Date.parse(endTime))) {
    throw new Error('Incident review requires a device and a bounded time range');
  }
}

// Keep the first offset page's newest timestamp as the inclusive ceiling for the walk.
// Keep the server's timestamp precision so ties at that ceiling still match.
function offsetCeiling(value: string | null | undefined): string {
  if (!value || !Number.isFinite(Date.parse(value))) throw new Error('Incident page has an invalid timestamp');
  return value;
}

export async function readAlarmCycles(deviceToken: string, window: RangeWindow): Promise<IncidentPage<AlarmRow>> {
  checkScope(deviceToken, window);
  const criteria = {
    startTime: window.startTime, endTime: window.endTime, originatorType: 'device', originatorToken: deviceToken, pageNumber: 1, pageSize: PAGE_SIZE,
  };
  // Both DashboardAlarmCycles and DashboardAlarmCyclesBase use cursors. Restart
  // the whole range in offset mode if any page reaches a pre-cursor pod.
  return alarmCursorSupport.read(async () => {
    const page = await readCursorPages(async (after) => (await readAlarmCursorPage(criteria, after)).alarms);
    return { ...page, rows: alarmCycles(deviceToken, page.rows) };
  }, async () => {
    const rows: AlarmRow[] = [];
    let total = 0;
    let endTime = criteria.endTime;
    for (let pageNumber = 1; pageNumber <= MAX_PAGES; pageNumber++) {
      const { alarms: { results, pagination } } = await readAlarmPage({ ...criteria, pageNumber, endTime });
      if (!Number.isInteger(pagination.totalRecords) || pagination.totalRecords < results.length) {
        throw new Error('Alarm page has invalid pagination');
      }
      rows.push(...results);
      total = pagination.totalRecords;
      if (results.length < PAGE_SIZE || pageNumber * PAGE_SIZE >= total) break;
      if (pageNumber === 1) endTime = offsetCeiling(results[0]?.raisedTime);
    }
    const unique = alarmCycles(deviceToken, rows);
    return { rows: unique, truncated: total > unique.length };
  }, (err) => matchesSchemaRefusal(err, ALARM_CURSOR_REFUSAL));
}

function alarmCycles(deviceToken: string, results: AlarmRow[]): AlarmRow[] {
  const rows = new Map<string, AlarmRow>();
  for (const row of results) {
    if (row.originatorType !== 'device' || row.originatorToken !== deviceToken || !Number.isFinite(Date.parse(row.raisedTime ?? ''))) {
      throw new Error('Alarm page has an invalid cycle');
    }
    // Pages are read sequentially. A later observation of the same alarm is its
    // newer version, even when the event that re-raised it has an earlier time.
    rows.set(row.token, row);
  }
  return [...rows.values()];
}

export async function readPresenceTransitions(deviceToken: string, window: RangeWindow): Promise<IncidentPage<PresenceTransition>> {
  checkScope(deviceToken, window);
  const criteria: StateChangeCriteria = {
    startTime: window.startTime, endTime: window.endTime, deviceToken, pageNumber: 1, pageSize: PAGE_SIZE, includeTotal: false,
  };
  const page = await presenceCursorSupport.read(() => readCursorPages(async (after) => {
    const { stateChangeEvents } = await gql('event-management', STATE_CHANGE_CURSOR, { criteria, after });
    return stateChangeEvents;
  }), async () => {
    const rows: StateChangeRow[] = [];
    let endTime = criteria.endTime;
    for (let pageNumber = 1; pageNumber <= MAX_PAGES; pageNumber++) {
      const { stateChangeEvents: { results, pagination } } = await gql('event-management', STATE_CHANGE_EVENTS, {
        criteria: { ...criteria, pageNumber, endTime },
      });
      if (typeof pagination.hasMore !== 'boolean') throw new Error('Transition page has invalid pagination');
      rows.push(...results);
      if (!pagination.hasMore) return { rows, truncated: false };
      if (pageNumber === 1) endTime = offsetCeiling(results[0]?.occurredTime);
    }
    return { rows, truncated: true };
  }, (err) => matchesSchemaRefusal(err, PRESENCE_CURSOR_REFUSAL));
  return { ...page, rows: presenceEdges(deviceToken, page.rows) };
}

function presenceEdges(deviceToken: string, results: StateChangeRow[]): PresenceTransition[] {
  const rows: PresenceTransition[] = [];
  // The same transition at the same instant is the same displayed edge.
  const seen = new Set<string>();
  for (const { deviceToken: originator, occurredTime, state } of results) {
    if (originator !== deviceToken) throw new Error('Transition page has an invalid device');
    // DEMOTED releases an assertion back to inferred presence. Only actual edges get marks.
    if (state !== 'CONNECTED' && state !== 'DISCONNECTED') continue;
    if (!occurredTime || !Number.isFinite(Date.parse(occurredTime))) throw new Error('Transition has an invalid timestamp');
    const key = `${occurredTime}|${state}`;
    if (seen.has(key)) continue;
    seen.add(key);
    rows.push({ occurredTime, state });
  }
  return rows;
}
