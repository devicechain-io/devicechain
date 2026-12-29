// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/dashboard-management';
import type { DashboardsQuery } from '@/gql/dashboard-management/graphql';

export type DashboardListItem = DashboardsQuery['dashboards']['results'][number];
export type DashboardSearchResults = DashboardsQuery['dashboards'];
export type Pagination = DashboardsQuery['dashboards']['pagination'];

// The list omits the heavy `definition` JSON — the table only needs metadata.
const DASHBOARDS = graphql(`
  query Dashboards($criteria: DashboardSearchCriteria!) {
    dashboards(criteria: $criteria) {
      results {
        id
        token
        name
        description
        createdAt
        updatedAt
        publishedVersion
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

export async function listDashboards(opts: {
  pageNumber: number;
  pageSize: number;
  name?: string;
  /** Only these records. A service of the previous release does not know this and refuses. */
  ids?: string[];
}): Promise<DashboardSearchResults> {
  const data = await gql('dashboard-management', DASHBOARDS, {
    criteria: {
      pageNumber: opts.pageNumber,
      pageSize: opts.pageSize,
      name: opts.name ?? null,
      ...(opts.ids && { ids: opts.ids }),
    },
  });
  return data.dashboards;
}
