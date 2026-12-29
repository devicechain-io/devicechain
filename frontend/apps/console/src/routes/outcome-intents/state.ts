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

export type RunState = 'offered' | 'offerExpired' | 'awaiting' | 'active' | 'lapsed' | 'stopped';
/**
 * What a run is doing now. The deadlines are read again here because the answer may be a minute old: a
 * permission that has run out since is never shown as running.
 */
export function runState(run: OutcomeRun, now = Date.now()): RunState {
  if (!run.startedAt) return run.state === 'OFFERED' && !hasExpired(run.expiresAt, now) ? 'offered' : 'offerExpired';
  if (!isOpen(run)) return 'stopped';
  if (hasExpired(run.expiresAt, now) || hasExpired(run.confirmedUntil, now)) return 'lapsed';
  if (run.state === 'ACTIVE' && run.confirmedUntil) return 'active';
  return run.state === 'AWAITING_CONFIRMATION' ? 'awaiting' : 'lapsed';
}

export type ReviewState = 'open' | 'approved' | 'expired' | 'withdrawn';
export function reviewState(approval: NonNullable<OutcomePublication['approval']>, now = Date.now()): ReviewState {
  if (approval.state === 'REVOKED' || approval.revokedAt) return 'withdrawn';
  if (approval.state === 'REQUESTED' && !hasExpired(approval.reviewBy, now)) return 'open';
  return approval.state === 'APPROVED' && approval.expiresAt && !hasExpired(approval.expiresAt, now) ? 'approved' : 'expired';
}

export type Stage = 'active' | 'awaiting' | 'lapsed' | 'retired' | 'offered' | 'approved' | 'inReview' | 'stopped' | 'trialRefused' | 'reviewable' | 'trial';
/** Where one published version stands. `runs` are its own; what is open on a device always comes first. */
export function stageOf(row: OutcomePublication, runs: OutcomeRun[], now = Date.now()): Stage {
  const open = runs.filter(isOpen).map(run => runState(run, now));
  for (const state of ['active', 'awaiting', 'lapsed'] as const) if (open.includes(state)) return state;
  if (row.retired) return 'retired';
  const review = row.approval && reviewState(row.approval, now);
  if (review === 'open') return 'inReview';
  if (review === 'approved') {
    const run = runs.find(r => r.reviewDigest === rawDigest(row.approval!.digest));
    if (!run) return 'approved';
    const state = runState(run, now);
    if (state === 'offered' || state === 'stopped') return state;
  }
  if (runs.some(run => run.startedAt)) return 'stopped';
  if (row.trial && wasRefused(row.trial)) return 'trialRefused';
  return row.evidenceDigest ? 'reviewable' : 'trial';
}

const count = (list: { code: string; count: number }[], code: string) => list.find(entry => entry.code === code)?.count ?? 0;
/** A refusal ends a trial for good: only a new publication starts another. */
export const wasRefused = (trial: OutcomeTrial) => count(trial.actions, 'REFUSE') > 0;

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
const ENDS = ['USER', 'WAVE_ABORTED', 'TENANT_EXECUTION_OFF', 'INTENT_EXECUTION_OFF', 'PREVIEW_OFF', 'APPROVAL_WITHDRAWN', 'APPROVAL_EXPIRED',
  'AUTHORITY_REVOKED', 'DEPENDENCY_UNAVAILABLE', 'FAILURE_THRESHOLD', 'AMBIGUITY_THRESHOLD', 'TARGET_CHANGED', 'BASELINE_CHANGED',
  'EVIDENCE_UNAVAILABLE', 'BASELINE', 'EVIDENCE', 'UNIT', 'IMPLAUSIBLE', 'SETTING', 'CONFLICT', 'HISTORY', 'UNANSWERED', 'ACK',
  'REJECTED', 'PROGRESS', 'OVERSHOOT', 'REVERSAL', 'BOUND', 'POSTS', 'MOVEMENT'];

/** Why a decision of a trial came out as it did, as a key of the catalog. */
export function reasonKey(code: string, refused: boolean): string {
  if (refused && BOTH.includes(code)) return `either_${code}`;
  if (WAITS.includes(code)) return `wait_${code}`;
  return ENDS.includes(code) ? `end_${code}` : 'reasonUnknown';
}
/** Why a run ended, as a key of the catalog. */
export const stopKey = (code: string | null | undefined) => code && ENDS.includes(code) ? `end_${code}` : 'stopUnknown';
