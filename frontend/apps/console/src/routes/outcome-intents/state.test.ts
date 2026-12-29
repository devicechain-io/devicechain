// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import en from '@/i18n/locales/en/outcomeIntents.json';
import { outcomeAccess } from './access';
import { active, approval, approved, DECLARATION, minutes, publication, run, SPEC, trial } from './fixtures';
import { buildSpec, formatDecimal, formatScaled, fromScaled, readEquipment, readRule, toScaled } from './spec';
import { reasonKey, reviewState, runState, stageOf, stopKey, trialMissing } from './state';

describe('exact numbers', () => {
  it('keeps every digit of a 64-bit number', () => {
    const rule = readRule(SPEC.replace('"high":225', '"high":9223372036854775807'))!;
    expect(rule.high).toBe('9223372036854775807');
    expect(fromScaled(rule.high, '10')).toBe('922337203685477580.7');
    expect(formatDecimal('922337203685477580.7')).toBe('922,337,203,685,477,580.7');
  });
  it('turns what a person types into the scaled whole number, or refuses it', () => {
    expect(toScaled('20.5', '10')).toBe('205');
    expect(toScaled('-.5', '10')).toBe('-5');
    expect(toScaled('20.55', '10')).toBeNull();
    expect(toScaled('0.25', '4')).toBe('1');
    expect(toScaled('', '10')).toBeNull();
    expect(toScaled('1e3', '10')).toBeNull();
    expect(fromScaled('-205', '10')).toBe('-20.5');
  });
  it('gives what 18 decimals cannot hold as an exact fraction, never as zero', () => {
    expect(formatScaled('1', '2000000000000000000')).toBe('1/2,000,000,000,000,000,000');
    expect(formatScaled('-10', '3')).toBe('-10/3');
    expect(formatScaled('4', '6')).toBe('2/3');
    expect(formatScaled('1', '1000000000000000000')).toBe('0.000000000000000001');
    expect(formatScaled('205', '10')).toBe('20.5');
  });
  it('does not take digits inside a text for a number', () => {
    expect(readRule(SPEC.replace('ahu-201', 'unit \\"7\\": 12'))!.deviceToken).toBe('unit "7": 12');
  });
  it('sends the declaration as it was published, beside what was chosen', () => {
    const exact = DECLARATION.replace('"plausibleMax":500', '"plausibleMax":9007199254740993');
    const spec = buildSpec(exact, { groupToken: 'g', groupVersion: 1, deviceToken: 'd', low: '205', high: '225' });
    expect(spec).toContain('"plausibleMax":9007199254740993');
    expect(JSON.parse(spec)).toMatchObject({ groupToken: 'g', groupVersion: 1, deviceToken: 'd', low: 205, high: 225, profileVersion: 'air-handler@3' });
  });
  it('does not read a declaration that lacks a part', () => {
    expect(readEquipment(DECLARATION)).not.toBeNull();
    expect(readEquipment(DECLARATION.replace('"step":1,', ''))).toBeNull();
    expect(readEquipment('[]')).toBeNull();
    expect(readEquipment(null)).toBeNull();
  });
});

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

describe('access', () => {
  const claims = (authorities: string[], more: object = {}) => ({ tenant: 'acme', username: 'ann', roles: [], authorities, typ: 'access', ...more });
  it('opens the page for a person who may only stop', () => {
    expect(outcomeAccess(claims(['device:write']))).toMatchObject({ page: true, stop: true, read: false, create: false });
  });
  it('refuses a member limited to a customer, and an agent, all of it', () => {
    for (const more of [{ scopeAnchors: ['customer:acme'] }, { agentOrigin: true }]) {
      expect(Object.values(outcomeAccess(claims(['*'], more)))).not.toContain(true);
    }
    expect(outcomeAccess(null).page).toBe(false);
  });
  it('lets a superuser in the tenant read, retire and stop, but not create', () => {
    expect(outcomeAccess(claims(['*'], { actingAsSuperuser: true }))).toMatchObject({ read: true, retire: true, stop: true, create: false, superuser: true });
  });
});
