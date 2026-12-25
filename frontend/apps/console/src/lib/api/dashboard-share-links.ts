// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/dashboard-management';
import type { DashboardShareLinkInput, ListDashboardShareLinksQuery } from '@/gql/dashboard-management/graphql';

export type PublicDashboardLink = ListDashboardShareLinksQuery['dashboardShareLinks'][number];

graphql(`
  fragment DashboardShareLinkMetadata on DashboardShareLink {
    id
    customerToken
    version
    createdAt
    expiresAt
    revokedAt
  }
`);

const LIST_LINKS = graphql(`
  query ListDashboardShareLinks($token: String!, $offset: Int!) {
    dashboardShareLinks(token: $token, offset: $offset) {
      ...DashboardShareLinkMetadata
    }
  }
`);

const CREATE_LINK = graphql(`
  mutation IssueDashboardShareLink($input: DashboardShareLinkInput!) {
    createDashboardShareLink(input: $input) {
      link { ...DashboardShareLinkMetadata }
      credential
    }
  }
`);

const REVOKE_LINK = graphql(`
  mutation RevokeDashboardShareLink($id: ID!) {
    revokeDashboardShareLink(id: $id) {
      ...DashboardShareLinkMetadata
    }
  }
`);

export const shareLinkPageSize = 100;

export async function listDashboardShareLinks(token: string, offset = 0) {
  const result = await gql('dashboard-management', LIST_LINKS, { token, offset });
  return result.dashboardShareLinks;
}

export async function createDashboardShareLink(input: DashboardShareLinkInput, signal: AbortSignal) {
  const result = await gql('dashboard-management', CREATE_LINK, { input }, { signal });
  return result.createDashboardShareLink;
}

export async function revokeDashboardShareLink(id: string) {
  const result = await gql('dashboard-management', REVOKE_LINK, { id });
  return result.revokeDashboardShareLink;
}
