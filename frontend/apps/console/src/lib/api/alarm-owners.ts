// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/alarm-owners';
import type { AlarmAssignmentsQuery, AlarmOwnerFilter, AlarmOwnerTarget } from '@/gql/alarm-owners/graphql';
import { refusedAsUnserved, unservedField } from './rolling-upgrade';
import { tenantSessionSignal } from '@/auth/tenantSession';
import type { listAlarms } from './alarms';
import { ownerAccess, ownerNames } from './alarm-directory';

const ASSIGNMENTS = graphql(`
  query AlarmAssignments($tokens: [String!]!) {
    alarmsByToken(tokens: $tokens) {
      token
      raisedTime
      assignment { cycleId revision owner ownerName mine state availability }
    }
  }
`);
const SET_OWNER = graphql(`
  mutation SetAlarmOwner($token: String!, $cycleId: String!, $expectedRevision: String!, $target: AlarmOwnerTarget!) {
    setAlarmOwner(token: $token, cycleId: $cycleId, expectedRevision: $expectedRevision, target: $target) { token }
  }
`);

export type Assignment = NonNullable<AlarmAssignmentsQuery['alarmsByToken'][number]['assignment']>;
export type { AlarmOwnerTarget };

// The raise time says which occurrence of the token an assignment belongs to.
type Found = Assignment & { raisedTime: AlarmAssignmentsQuery['alarmsByToken'][number]['raisedTime'] };

// Both views probe separately. An older pod can still refuse a later filtered
// read. Only an explicit choice sends the owner condition.
export async function readOwners(tokens: string[], needAccess: boolean) {
  if (!tokens.length) return null;
  let rows;
  try {
    rows = (await gql('device-management', ASSIGNMENTS, { tokens })).alarmsByToken;
  } catch (err) {
    if (refusedAsUnserved(err, [unservedField('Alarm', 'assignment')])) return null;
    throw err;
  }
  const assignments = new Map<string, Found>();
  for (const row of rows) {
    if (row.assignment) assignments.set(row.token, { ...row.assignment, raisedTime: row.raisedTime });
  }
  if (!assignments.size) return null;
  const access = needAccess && [...assignments.values()].some(a => a.mine != null)
    ? await ownerAccess().catch(() => null) : null;
  return { assignments, access };
}

export async function changeOwner(token: string, { cycleId, revision }: Assignment, target: AlarmOwnerTarget) {
  const session = tenantSessionSignal();
  const result = await gql('device-management', SET_OWNER, {
    token, cycleId, expectedRevision: revision, target,
  }, { ownsSession: () => !session.aborted });
  return result.setAlarmOwner?.token === token;
}

export type { AlarmOwnerFilter };

// A literal owner field forces validation even on a previous pod. Both maintenance
// choices and the ordinary list use this document once an owner has been chosen.
const FILTERED = graphql(`
  query AlarmsByOwner($pageNumber: Int!, $pageSize: Int!, $owner: AlarmOwnerFilter!, $state: String, $severity: String, $acknowledged: Boolean, $raisedDuringSuppression: Boolean) {
    alarms(criteria: { pageNumber: $pageNumber, pageSize: $pageSize, owner: $owner, state: $state, severity: $severity, acknowledged: $acknowledged, raisedDuringSuppression: $raisedDuringSuppression }) {
      results {
        id token originatorType originatorId originatorToken alarmKey metricKey state acknowledged severity
        raisedTime clearedTime acknowledgedTime acknowledgedBy lastValue
      }
      pagination { pageStart pageEnd totalRecords }
    }
  }
`);

export async function listOwnedAlarms(options: Parameters<typeof listAlarms>[0], owner: AlarmOwnerFilter, raisedDuringSuppression?: boolean) {
  return (await gql('device-management', FILTERED, { ...options, owner, raisedDuringSuppression })).alarms;
}

const HISTORY = graphql(`
  query AlarmOwnerHistory($token: String!, $after: String, $first: Int!) {
    alarmAssignmentHistory(token: $token, after: $after, first: $first) {
      results { cycleId revision changedAt actor previousOwner newOwner }
      endCursor hasMore
    }
  }
`);

export async function ownerHistory(token: string, after: string | null, members: boolean) {
  const session = tenantSessionSignal();
  const { alarmAssignmentHistory: page } = await gql('device-management', HISTORY, { token, after, first: 50 });
  const references = new Set<string>();
  if (members && !session.aborted) {
    for (const { actor, previousOwner, newOwner } of page.results) {
      if (actor) references.add(actor);
      if (previousOwner) references.add(previousOwner);
      if (newOwner) references.add(newOwner);
    }
  }
  const names = await ownerNames([...references]);
  return { ...page, names };
}
