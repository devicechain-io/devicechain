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
