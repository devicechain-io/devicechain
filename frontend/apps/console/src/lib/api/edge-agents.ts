// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The gateway devices with what the edge agent signed in as each last reported (device-management).
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/device-management';
import { refusedAsUnserved, unservedField } from '@/lib/api/rolling-upgrade';
import type { EdgeAgentsQuery } from '@/gql/device-management/graphql';

export type EdgeAgent = EdgeAgentsQuery['edgeAgents']['results'][number];

const EDGE_AGENTS = graphql(`
  query EdgeAgents($criteria: EdgeAgentSearchCriteria!) {
    edgeAgents(criteria: $criteria) {
      results {
        gateway {
          id
          token
          name
          enabled
        }
        deviceCount
        status {
          version
          os
          arch
          reportedAt
          overdue
          backlogEvents
          backlogBytes
          droppedEvents
          commandsEnabled
          waitingCommands
        }
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

/** Null while the service that answered is an older one that does not serve the agents yet. */
export async function listEdgeAgents(criteria: {
  pageNumber: number;
  pageSize: number;
}): Promise<EdgeAgentsQuery['edgeAgents'] | null> {
  try {
    return (await gql('device-management', EDGE_AGENTS, { criteria })).edgeAgents;
  } catch (err) {
    if (!refusedAsUnserved(err, [unservedField('Query', 'edgeAgents')])) throw err;
    return null;
  }
}
