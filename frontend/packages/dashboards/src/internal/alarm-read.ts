// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The one read of an alarm page. It asks for the display fields (alarm name, last reading's
// metric and unit, the device's name) and, when the service predates them, asks again without
// them and remembers, so a rolling upgrade that leaves a viewer on an older device-management
// shows today's text instead of an error. (DashboardAlarms is the query that may be refused;
// DashboardAlarmsBase is the one it falls back to.) Only a schema refusal of those fields counts: any other
// failure (authorization, network) is the caller's to handle and is rethrown untouched.

import { gql } from '@devicechain/client';

import { ALARMS_QUERY, ALARMS_QUERY_BASE, type AlarmsQueryResult, type AlarmSearchCriteriaInput } from './alarm-doc';

const DISPLAY_FIELD = /cannot query field ["']?(?:alarmName|lastValueMetricKey|unit|originatorName)["']?(?: on type ["']?Alarm["']?)?/i;

function refusesDisplayFields(err: unknown): boolean {
  if (Array.isArray(err)) return err.some(refusesDisplayFields);
  if (!err || typeof err !== 'object') return false;
  const e = err as { message?: unknown; errors?: unknown; graphQLErrors?: unknown };
  if (typeof e.message === 'string' && DISPLAY_FIELD.test(e.message)) return true;
  return refusesDisplayFields(e.errors) || refusesDisplayFields(e.graphQLErrors);
}

let displayFieldsUnsupported = false;

/** Forget what was learned about the service (a new session may reach a newer one). */
export function resetAlarmDisplaySupport(): void {
  displayFieldsUnsupported = false;
}

export async function readAlarmPage(criteria: AlarmSearchCriteriaInput): Promise<AlarmsQueryResult> {
  if (!displayFieldsUnsupported) {
    try {
      return await gql('device-management', ALARMS_QUERY, { criteria });
    } catch (err) {
      // Schema negotiation words its refusal with the same text, so one test covers both.
      if (!refusesDisplayFields(err)) throw err;
      displayFieldsUnsupported = true;
    }
  }
  return gql('device-management', ALARMS_QUERY_BASE, { criteria });
}
