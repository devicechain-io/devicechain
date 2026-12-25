// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the published agent policy lets the caller approve. Apart from agent-policy.ts, which the
// navigation loads at start, so these documents stay out of the first download.

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/approval-standing';
import { refusedAsUnserved, unservedField } from './rolling-upgrade';

const STANDING = graphql(`
  query ApprovalStanding {
    agentApprovalAccess { instanceEnabled canApprove canApproveCommands mayConfirmOwn }
  }
`);
const STANDING_ALARMS_ONLY = graphql(`
  query ApprovalStandingAlarmsOnly {
    agentApprovalAccess { instanceEnabled canApprove }
  }
`);
const REFUSALS = [unservedField('AgentApprovalAccess', 'canApproveCommands'), unservedField('AgentApprovalAccess', 'mayConfirmOwn')];

export async function getApprovalStanding() {
  try {
    return (await gql('user-management', STANDING)).agentApprovalAccess;
  } catch (err) {
    if (!refusedAsUnserved(err, REFUSALS)) throw err;
  }
  // During an upgrade the previous release may answer. It cannot say, and unknown is never a yes.
  return { ...(await gql('user-management', STANDING_ALARMS_ONLY)).agentApprovalAccess, canApproveCommands: null, mayConfirmOwn: null };
}
export type ApprovalStanding = Awaited<ReturnType<typeof getApprovalStanding>>;
