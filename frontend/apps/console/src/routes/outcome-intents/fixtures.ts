// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the two services answer about outcome intents, for the component tests and the page review.
import type { OutcomePublication, OutcomeTrial } from '@/lib/api/outcome-intents';
import type { OutcomeRun } from '@/lib/api/outcome-runs';

const at = (minutes: number, now = Date.now()) => new Date(now + minutes * 60_000).toISOString();
export const DIGEST = `sha256:${'a1b2c3d4'.repeat(8)}`;
export const TERMS = `sha256:${'5e6f7a8b'.repeat(8)}`;

/** The equipment part of a rule, as a profile version declares it. */
export const DECLARATION = JSON.stringify({
  profileVersion: 'air-handler@3', measurement: 'room-temperature', unit: '°C', scale: 10, plausibleMin: -100, plausibleMax: 500,
  configKey: 'supply-setpoint', settingUnit: '°C', settingType: 'LONG', direction: 'DIRECT', minSetting: 16, maxSetting: 26, step: 1,
  maxAgeSeconds: 300, minIntervalSeconds: 1800, settleSeconds: 900, maxPosts: 4, maxMovement: 3,
  settingMeasurement: { name: 'supply-setpoint-actual', unit: '°C', scale: 10 }, minProgress: 2, responseDeadlineSeconds: 3600,
});
export const SPEC = JSON.stringify({ groupToken: 'room-201-unit', groupVersion: 2, deviceToken: 'ahu-201', low: 205, high: 225, ...JSON.parse(DECLARATION) });

export const trial = (change: Partial<OutcomeTrial> = {}): OutcomeTrial => ({
  since: at(-1500), firstAt: at(-1440), lastAt: at(-1), coveredMinutes: 1432, longestGapMinutes: 4, counts: true, fresh: true, ownerQualified: true,
  actions: [{ code: 'HOLD', count: 1210 }, { code: 'STEP', count: 3 }, { code: 'WAIT', count: 227 }],
  reasons: [{ code: 'STREAK', count: 40 }, { code: 'INTERVAL', count: 179 }, { code: 'EVIDENCE', count: 8 }],
  resetReason: null, refusal: null, decisionsDigest: `sha256:${'0f1e2d3c'.repeat(8)}`, baseline: '20', requiredApprovals: 1, ...change,
});
export const publication = (change: Partial<OutcomePublication> = {}): OutcomePublication => ({
  token: 'room-201-comfort', version: 3, spec: SPEC, specDigest: `sha256:${'9a8b7c6d'.repeat(8)}`, publisher: 'ann@example.com', publishedAt: at(-1500),
  retired: false, evidenceDigest: null, trial: trial(), approval: null, reviewedEvidence: null, ...change,
});
type Approval = NonNullable<OutcomePublication['approval']>;
export const approval = (change: Partial<Approval> = {}): Approval => ({
  digest: `outcome:${DIGEST}`, version: 3, round: 1, state: 'REQUESTED', requestedBy: 'ann@example.com', requestedAt: at(-30), reviewBy: at(1410),
  expiresAt: null, revokedAt: null, reviewers: [], ...change,
});
export const approved = () => approval({ state: 'APPROVED', reviewers: ['bea@example.com'], expiresAt: at(1380) });
export const run = (change: Partial<OutcomeRun> = {}): OutcomeRun => ({
  token: 'room-201-comfort', version: 3, reviewDigest: DIGEST, termsDigest: TERMS, spec: SPEC, state: 'OFFERED', expiresAt: at(1380), startedBy: null,
  startedAt: null, confirmedUntil: null, stoppedAt: null, stopCode: null, lastBulkChange: null, deliveryStatus: null, ...change,
});
export const active = (change: Partial<OutcomeRun> = {}) => run({
  state: 'ACTIVE', startedBy: 'cat@example.com', startedAt: at(-90), confirmedUntil: at(4), lastBulkChange: 'outcome-12-2', deliveryStatus: 'APPLIED', ...change,
});
export const minutes = at;
