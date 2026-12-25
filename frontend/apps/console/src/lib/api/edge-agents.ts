// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The gateway devices with what the edge agent signed in as each last reported (device-management).
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/device-management';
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

export async function listEdgeAgents(criteria: {
  pageNumber: number;
  pageSize: number;
}): Promise<EdgeAgentsQuery['edgeAgents']> {
  return (await gql('device-management', EDGE_AGENTS, { criteria })).edgeAgents;
}
