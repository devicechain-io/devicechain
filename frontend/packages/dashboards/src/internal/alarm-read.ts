// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';

import { ALARMS_QUERY, ALARMS_QUERY_BASE, type AlarmsQueryResult, type AlarmSearchCriteriaInput } from './alarm-doc';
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
