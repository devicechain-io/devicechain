// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/automation';
import type { IntentReviewQuery } from '@/gql/automation/graphql';

const WAITING = graphql(`
  query IntentApprovalsWaiting {
    intentApprovalsWaiting {
      reviews { token cohortSize requiredApprovals approval { digest version requestedBy requestedAt reviewBy reviewers } }
      limited
    }
  }
`);
/** The intent reviews the caller may vote in now. */
export async function getIntentApprovalsWaiting() {
  return (await gql('automation', WAITING)).intentApprovalsWaiting;
}

const REVIEW = graphql(`
  query IntentReview($token: String!, $version: Int!, $digest: String!) {
    intent(token: $token) { token name description owner }
    intentVersions(token: $token, criteria: { pageNumber: 1, pageSize: 100 }) { results { version spec specDigest publishedBy createdAt } }
    previewIntentActivation(token: $token, version: $version, approvalDigest: $digest) {
      digest version specDigest cohortSize requiredApprovals maxDevicesPerWave maxWavesPerHour maxOpenWaves
      shadowReport { from to plansRecorded wouldBeBulkChanges wouldBeLines refusals { code count } }
      approval { digest version round state requestedBy requestedAt reviewBy expiresAt reviewers }
    }
  }
`);
/** One review: its pinned evidence and receipt, and the exact published document they cover. */
export async function getIntentReview(token: string, version: number, digest: string) {
  const { intent, intentVersions, previewIntentActivation: evidence }: IntentReviewQuery =
    await gql('automation', REVIEW, { token, version, digest });
  const published = intentVersions.results.find(v => v.version === evidence.version && v.specDigest === evidence.specDigest);
  return { intent, evidence, published: published ?? null };
}

const APPROVE = graphql(`
  mutation ApproveIntentActivation($token: String!, $version: Int!, $digest: String!, $round: Int!) {
    approveIntentActivation(token: $token, version: $version, approvalDigest: $digest, round: $round) { state }
  }
`);
export async function approveIntentReview(token: string, version: number, digest: string, round: number) {
  return (await gql('automation', APPROVE, { token, version, digest, round })).approveIntentActivation;
}

const REVOKE = graphql(`
  mutation RevokeIntentApproval($token: String!, $digest: String!) {
    revokeIntentApproval(token: $token, approvalDigest: $digest) { state }
  }
`);
export async function revokeIntentReview(token: string, digest: string) {
  return (await gql('automation', REVOKE, { token, digest })).revokeIntentApproval;
}
