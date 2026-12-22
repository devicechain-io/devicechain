// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The one read of an alarm page. DashboardAlarms asks for the display fields (alarm name, last
// reading's metric and unit, the device's name). An older service refuses exactly those fields, and
// the read then sends DashboardAlarmsBase (the same page without them), so a rolling upgrade shows
// today's text instead of an error. The refusal is remembered only until the next capability check
// (see schema-fallback.ts). Any other failure (authorization, network) is the caller's, untouched.

import { gql } from '@devicechain/client';

import {
  ALARMS_CURSOR_QUERY, ALARMS_CURSOR_QUERY_BASE, ALARMS_QUERY, ALARMS_QUERY_BASE,
  type AlarmCursorQueryResult, type AlarmsQueryResult, type AlarmSearchCriteriaInput,
} from './alarm-doc';
import { matchesSchemaRefusal, SchemaFallback } from './schema-fallback';

const DISPLAY_FIELD = /\bcannot query field ["'](?:alarmName|lastValueMetricKey|unit|originatorName)["'] on type ["']Alarm["']/i;
const refusesDisplayFields = (err: unknown) => matchesSchemaRefusal(err, DISPLAY_FIELD);
const displayFields = /* @__PURE__ */ new SchemaFallback();

/** Forget what was learned about the service (a new session may reach a newer one). */
export function resetAlarmDisplaySupport(): void {
  displayFields.reset();
}

export async function readAlarmPage(criteria: AlarmSearchCriteriaInput): Promise<AlarmsQueryResult> {
  const [page] = await readAlarmPages([criteria]);
  return page;
}

export async function readAlarmCursorPage(criteria: AlarmSearchCriteriaInput, after: string): Promise<AlarmCursorQueryResult> {
  const variables = { criteria, after };
  return displayFields.read(
    () => gql('device-management', ALARMS_CURSOR_QUERY, variables),
    () => gql('device-management', ALARMS_CURSOR_QUERY_BASE, variables),
    refusesDisplayFields,
  );
}

/** Use one selection shape for all rows in a refresh, even when its requests reach different pods. */
export async function readAlarmPages(criteria: AlarmSearchCriteriaInput[]): Promise<AlarmsQueryResult[]> {
  if (!criteria.length) return [];
  return displayFields.read(async (probing) => {
    const read = (criteria: AlarmSearchCriteriaInput) => gql('device-management', ALARMS_QUERY, { criteria });
    // Check one page before fanning out an unknown or previously refused selection.
    const first = probing ? [await read(criteria[0])] : [];
    const pages = await Promise.allSettled(criteria.slice(first.length).map(read));
    let refusal: unknown;
    for (const page of pages) {
      if (page.status === 'fulfilled') first.push(page.value);
      else if (refusesDisplayFields(page.reason)) refusal = page.reason;
      else throw page.reason;
    }
    if (refusal) throw refusal;
    return first;
  }, () => Promise.all(criteria.map((criteria) => gql('device-management', ALARMS_QUERY_BASE, { criteria }))), refusesDisplayFields);
}
