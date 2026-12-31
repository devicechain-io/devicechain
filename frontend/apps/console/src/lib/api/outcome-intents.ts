// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Outcome intents (Preview), as the automation service serves them: publications, their 24-hour trial and
// their review. The previous release serves none of this; servedAfterUpgrade says so in words.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/outcome-intents';
import type { CheckOutcomeIntentQuery, OutcomeIntentsQuery, OutcomeReviewsWaitingQuery } from '@/gql/outcome-intents/graphql';
import { refusedAsUnserved, servedAfterUpgrade, unservedField } from './rolling-upgrade';

export type OutcomePublication = OutcomeIntentsQuery['outcomeIntents']['rows'][number];
export type OutcomeTrial = NonNullable<OutcomePublication['reviewedEvidence']>;
export type OutcomeApproval = NonNullable<OutcomePublication['approval']>;
export type OutcomeCheck = CheckOutcomeIntentQuery['checkOutcomeIntent'];
export type OutcomeWaiting = NonNullable<OutcomeReviewsWaitingQuery['intentApprovalsWaiting']['outcomes']>;

const LIST = graphql(`
  query OutcomeIntents($token: String, $version: Int, $reviewDigest: String, $after: String, $first: Int!) {
    outcomeIntents(token: $token, version: $version, reviewDigest: $reviewDigest, after: $after, first: $first) {
      rows {
        token version spec specDigest publisher publishedAt retired evidenceDigest
        trial { since firstAt lastAt coveredMinutes longestGapMinutes counts fresh ownerQualified actions { code count } reasons { code count } resetReason refusal decisionsDigest baseline requiredApprovals }
        approval { digest version round state requestedBy requestedAt reviewBy expiresAt revokedAt reviewers }
        reviewedEvidence { since firstAt lastAt coveredMinutes longestGapMinutes counts fresh ownerQualified actions { code count } reasons { code count } resetReason refusal decisionsDigest baseline requiredApprovals }
      }
      nextCursor
    }
  }
`);
/** One page of publications, by ID and then version, newest first. Read with Preview off as well. */
export async function listOutcomeIntents(filter: { token?: string; version?: number; reviewDigest?: string; after?: string; first?: number } = {}) {
  return (await servedAfterUpgrade(unservedField('Query', 'outcomeIntents'),
    () => gql('automation', LIST, { first: 25, ...filter }))).outcomeIntents;
}

const CHECK = graphql(`
  query CheckOutcomeIntent($token: String!, $spec: String!) {
    checkOutcomeIntent(token: $token, spec: $spec) {
      canonicalSpec specDigest nextVersion targetDigest profileVersion trialAllowed actingAvailable reasons
    }
  }
`);
export async function checkOutcomeIntent(token: string, spec: string) {
  return (await servedAfterUpgrade(unservedField('Query', 'checkOutcomeIntent'),
    () => gql('automation', CHECK, { token, spec }))).checkOutcomeIntent;
}

const PUBLISH = graphql(`
  mutation PublishOutcomeIntent($token: String!, $spec: String!, $expectedVersion: Int!, $targetDigest: String!) {
    publishOutcomeIntent(token: $token, spec: $spec, expectedVersion: $expectedVersion, targetDigest: $targetDigest) { version }
  }
`);
/** Publishes what `checked` answered about, and nothing else: its document, its version and its target. */
export async function publishOutcomeIntent(token: string, checked: Pick<OutcomeCheck, 'canonicalSpec' | 'nextVersion' | 'targetDigest'>) {
  return (await servedAfterUpgrade(unservedField('Mutation', 'publishOutcomeIntent'), () => gql('automation', PUBLISH, {
    token, spec: checked.canonicalSpec, expectedVersion: checked.nextVersion, targetDigest: checked.targetDigest,
  }))).publishOutcomeIntent;
}

const RETIRE = graphql(`
  mutation RetireOutcomeIntent($token: String!, $version: Int!) {
    retireOutcomeIntent(token: $token, version: $version)
  }
`);
export async function retireOutcomeIntent(token: string, version: number) {
  return (await servedAfterUpgrade(unservedField('Mutation', 'retireOutcomeIntent'),
    () => gql('automation', RETIRE, { token, version }))).retireOutcomeIntent;
}

const REQUEST = graphql(`
  mutation RequestOutcomeReview($token: String!, $version: Int!, $digest: String!) {
    requestIntentActivation(token: $token, version: $version, evidenceDigest: $digest, renew: false) { digest state }
  }
`);
/** Asks for a review of exactly the trial the person saw. Asking twice answers the review already stored. */
export async function requestOutcomeReview(token: string, version: number, digest: string) {
  return (await gql('automation', REQUEST, { token, version, digest })).requestIntentActivation;
}

const DECLINE = graphql(`
  mutation DeclineOutcomeReview($token: String!, $version: Int!, $digest: String!, $round: Int!) {
    declineOutcomeReview(token: $token, version: $version, approvalDigest: $digest, round: $round) { state }
  }
`);
export async function declineOutcomeReview(token: string, version: number, digest: string, round: number) {
  return (await servedAfterUpgrade(unservedField('Mutation', 'declineOutcomeReview'),
    () => gql('automation', DECLINE, { token, version, digest, round }))).declineOutcomeReview;
}

const PREPARE = graphql(`
  mutation PrepareOutcomeExecution($token: String!, $version: Int!, $digest: String!) {
    prepareIntentExecution(token: $token, version: $version, approvalDigest: $digest) { state termsDigest }
  }
`);
/** Hands the approved rule to the device service. Nothing starts. */
export async function prepareOutcomeExecution(token: string, version: number, digest: string) {
  return (await servedAfterUpgrade(unservedField('Mutation', 'prepareIntentExecution'),
    () => gql('automation', PREPARE, { token, version, digest }))).prepareIntentExecution;
}

const POLICY = graphql(`
  query OutcomeReviewPolicy {
    intentActuationPolicy { enabled }
  }
`);
/** Whether this tenant takes reviews of intents at all. */
export async function getOutcomeReviewPolicy() {
  return (await gql('automation', POLICY)).intentActuationPolicy;
}

const WAITING = graphql(`
  query OutcomeReviewsWaiting {
    intentApprovalsWaiting {
      outcomes {
        reviews { token requiredApprovals approval { digest version requestedBy requestedAt reviewBy reviewers } }
        limited
      }
    }
  }
`);
// An older pod serves the waiting list without outcomes, or no such list at all.
const NO_OUTCOMES_WAITING = [unservedField('IntentApprovalsWaiting', 'outcomes'), unservedField('Query', 'intentApprovalsWaiting')];
/**
 * The outcome reviews the caller may vote in, asked for in a request of its own: an older pod refuses the
 * whole document. It has no such reviews, so that one refusal means none waiting. Throws on any other failure,
 * and when the service could not read them (null).
 */
export async function getOutcomeReviewsWaiting(): Promise<OutcomeWaiting> {
  let outcomes;
  try { ({ outcomes } = (await gql('automation', WAITING)).intentApprovalsWaiting); } catch (err) {
    if (refusedAsUnserved(err, NO_OUTCOMES_WAITING)) return { reviews: [], limited: false };
    throw err;
  }
  if (!outcomes) throw new Error('The outcome reviews could not be read.');
  return outcomes;
}
