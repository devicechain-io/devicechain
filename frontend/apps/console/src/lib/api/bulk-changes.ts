// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/device-management';
import type {
  BulkChangeQuery,
  BulkChangeLineSearchCriteria,
  BulkChangeSearchCriteria,
} from '@/gql/device-management/graphql';

export type BulkChange = NonNullable<BulkChangeQuery['bulkChange']>;

const BULK_CHANGES = graphql(`
  query BulkChanges($criteria: BulkChangeSearchCriteria!) {
    bulkChanges(criteria: $criteria) {
      results {
        token
        name
        kind
        dispatch
        evidence
        createdAt
        targetCount
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

const BULK_CHANGE = graphql(`
  query BulkChange($token: String!) {
    bulkChange(token: $token) {
      token
      name
      kind
      dispatch
      evidence
      createdAt
      initiator
      targetKind
      targetCount
      executor
      pauseReason
      holdCode
      holdSince
      lastProgressAt
      lastErrorCode
      contractVersion
      contractDigest
      progress {
        planned
        posted
        refused
        skipped
        cancelled
        confirmed
        serverApplied
        failed
        superseded
        ambiguous
        resolved
        awaitingEvidence
      }
    }
  }
`);

const BULK_CHANGE_CONTRACT = graphql(`
  query BulkChangeContract($token: String!) {
    bulkChange(token: $token) {
      contractDigest
      contract
    }
  }
`);

const BULK_CHANGE_LINES = graphql(`
  query BulkChangeLines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {
    bulkChangeLines(token: $token, criteria: $criteria) {
      results {
        ordinal
        targetToken
        redacted
        posting
        settlement
        code
        detail
        lastErrorCode
      }
      pagination {
        pageEnd
        totalRecords
      }
    }
  }
`);

export async function listBulkChanges(criteria: BulkChangeSearchCriteria) {
  const data = await gql('device-management', BULK_CHANGES, { criteria });
  return data.bulkChanges;
}

export async function getBulkChange(token: string) {
  const data = await gql('device-management', BULK_CHANGE, { token });
  return data.bulkChange;
}

export async function getBulkChangeContract(token: string, digest: string) {
  const { bulkChange } = await gql('device-management', BULK_CHANGE_CONTRACT, { token });
  if (!bulkChange || bulkChange.contractDigest !== digest) return null;
  return bulkChange.contract;
}

export async function listBulkChangeLines(token: string, criteria: BulkChangeLineSearchCriteria) {
  const data = await gql('device-management', BULK_CHANGE_LINES, { token, criteria });
  return data.bulkChangeLines;
}
