// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import en from '@/i18n/locales/en/outcomeIntents.json';
import { active, approval, approved, minutes, publication, run, trial } from './fixtures';
import { reasonKey, reviewState, runState, stageOf, stopKey, trialMissing } from './state';

describe('what a run is doing', () => {
  it('leaves it to the server to say that a permission ended, whatever the clock of this computer', () => {
    expect(runState(active())).toBe('active');
    expect(runState(active({ confirmedUntil: minutes(-1) }))).toBe('due');
    expect(runState(active({ expiresAt: minutes(-1) }))).toBe('due');
    expect(runState(active({ confirmedUntil: null }))).toBe('lapsed');
    expect(runState(active({ state: 'EXPIRED' }))).toBe('lapsed');
  });
  it('tells an offer that ran out from a run that did', () => {
    expect(runState(run())).toBe('offered');
    expect(runState(run({ expiresAt: minutes(-1) }))).toBe('offered');
    expect(runState(run({ state: 'EXPIRED' }))).toBe('offerExpired');
    expect(runState(run({ state: 'AWAITING_CONFIRMATION', startedAt: minutes(-1) }))).toBe('awaiting');
    expect(runState(active({ state: 'CLOSED', stoppedAt: minutes(-1) }))).toBe('stopped');
  });
  it('does not take a state it does not know for acting', () => {
    expect(runState(active({ state: 'SOMETHING_NEW' }))).toBe('lapsed');
  });
});

describe('codes in words', () => {
  it('says the same for every way in which the device service gave no answer', () => {
    for (const code of ['NO_SEAM', 'SEAM_UNSERVED', 'SEAM_NO_ANSWER', 'SEAM_TIMEOUT', 'EVALUATION_DEADLINE']) expect(reasonKey(code, false)).toBe('wait_NO_ANSWER');
    expect(en.wait_NO_ANSWER).toBeTruthy();
  });
  it('knows why a run was ended when its readings were interrupted', () => {
    expect(stopKey('RESET_REQUIRED')).toBe('end_RESET_REQUIRED');
    expect(en.end_RESET_REQUIRED).toBeTruthy();
  });
});

describe('where a version stands', () => {
  it('puts what is open on a device first, also for a retired version', () => {
    expect(stageOf(publication({ retired: true }), [active()])).toBe('active');
    expect(stageOf(publication({ retired: true, trial: null }), [])).toBe('retired');
  });
  it('needs a current approval for an offer to be startable', () => {
    expect(stageOf(publication({ approval: approved() }), [run()])).toBe('offered');
    expect(stageOf(publication({ approval: approved() }), [])).toBe('approved');
    expect(stageOf(publication({ approval: approval({ state: 'EXPIRED' }) }), [run()])).toBe('trial');
    expect(stageOf(publication({ approval: { ...approved(), expiresAt: minutes(-1) } }), [])).toBe('approved');
  });
  it('goes from the trial to a review and stays stopped after a stop', () => {
    expect(stageOf(publication(), [])).toBe('trial');
    expect(stageOf(publication({ evidenceDigest: 'outcome:x' }), [])).toBe('reviewable');
    expect(stageOf(publication({ approval: approval() }), [])).toBe('inReview');
    expect(stageOf(publication({ evidenceDigest: 'outcome:x' }), [active({ state: 'CLOSED', stoppedAt: minutes(-5) })])).toBe('stopped');
    expect(stageOf(publication({ trial: trial({ actions: [{ code: 'REFUSE', count: 1 }] }) }), [])).toBe('trialRefused');
  });
  it('is not known without the whole history, unless something open was read', () => {
    for (const row of [publication(), publication({ approval: approved() }), publication({ retired: true })]) {
      expect(stageOf(row, [], false)).toBe('unknown');
      expect(stageOf(row, [active({ state: 'CLOSED', stoppedAt: minutes(-5) })], false)).toBe('unknown');
      expect(stageOf(row, [active()], false)).toBe('active');
    }
  });
  it('takes the state of a review from the server', () => {
    expect(reviewState(approval())).toBe('open');
    expect(reviewState(approval({ reviewBy: minutes(-1) }))).toBe('open');
    expect(reviewState(approval({ state: 'EXPIRED' }))).toBe('expired');
    expect(reviewState(approval({ state: 'REVOKED', revokedAt: minutes(-1) }))).toBe('withdrawn');
  });
});

describe('what a trial still lacks', () => {
  it('names each requirement on its own, and none when all are met', () => {
    expect(trialMissing(trial())).toEqual([]);
    expect(trialMissing(trial({ since: minutes(-600), coveredMinutes: 1295, longestGapMinutes: 31, fresh: false, ownerQualified: false })))
      .toEqual(['time', 'coverage', 'gap', 'fresh', 'owner']);
    expect(trialMissing(trial({ coveredMinutes: 1296, longestGapMinutes: 30, ownerQualified: null }))).toEqual(['ownerUnknown']);
  });
  it('says a refusal ends the trial, whatever else is met', () => {
    expect(trialMissing(trial({ actions: [{ code: 'REFUSE', count: 1 }] }))).toEqual(['refused']);
  });
});

describe('the words for a code', () => {
  it('has words for every code it claims to know', () => {
    const words = en as Record<string, string>;
    for (const code of ['SETTING', 'TIME', 'STALE', 'SETTLE', 'APPLIED', 'EVIDENCE', 'ORDER', 'STREAK', 'INTERVAL', 'PROGRESS', 'EVIDENCE_UNAVAILABLE',
      'BASELINE_CHANGED', 'RESET_REQUIRED']) expect(words[reasonKey(code, false)], code).toBeTruthy();
    for (const code of ['USER', 'WAVE_ABORTED', 'TENANT_EXECUTION_OFF', 'APPROVAL_WITHDRAWN', 'APPROVAL_EXPIRED', 'AUTHORITY_REVOKED', 'DEPENDENCY_UNAVAILABLE',
      'FAILURE_THRESHOLD', 'AMBIGUITY_THRESHOLD', 'TARGET_CHANGED', 'BASELINE_CHANGED', 'EVIDENCE_UNAVAILABLE', 'BASELINE', 'EVIDENCE', 'UNIT', 'IMPLAUSIBLE',
      'SETTING', 'CONFLICT', 'HISTORY', 'UNANSWERED', 'ACK', 'REJECTED', 'PROGRESS', 'OVERSHOOT', 'REVERSAL', 'BOUND', 'POSTS', 'MOVEMENT', 'PREVIEW_OFF']) {
      expect(stopKey(code), code).toBe(`end_${code}`); expect(words[stopKey(code)], code).toBeTruthy();
    }
    expect(words[reasonKey('SETTING', true)]).toBeTruthy();
    expect(stopKey('NEW_CODE')).toBe('stopUnknown');
    expect(reasonKey('NEW_CODE', false)).toBe('reasonUnknown');
  });
});
