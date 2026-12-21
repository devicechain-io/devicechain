// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/bulk-changes';
import { refusedAsUnserved, unservedField } from '@/lib/api/rolling-upgrade';
import type {
  BulkChangeCreateRequest,
  BulkChangeReversalRequest,
  BulkChangeSafetyInput,
  BulkChangeLineSearchCriteria,
  BulkChangeSearchCriteria,
} from '@/gql/bulk-changes/graphql';

export type BulkChange = NonNullable<Awaited<ReturnType<typeof getBulkChange>>>;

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

graphql(`
  fragment BulkChangeDetailFields on BulkChange {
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
    reversalOf { token }
    safety { effectivePostsPerSecond effectiveFailureThreshold effectiveAmbiguityThreshold }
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
`);

const BULK_CHANGE = graphql(`
  query BulkChange($token: String!) {
    bulkChange(token: $token) {
      ...BulkChangeDetailFields
      lastErrorAt
      progress {
        retrying
      }
    }
  }
`);

const BULK_CHANGE_WITHOUT_RETRY_DIAGNOSTICS = graphql(`
  query BulkChangeWithoutRetryDiagnostics($token: String!) {
    bulkChange(token: $token) {
      ...BulkChangeDetailFields
    }
  }
`);

const RETRY_DIAGNOSTICS_REFUSALS = [
  unservedField('BulkChange', 'lastErrorAt'),
  unservedField('BulkChangeProgress', 'retrying'),
];

const BULK_CHANGE_CONTRACT = graphql(`
  query BulkChangeContract($token: String!) {
    bulkChange(token: $token) {
      contractDigest
      contract
    }
  }
`);

graphql(`
  fragment BulkChangeLineFields on BulkChangeLine {
    ordinal
    targetToken
    redacted
    posting
    settlement
    code
    detail
    lastErrorCode
  }
`);

const BULK_CHANGE_LINES = graphql(`
  query BulkChangeLines($token: String!, $criteria: BulkChangeLineSearchCriteria!) {
    bulkChangeLines(token: $token, criteria: $criteria) {
      results {
        ...BulkChangeLineFields
        lastErrorAt
      }
      pagination {
        pageEnd
        totalRecords
      }
    }
  }
`);

const BULK_CHANGE_LINES_WITHOUT_ERROR_TIME = graphql(`
  query BulkChangeLinesWithoutErrorTime($token: String!, $criteria: BulkChangeLineSearchCriteria!) {
    bulkChangeLines(token: $token, criteria: $criteria) {
      results {
        ...BulkChangeLineFields
      }
      pagination {
        pageEnd
        totalRecords
      }
    }
  }
`);

const LINE_ERROR_TIME_REFUSALS = [unservedField('BulkChangeLine', 'lastErrorAt')];

export async function listBulkChanges(criteria: BulkChangeSearchCriteria) {
  const data = await gql('device-management', BULK_CHANGES, { criteria });
  return data.bulkChanges;
}

export async function getBulkChange(token: string) {
  try {
    const data = await gql('device-management', BULK_CHANGE, { token });
    return data.bulkChange;
  } catch (err) {
    if (!refusedAsUnserved(err, RETRY_DIAGNOSTICS_REFUSALS)) throw err;
  }
  const { bulkChange } = await gql('device-management', BULK_CHANGE_WITHOUT_RETRY_DIAGNOSTICS, { token });
  return bulkChange && { ...bulkChange, lastErrorAt: null, progress: { ...bulkChange.progress, retrying: null } };
}

export async function getBulkChangeContract(token: string, digest: string) {
  const { bulkChange } = await gql('device-management', BULK_CHANGE_CONTRACT, { token });
  if (!bulkChange || bulkChange.contractDigest !== digest) return null;
  return bulkChange.contract;
}

export async function listBulkChangeLines(token: string, criteria: BulkChangeLineSearchCriteria) {
  try {
    const data = await gql('device-management', BULK_CHANGE_LINES, { token, criteria });
    return data.bulkChangeLines;
  } catch (err) {
    if (!refusedAsUnserved(err, LINE_ERROR_TIME_REFUSALS)) throw err;
  }
  const { bulkChangeLines } = await gql('device-management', BULK_CHANGE_LINES_WITHOUT_ERROR_TIME, { token, criteria });
  return { ...bulkChangeLines, results: bulkChangeLines.results.map((line) => ({ ...line, lastErrorAt: null })) };
}

const PLAN = graphql(`
  query PlanBulkChange($request: BulkChangeCreateRequest!) {
    planBulkChange(request: $request) {
      admittedCount
      refusedCount
      refusals { ordinal token code }
      planDigest
    }
  }
`);

const CREATE = graphql(`
  mutation CreateBulkChange($request: BulkChangeCreateRequest!) {
    createBulkChange(request: $request) { token planDigest }
  }
`);

const START = graphql(`
  mutation StartBulkChange($token: String!, $contractDigest: String!) {
    startBulkChange(token: $token, contractDigest: $contractDigest) { dispatch }
  }
`);

const PAUSE = graphql(`
  mutation PauseBulkChange($token: String!) {
    pauseBulkChange(token: $token) { dispatch }
  }
`);

const ABORT = graphql(`
  mutation AbortBulkChange($token: String!) {
    abortBulkChange(token: $token) { dispatch }
  }
`);

const PREVIEW_RESUME = graphql(`
  query PreviewBulkChangeResume($token: String!, $safety: BulkChangeSafetyInput) {
    previewBulkChangeResume(token: $token, safety: $safety) {
      withinContract thresholdStillExceeded contractDigest contract
    }
  }
`);

const RESUME = graphql(`
  mutation ResumeBulkChange($token: String!, $safety: BulkChangeSafetyInput, $contractDigest: String!) {
    resumeBulkChange(token: $token, safety: $safety, contractDigest: $contractDigest) { dispatch }
  }
`);

const PREVIEW_REVERSAL = graphql(`
  query PreviewBulkChangeReversal($request: BulkChangeReversalRequest!) {
    previewBulkChangeReversal(request: $request) {
      reversibleCount changedSinceCount redactedCount alreadyReversedCount notPostedCount planDigest
    }
  }
`);

const REVERSE = graphql(`
  mutation ReverseBulkChange($request: BulkChangeReversalRequest!) {
    reverseBulkChange(request: $request) { token planDigest }
  }
`);

export async function planBulkChange(request: BulkChangeCreateRequest) {
  return (await gql('device-management', PLAN, { request })).planBulkChange;
}

export async function createBulkChange(request: BulkChangeCreateRequest) {
  return (await gql('device-management', CREATE, { request })).createBulkChange;
}

export function startBulkChange(token: string, contractDigest: string) {
  return gql('device-management', START, { token, contractDigest });
}

export function pauseBulkChange(token: string) {
  return gql('device-management', PAUSE, { token });
}

export function abortBulkChange(token: string) {
  return gql('device-management', ABORT, { token });
}

export async function previewBulkChangeResume(token: string, safety: BulkChangeSafetyInput) {
  return (await gql('device-management', PREVIEW_RESUME, { token, safety })).previewBulkChangeResume;
}

export function resumeBulkChange(token: string, safety: BulkChangeSafetyInput, contractDigest: string) {
  return gql('device-management', RESUME, { token, safety, contractDigest });
}

export async function previewBulkChangeReversal(request: BulkChangeReversalRequest) {
  return (await gql('device-management', PREVIEW_REVERSAL, { request })).previewBulkChangeReversal;
}

export async function reverseBulkChange(request: BulkChangeReversalRequest) {
  return (await gql('device-management', REVERSE, { request })).reverseBulkChange;
}
