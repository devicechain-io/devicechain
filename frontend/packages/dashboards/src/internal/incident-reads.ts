// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql, type TypedDocument } from '@devicechain/client';

import type { RangeWindow } from '../time-range';
import type { AlarmRow } from '../types';
import { ALARMS_QUERY } from './alarm-doc';

export interface IncidentPage<Row> {
  rows: Row[];
  truncated: boolean;
}

export interface PresenceTransition {
  occurredTime: string;
  state: 'CONNECTED' | 'DISCONNECTED';
}

const PAGE_SIZE = 100;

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
  const { alarms: { results, pagination } } = await gql('device-management', ALARMS_QUERY, {
    criteria: { startTime: window.startTime, endTime: window.endTime, originatorType: 'device', originatorToken: deviceToken, pageNumber: 1, pageSize: PAGE_SIZE },
  });
  if (!Number.isInteger(pagination.totalRecords) || pagination.totalRecords < results.length) {
    throw new Error('Alarm page has invalid pagination');
  }
  if (results.some((row) => row.originatorType !== 'device' || row.originatorToken !== deviceToken || !Number.isFinite(Date.parse(row.raisedTime ?? '')))) {
    throw new Error('Alarm page has an invalid cycle');
  }
  return { rows: results, truncated: pagination.totalRecords > results.length };
}

export async function readPresenceTransitions(deviceToken: string, window: RangeWindow): Promise<IncidentPage<PresenceTransition>> {
  checkScope(deviceToken, window);
  const { stateChangeEvents: { results, pagination } } = await gql('event-management', STATE_CHANGE_EVENTS, {
    criteria: { startTime: window.startTime, endTime: window.endTime, deviceToken, pageNumber: 1, pageSize: PAGE_SIZE, includeTotal: false },
  });
  if (typeof pagination.hasMore !== 'boolean') throw new Error('Transition page has invalid pagination');

  const rows: PresenceTransition[] = [];
  for (const { deviceToken: originator, occurredTime, state } of results) {
    if (originator !== deviceToken) throw new Error('Transition page has an invalid device');
    // DEMOTED releases an assertion back to inferred presence. Only actual edges get marks.
    if (state !== 'CONNECTED' && state !== 'DISCONNECTED') continue;
    if (!occurredTime || !Number.isFinite(Date.parse(occurredTime))) throw new Error('Transition has an invalid timestamp');
    rows.push({ occurredTime, state });
  }
  return { rows, truncated: pagination.hasMore };
}
