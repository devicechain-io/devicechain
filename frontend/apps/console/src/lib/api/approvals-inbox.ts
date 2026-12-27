// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The approvals inbox's own documents, in their own generated module so their text stays out of the
// first download. Everything a person then DECIDES goes through the area's existing API module.

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/approvals-inbox';

const AUTOMATION = graphql(`
  query AutomationApprovalsWaiting {
    automationApprovalsWaiting {
      reviews { token profileToken ruleToken kind outcome createdBy createdAt approvals requiredApprovals }
      policyChanges { token profileToken proposedBy proposedAt effectiveAt }
      limited
    }
  }
`);
/** The change reviews and protection changes the caller may approve now. */
export async function getAutomationApprovalsWaiting() {
  return (await gql('device-management', AUTOMATION)).automationApprovalsWaiting;
}

const BULK_CHANGES = graphql(`
  query BulkChangesWaiting($criteria: BulkChangeSearchCriteria!) {
    bulkChanges(criteria: $criteria) {
      results { token name kind dispatch targetKind targetCount initiator createdAt expiresAt }
      pagination { totalRecords }
    }
  }
`);
/** Planned bulk changes that a person has yet to start. */
export async function getBulkChangesWaiting(page: { pageNumber: number; pageSize: number }) {
  return (await gql('device-management', BULK_CHANGES, { criteria: { ...page, dispatch: 'READY' } })).bulkChanges;
}

const BULK_CHANGE = graphql(`
  query BulkChangeWaiting($token: String!) {
    bulkChange(token: $token) { token name kind dispatch targetKind targetCount initiator createdAt expiresAt }
  }
`);
/** One bulk change, for an item that a cut-short list no longer shows. */
export async function getBulkChangeWaiting(token: string) {
  return (await gql('device-management', BULK_CHANGE, { token })).bulkChange;
}
