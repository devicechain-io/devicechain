// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql, type TypedDocument } from '@devicechain/client';

import type { RangeWindow } from '../time-range';
import type { AlarmRow } from '../types';
import { readAlarmPage } from './alarm-read';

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

interface StateChangePage {
  stateChangeEvents: {
    results: Array<{ deviceToken: string; occurredTime: string | null; state: string }>;
    pagination: { hasMore: boolean | null };
  };
}

const STATE_CHANGE_EVENTS = `
  query DashboardPresenceTransitions($criteria: EventSearchCriteria!) {
    stateChangeEvents(criteria: $criteria) {
      results { deviceToken occurredTime state }
      pagination { hasMore }
    }
  }
` as unknown as TypedDocument<StateChangePage, {
  criteria: RangeWindow & { deviceToken: string; pageNumber: number; pageSize: number; includeTotal: boolean };
}>;

// Validate the scope before making either query. An omitted device or timestamp would broaden it.
function checkScope(deviceToken: string, { startTime, endTime }: RangeWindow): void {
  if (!deviceToken.trim() || !(Date.parse(startTime) < Date.parse(endTime))) {
    throw new Error('Incident review requires a device and a bounded time range');
  }
}

export async function readAlarmCycles(deviceToken: string, window: RangeWindow): Promise<IncidentPage<AlarmRow>> {
  checkScope(deviceToken, window);
  // Keyed by token: a row that moves between pages while they are read (an alarm raised again)
  // is listed once.
  const rows = new Map<string, AlarmRow>();
  let total = 0;
  for (let pageNumber = 1; pageNumber <= MAX_PAGES; pageNumber++) {
    const { alarms: { results, pagination } } = await readAlarmPage({
      startTime: window.startTime, endTime: window.endTime, originatorType: 'device', originatorToken: deviceToken, pageNumber, pageSize: PAGE_SIZE,
    });
    if (!Number.isInteger(pagination.totalRecords) || pagination.totalRecords < results.length) {
      throw new Error('Alarm page has invalid pagination');
    }
    if (results.some((row) => row.originatorType !== 'device' || row.originatorToken !== deviceToken || !Number.isFinite(Date.parse(row.raisedTime ?? '')))) {
      throw new Error('Alarm page has an invalid cycle');
    }
    for (const row of results) if (!rows.has(row.token)) rows.set(row.token, row);
    total = pagination.totalRecords;
    if (results.length < PAGE_SIZE || pageNumber * PAGE_SIZE >= total) break;
  }
  return { rows: [...rows.values()], truncated: total > rows.size };
}

export async function readPresenceTransitions(deviceToken: string, window: RangeWindow): Promise<IncidentPage<PresenceTransition>> {
  checkScope(deviceToken, window);
  const rows: PresenceTransition[] = [];
  // A live window gains events while its pages are read, which shifts an event already listed
  // onto the next page. The same transition at the same instant is the same edge: list it once.
  const seen = new Set<string>();
  let hasMore = false;
  for (let pageNumber = 1; pageNumber <= MAX_PAGES; pageNumber++) {
    const { stateChangeEvents: { results, pagination } } = await gql('event-management', STATE_CHANGE_EVENTS, {
      criteria: { startTime: window.startTime, endTime: window.endTime, deviceToken, pageNumber, pageSize: PAGE_SIZE, includeTotal: false },
    });
    if (typeof pagination.hasMore !== 'boolean') throw new Error('Transition page has invalid pagination');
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
    hasMore = pagination.hasMore;
    if (!hasMore) break;
  }
  return { rows, truncated: hasMore };
}
