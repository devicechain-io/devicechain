// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/alarm-owners';
import type { AlarmAssignmentsQuery, AlarmOwnerTarget } from '@/gql/alarm-owners/graphql';
import { refusedAsUnserved, unservedField } from './rolling-upgrade';
import { tenantSessionSignal } from '@/auth/tenantSession';
import { ownerAccess } from './alarm-directory';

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

// Both alarm views use this batch as the probe. Even after a positive answer, the next
// request can hit an older pod. Keep all Preview fields out of list and export documents.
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
