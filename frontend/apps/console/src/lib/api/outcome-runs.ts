// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What outcome intents (Preview) do on devices, as device-management serves it: offers, runs, Start and
// Stop. It answers without the automation service, so a run can be found and stopped while that is down.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/outcome-runs';
import type { OutcomeExecutionsQuery, OutcomeStopTargetsQuery } from '@/gql/outcome-runs/graphql';
import { servedAfterUpgrade, unservedField } from './rolling-upgrade';

export type OutcomeRun = OutcomeExecutionsQuery['outcomeExecutions']['rows'][number];
export type OutcomeStopTarget = OutcomeStopTargetsQuery['outcomeStopTargets']['rows'][number];

const PAGE = 100;
const MAX_PAGES = 10;
interface Page<T> { rows: T[]; nextCursor?: string | null }
/** Every row, up to a bound. `limited` says that more exist than were read. */
async function readAll<T>(read: (after?: string) => Promise<Page<T>>): Promise<{ rows: T[]; limited: boolean }> {
  const rows: T[] = [];
  let after: string | undefined;
  for (let page = 0; page < MAX_PAGES; page++) {
    const { rows: next, nextCursor } = await read(after);
    rows.push(...next);
    if (!nextCursor) return { rows, limited: false };
    after = nextCursor;
  }
  return { rows, limited: true };
}

const RUNS = graphql(`
  query OutcomeExecutions($token: String, $after: String, $first: Int!) {
    outcomeExecutions(token: $token, after: $after, first: $first) {
      rows {
        token version reviewDigest termsDigest spec state expiresAt startedBy startedAt confirmedUntil
        stoppedAt stopCode lastBulkChange pendingDelivery
      }
      nextCursor
    }
  }
`);
/** The offers and runs of one outcome intent, or of all. The server orders them by digest, not by time. */
export function listOutcomeRuns(token?: string) {
  return servedAfterUpgrade(unservedField('Query', 'outcomeExecutions'), () => readAll<OutcomeRun>(async after =>
    (await gql('device-management', RUNS, { token, after, first: PAGE })).outcomeExecutions));
}

const TARGETS = graphql(`
  query OutcomeStopTargets($after: String, $first: Int!) {
    outcomeStopTargets(after: $after, first: $first) { rows { token version reviewDigest } nextCursor }
  }
`);
/** Everything that can still be stopped. Needs device:write only, and works with acting switched off. */
export function listOutcomeStopTargets() {
  return servedAfterUpgrade(unservedField('Query', 'outcomeStopTargets'), () => readAll<OutcomeStopTarget>(async after =>
    (await gql('device-management', TARGETS, { after, first: PAGE })).outcomeStopTargets));
}

const START = graphql(`
  mutation StartOutcomeExecution($reviewDigest: String!, $termsDigest: String!) {
    startOutcomeExecution(reviewDigest: $reviewDigest, termsDigest: $termsDigest)
  }
`);
/** Starts exactly the offered terms the person read. */
export async function startOutcomeExecution({ reviewDigest, termsDigest }: Pick<OutcomeRun, 'reviewDigest' | 'termsDigest'>) {
  return (await servedAfterUpgrade(unservedField('Mutation', 'startOutcomeExecution'),
    () => gql('device-management', START, { reviewDigest, termsDigest }))).startOutcomeExecution;
}

const STOP = graphql(`
  mutation StopOutcomeExecution($reviewDigest: String!) {
    stopOutcomeExecution(reviewDigest: $reviewDigest)
  }
`);
/** Permanent, and harmless to repeat. */
export async function stopOutcomeExecution(reviewDigest: string) {
  return (await servedAfterUpgrade(unservedField('Mutation', 'stopOutcomeExecution'),
    () => gql('device-management', STOP, { reviewDigest }))).stopOutcomeExecution;
}

const POLICY = graphql(`
  query OutcomeExecutionPolicy {
    intentExecutionPolicy { available enabled }
  }
`);
/** Whether automatic changes may run at all: on the instance (`available`) and for this tenant (`enabled`). */
export async function getOutcomeExecutionPolicy() {
  return (await servedAfterUpgrade(unservedField('Query', 'intentExecutionPolicy'), () => gql('device-management', POLICY))).intentExecutionPolicy;
}
