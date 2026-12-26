// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/device-management';
import type { BulkChangeProposalQuery } from '@/gql/device-management/graphql';
import { orStillUpgrading, unservedField } from '@/lib/api/rolling-upgrade';

export type BulkChangeProposal = NonNullable<BulkChangeProposalQuery['agentProposal']['bulkChange']>;

// Asked only for a bulk-change proposal, never in the reads alarm reviews use: during an upgrade
// an older server does not know these fields and would refuse the whole request.
const BULK = graphql(`
  query BulkChangeProposal($token: String!) {
    agentProposal(token: $token) {
      resultRef
      bulkChange { name kind change contractDigest maxPostsPerSecond failureThreshold ambiguityThreshold settleDeadlineSeconds currentValues { digest changed values { value valueType deviceCount } } }
    }
  }
`);

const BULK_UNSERVED = [unservedField('AgentProposal', 'resultRef'), unservedField('AgentProposal', 'bulkChange')];

/** The platform's own plan behind a bulk-change proposal, and the bulk change it became. */
export async function getBulkChangeProposal(token: string) {
  return (await orStillUpgrading(gql('device-management', BULK, { token }), BULK_UNSERVED)).agentProposal;
}
