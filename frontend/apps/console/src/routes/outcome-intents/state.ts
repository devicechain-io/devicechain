// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { OutcomePublication, OutcomeTrial } from '@/lib/api/outcome-intents';
import type { OutcomeRun } from '@/lib/api/outcome-runs';
import { hasExpired } from '@/lib/hooks/use-expired';

export const TRIAL_MINUTES = 1440;
export const TRIAL_COVERED = 1296;
export const TRIAL_GAP = 30;
const DAY_MS = 24 * 60 * 60 * 1000;

/** The automation service names a review `outcome:sha256:…`, device-management `sha256:…`. */
export const rawDigest = (digest: string) => digest.replace(/^outcome:/, '');

/** Started and not closed: it can still be stopped, whether or not it may act right now. */
export const isOpen = (run: OutcomeRun) => !!run.startedAt && !run.stoppedAt && run.state !== 'CLOSED';

export type RunState = 'offered' | 'offerExpired' | 'awaiting' | 'active' | 'due' | 'lapsed' | 'stopped';
/**
 * What a run is doing now. Only the server says that a permission ended, by its own clock. When the clock of
 * this computer is past a deadline of a run the server calls active, its confirmation is due, and no more.
 */
export function runState(run: OutcomeRun, now = Date.now()): RunState {
  if (!run.startedAt) return run.state === 'OFFERED' ? 'offered' : 'offerExpired';
  if (!isOpen(run)) return 'stopped';
  if (run.state === 'ACTIVE' && run.confirmedUntil) return hasExpired(run.confirmedUntil, now) || hasExpired(run.expiresAt, now) ? 'due' : 'active';
  return run.state === 'AWAITING_CONFIRMATION' ? 'awaiting' : 'lapsed';
}

export type ReviewState = 'open' | 'approved' | 'expired' | 'withdrawn';
/** The state of a review as the server gave it, by its own clock. */
export function reviewState(approval: NonNullable<OutcomePublication['approval']>): ReviewState {
  if (approval.state === 'REVOKED' || approval.revokedAt) return 'withdrawn';
  if (approval.state === 'REQUESTED') return 'open';
  return approval.state === 'APPROVED' && approval.expiresAt ? 'approved' : 'expired';
}

export type Stage = 'unknown' | 'active' | 'due' | 'awaiting' | 'lapsed' | 'retired' | 'offered' | 'approved' | 'inReview' | 'stopped' | 'trialRefused' | 'reviewable' | 'trial';
/**
 * Where one published version stands. `runs` are its own; what is open on a device always comes first. Unless
 * they are `complete`, one that was not read may be open, so everything else is not known.
 */
export function stageOf(row: OutcomePublication, runs: OutcomeRun[], complete = true): Stage {
  const open = runs.filter(isOpen).map(run => runState(run));
  for (const state of ['active', 'due', 'awaiting', 'lapsed'] as const) if (open.includes(state)) return state;
  if (!complete) return 'unknown';
  if (row.retired) return 'retired';
  const review = row.approval && reviewState(row.approval);
  if (review === 'open') return 'inReview';
  if (review === 'approved') {
    const run = runs.find(r => r.reviewDigest === rawDigest(row.approval!.digest));
    if (!run) return 'approved';
    const state = runState(run);
    if (state === 'offered' || state === 'stopped') return state;
  }
  if (runs.some(run => run.startedAt)) return 'stopped';
  if (row.trial && wasRefused(row.trial)) return 'trialRefused';
  return row.evidenceDigest ? 'reviewable' : 'trial';
}

const count = (list: { code: string; count: number }[], code: string) => list.find(entry => entry.code === code)?.count ?? 0;
/** A refusal ends a trial for good: only a new publication starts another. The counts forget it after a day. */
export const wasRefused = (trial: OutcomeTrial) => !!trial.refusal || count(trial.actions, 'REFUSE') > 0;

export type Missing = 'refused' | 'reset' | 'time' | 'coverage' | 'gap' | 'fresh' | 'owner' | 'ownerUnknown';
/** What still keeps this trial from a review, in the order a person would look at it. */
export function trialMissing(trial: OutcomeTrial): Missing[] {
  const out: Missing[] = [];
  if (wasRefused(trial)) return ['refused'];
  if (trial.resetReason === 'RESET_REQUIRED') out.push('reset');
  if (!trial.lastAt || Date.parse(trial.lastAt) < trialEnds(trial)) out.push('time');
  if (trial.coveredMinutes < TRIAL_COVERED) out.push('coverage');
  if (trial.longestGapMinutes > TRIAL_GAP) out.push('gap');
  if (!trial.fresh) out.push('fresh');
  if (trial.ownerQualified == null) out.push('ownerUnknown');
  else if (!trial.ownerQualified) out.push('owner');
  return out;
}
/** The earliest the trial can be complete, in milliseconds. */
export const trialEnds = (trial: OutcomeTrial) => Date.parse(trial.since) + DAY_MS;

// The report counts actions and reasons apart. These two codes mean one thing on a wait and another on a
// refusal, so once a trial has a refusal they are worded as either.
const BOTH = ['SETTING', 'EVIDENCE'];
const WAITS = ['SETTING', 'TIME', 'STALE', 'SETTLE', 'APPLIED', 'EVIDENCE', 'ORDER', 'STREAK', 'INTERVAL', 'PROGRESS',
  'EVIDENCE_UNAVAILABLE', 'BASELINE_CHANGED', 'RESET_REQUIRED'];
// Why the device service gave no answer in a minute: one thing to a reader, and the code is shown beside it.
const NO_ANSWER = ['NO_SEAM', 'SEAM_UNSERVED', 'SEAM_PAGE_TOO_LARGE', 'SEAM_NO_ANSWER', 'SEAM_BUSY', 'SEAM_TIMEOUT', 'EVALUATION_DEADLINE'];
const ENDS = ['USER', 'WAVE_ABORTED', 'TENANT_EXECUTION_OFF', 'INTENT_EXECUTION_OFF', 'PREVIEW_OFF', 'APPROVAL_WITHDRAWN', 'APPROVAL_EXPIRED',
  'AUTHORITY_REVOKED', 'DEPENDENCY_UNAVAILABLE', 'FAILURE_THRESHOLD', 'AMBIGUITY_THRESHOLD', 'TARGET_CHANGED', 'BASELINE_CHANGED',
  'EVIDENCE_UNAVAILABLE', 'BASELINE', 'EVIDENCE', 'UNIT', 'IMPLAUSIBLE', 'SETTING', 'CONFLICT', 'HISTORY', 'UNANSWERED', 'ACK',
  'REJECTED', 'RESET_REQUIRED', 'PROGRESS', 'OVERSHOOT', 'REVERSAL', 'BOUND', 'POSTS', 'MOVEMENT'];

/** Why a decision of a trial came out as it did, as a key of the catalog. */
export function reasonKey(code: string, refused: boolean): string {
  if (refused && BOTH.includes(code)) return `either_${code}`;
  if (WAITS.includes(code)) return `wait_${code}`;
  if (NO_ANSWER.includes(code)) return 'wait_NO_ANSWER';
  return ENDS.includes(code) ? `end_${code}` : 'reasonUnknown';
}
/** Why a run ended, as a key of the catalog. */
export const stopKey = (code: string | null | undefined) => code && ENDS.includes(code) ? `end_${code}` : 'stopUnknown';
