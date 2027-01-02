// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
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
