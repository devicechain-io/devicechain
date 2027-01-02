// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { tenantSessionSignal } from '@/auth/tenantSession';
import { graphql } from '@/gql/alarm-directory';

const SESSION = graphql(`
  query AlarmOwnerAccess {
    alarmOwnerSession { canWrite canReadMembers }
  }
`);
const CANDIDATES = graphql(`
  query AlarmOwnerCandidates($pageNumber: Int!, $pageSize: Int!) {
    alarmOwnerCandidates(pageNumber: $pageNumber, pageSize: $pageSize) {
      members { reference displayName available }
      hasMore
    }
  }
`);

export async function ownerAccess() {
  return (await gql('user-management', SESSION)).alarmOwnerSession;
}

export async function ownerCandidates(pageNumber: number) {
  return (await gql('user-management', CANDIDATES, { pageNumber, pageSize: 25 })).alarmOwnerCandidates;
}

const MEMBERS = graphql(`
  query AlarmOwnerMembers($references: [String!]!) {
    alarmOwnerMembers(references: $references) { reference displayName }
  }
`);

export async function ownerNames(references: string[]) {
  const session = tenantSessionSignal();
  const names = new Map<string, string>();
  for (let i = 0; i < references.length; i += 100) {
    if (session.aborted) break;
    const batch = references.slice(i, i + 100);
    const data = await gql('user-management', MEMBERS, { references: batch }, {
      ownsSession: () => !session.aborted,
    }).catch(() => null);
    for (const member of data?.alarmOwnerMembers ?? []) {
      if (member.displayName) names.set(member.reference, member.displayName);
    }
  }
  return names;
}
