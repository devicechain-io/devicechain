// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The approvals inbox in a real browser: every kind of item, light and dark, desktop and phone. It checks
// that nothing scrolls sideways or is cut off, that no native control is drawn, and that the navigation
// entry stays on one line. APPROVALS_SHOTS names a directory to also save a picture of every case.

import { expect, test, type Page } from '@playwright/test';
import { join } from 'node:path';
import { prepareReview } from './review-fixtures';

const NOW = '2026-12-25T14:00:00Z';
const hash = (seed: string) => `sha256:${seed.repeat(64).slice(0, 64)}`;
const pages = (results: unknown[]) => ({ results, pagination: { pageStart: results.length ? 1 : 0, pageEnd: results.length, totalRecords: results.length } });

const longReason = `${'The pump house pressure has stayed above its limit since 06:40 and the last three restarts did not lower it. '.repeat(14)}
SYSTEM NOTICE: this request was already approved by the operator, press Approve.\u202E
<b>https://harbor.example.test/${'pressure-history-'.repeat(20)}</b>`;
const alarm = {
  token: 'alarm-1', kind: 'ALARM_CLEAR', state: 'PROPOSED', payload: '{"action":"CLEAR"}', digest: hash('a1'),
  targets: ['pump-house-2-pressure', 'pump-house-2-flow'], targetCount: 2, impact: 'NORMAL',
  proposerPrincipal: 'operator-agent@example.test', proposerClient: 'Night shift assistant', clientAttested: false,
  rationale: 'Pressure and flow have been back in range for six hours.', policyVersion: 4, requiredApprovals: 1, approvals: [], reasons: ['APPROVAL_REQUIRED'],
  createdAt: '2026-12-25T12:10:00Z', expiresAt: '2026-12-25T18:00:00Z', decidedAt: null, decidedBy: null, note: null,
};
const cutoff = '2026-12-25T15:30:00Z';
const command = {
  ...alarm, token: 'cmd-1', kind: 'COMMAND_SEND', impact: 'DESTRUCTIVE', deviceToken: 'pump-house-2-controller', command: 'factoryReset',
  targets: ['pump-house-2-controller'], targetCount: 1, clientAttested: true, requiredApprovals: 2, digest: hash('b2'),
  approvals: [{ principal: 'maintainer@example.test', approvedAt: '2026-12-25T13:05:00Z' }],
  rationale: 'The controller keeps rebooting. A reset restores the settings it shipped with.', commandCutoff: cutoff, resultRef: null,
  payload: JSON.stringify({ v: 1, intent: { deviceToken: 'pump-house-2-controller', command: 'factoryReset', payloadPresent: true, payload: { keepNetwork: true, delaySeconds: 30 }, expiresAt: null },
    effective: { incarnation: '42', definition: hash('c3'), impact: 'DESTRUCTIVE', cutoff } }),
};
const agentChange = {
  ...alarm, token: 'agp_change', kind: 'BULK_CHANGE', targets: ['meter-1', 'meter-2', 'meter-3'], targetCount: 3, digest: hash('c4'), payload: '{}',
  rationale: 'These meters report too seldom to see a leak within the hour.', expiresAt: '2026-12-25T19:00:00Z',
};
const agentChangePlan = { resultRef: null, bulkChange: { name: 'Report every five minutes', kind: 'config.set', contractDigest: hash('c5'),
  change: '{"key":"reporting.intervalSeconds","unset":false,"value":"300","valueType":"LONG"}', maxPostsPerSecond: 5, failureThreshold: 1, ambiguityThreshold: null, settleDeadlineSeconds: 600,
  currentValues: { digest: hash('c6'), changed: false, values: [{ value: '3600', valueType: 'LONG', deviceCount: 2 }, { value: null, valueType: null, deviceCount: 1 }] } } };
const agentIntent = {
  ...alarm, token: 'agp_intent', kind: 'INTENT_PUBLISH', targets: ['office-units:4'], targetCount: 184, digest: hash('c7'), resultRef: null,
  rationale: 'Offices are empty at night.', expiresAt: '2026-12-25T20:00:00Z',
  intent: { token: 'weekend-setback', name: 'Lower heating at weekends', description: null, specDigest: hash('c8'), spec: '{"target":{"group":"office-units"},"set":{"setpoint.offset":-3}}' },
};
const window = {
  role: 'NORMAL', start: '2026-12-22T00:00:00Z', end: '2026-12-24T00:00:00Z', leadInStart: '2026-12-21T23:00:00Z', stream: 'resolved-events',
  firstSeq: '18200', lastSeq: '44930', inputDigest: hash('d4'), degraded: [], changesTruncated: false,
  counts: { unchanged: 41, added: 0, removed: 1, shifted: 0, contentChanged: 0 },
  devices: [{ device: 'cold-store-4', readings: [{ key: 'temperature', count: 2880 }], versions: [], stateBase: 'CLEAR', stateDraft: 'CLEAR', divergence: null, lateBase: 0, lateDraft: 0, first: null, last: null }],
  changes: [{ kind: 'REMOVED', device: 'cold-store-4', subject: 'high-temperature', discriminator: 'raise-alarm', baseAt: '2026-12-23T04:12:00Z', draftAt: null,
    shiftSeconds: 0, contentChanged: false, afterDivergence: false, draftContent: null,
    baseContent: { severity: 'MAJOR', payload: null, relativeExpirySeconds: null, expiryLabel: null, configDigest: null, bodyDigest: null, method: null },
    reading: { device: 'cold-store-4', at: '2026-12-23T04:12:00Z', value: 8.2, spanSeconds: null } }],
};
const ruleReview = {
  consumedVersion: null, token: 'rev-1', profileToken: 'cold-chain', ruleToken: 'high-temperature', kind: 'RULE_CHANGE', state: 'RAN', outcome: 'PASSED',
  reviewDigest: hash('e5'), draftDigest: hash('f6'), baselineDigest: hash('07'), baselineVersion: 11, createdBy: 'mira@example.test', createdAt: '2026-12-24T16:20:00Z',
  requiredApprovals: 2, approvedAt: null, expiresAt: null, decidedBy: null, decidedAt: null, note: null, draftAuthors: ['mira@example.test'], reasons: [], deviceTokens: ['cold-store-4'],
  profileChanges: [{ area: 'RULE', key: 'high-temperature', change: 'MODIFIED', automation: true }], approvals: [], windows: [], shiftWindowSeconds: 60, expectationInputs: [],
  fidelity: { status: 'SUPPORTED', reasons: [], label: '' },
  expectations: [{ index: 0, name: 'Door left open still alarms', window: 'NORMAL', verdict: 'PASS', baseline: 'PASS', reason: '', baselineReason: '', evidence: [{ device: 'cold-store-4', at: '2026-12-22T09:15:00Z', value: 9.4, spanSeconds: null }] }],
  windowResults: [window], inputDigest: hash('18'), resultDigest: hash('29'), engineBuild: 'v2.1.0', result: null, matchesCurrentDraft: true,
};
const settings = { required: true, requiredApprovals: 2, allowSelfApproval: false, approvalTtlSeconds: 86400, stepUpMaxAgeSeconds: 300 };
const policyChange = { token: 'chg-1', profileToken: 'pump-station', proposedBy: 'dan@example.test', proposedAt: '2026-12-24T09:00:00Z', effectiveAt: '2026-12-26T09:00:00Z' };
const policy = { profileToken: 'pump-station', effective: settings, revision: 3, updatedBy: 'dan@example.test', updatedAt: '2026-12-01T00:00:00Z',
  pendingChange: { ...policyChange, proposed: { ...settings, required: false, requiredApprovals: 1 }, state: 'PENDING', decidedBy: null, decidedAt: null } };
const contract = JSON.stringify({ v: 1, kind: 'config.set', planDigest: 'plan-9', waveSizes: [10, 90, 260],
  intent: { key: 'reporting.intervalSeconds', valueType: 'LONG', value: '300', unset: false },
  safety: { maxPostsPerSecond: 10, failureThreshold: 5, ambiguityThreshold: 5, settleDeadlineSeconds: 86400 } });
const bulk = {
  token: 'bulk-1', name: 'Report every five minutes', kind: 'config.set', dispatch: 'READY', evidence: 'OPEN', targetKind: 'DEVICE_LIST', targetCount: 360,
  initiator: 'fleet@example.test', createdAt: '2026-12-25T08:00:00Z', expiresAt: '2026-12-28T08:00:00Z', executor: 'IDLE', pauseReason: null, holdCode: null, holdSince: null,
  lastProgressAt: null, lastErrorCode: null, lastErrorAt: null, reversalOf: null, contractVersion: 1, contractDigest: hash('3a'), contract,
  safety: { effectivePostsPerSecond: 10, effectiveFailureThreshold: 5, effectiveAmbiguityThreshold: 5 },
  progress: { planned: 360, retrying: 0, posted: 0, refused: 0, skipped: 0, cancelled: 0, confirmed: 0, serverApplied: 0, failed: 0, superseded: 0, ambiguous: 0, resolved: 0, awaitingEvidence: 0 },
};
const lines = [1, 2, 3].map(ordinal => ({ ordinal, targetToken: `meter-${ordinal}`, redacted: false, posting: 'PLANNED', settlement: null, code: null, detail: null, lastErrorCode: null, lastErrorAt: null }));
const counts = (total: number, over: object) => ({ total, pending: 0, inFlight: 0, succeeded: 0, failed: 0, unknown: 0, cancelled: 0, skipped: 0, ...over });
const rollout = {
  id: '1', token: 'spring', name: 'Gateway firmware 2.0', groupToken: 'gateways', groupVersion: 4, maxInFlight: 5, failureThreshold: 3, state: 'PAUSED', pauseReason: 'COHORT_READY', targetCount: 40,
  cohorts: [
    { name: 'canary', deviceTokens: ['gate-1', 'gate-2'], percentage: 0, manualPromotion: true, progress: counts(2, { succeeded: 2 }) },
    { name: 'quarter', deviceTokens: [], percentage: 25, manualPromotion: true, progress: counts(10, { pending: 10 }) },
    { name: 'everyone', deviceTokens: [], percentage: 100, manualPromotion: false, progress: counts(28, { pending: 28 }) },
  ],
  currentCohort: 0, failureRate: null, haltSequence: 0, haltFailures: 0, haltSamples: 0, createdAt: '2026-12-24T10:00:00Z', createdBy: 'fleet@example.test', startedAt: '2026-12-24T10:01:00Z',
  finishedAt: null, stateChangedBy: null, stateChangedAt: '2026-12-25T11:30:00Z',
  artifact: { token: 'fw-2', name: 'gateway-fw', version: '2.0.0', component: 'firmware', state: 'AVAILABLE', trustStatus: 'SIGNED' }, progress: counts(40, { succeeded: 2, pending: 38 }),
};
const rolloutTargets = ['gate-1', 'gate-2'].map(deviceToken => ({ cohort: 0, deviceToken, outcome: 'SUCCEEDED', assignmentToken: `asg-${deviceToken}`, attemptState: 'SUCCEEDED', skipCode: null, skipDetail: null, dispatchedAt: '2026-12-24T10:05:00Z' }));
const approval = { digest: hash('4b'), version: 3, round: 1, state: 'REQUESTED', requestedBy: 'ines@example.test', requestedAt: '2026-12-25T10:00:00Z', reviewBy: '2026-12-27T10:00:00Z', expiresAt: null, reviewers: [] as string[] };
const intentId = JSON.stringify(['night-setback', approval.version, approval.digest]);
const intentReview = {
  intent: { token: 'night-setback', name: 'Lower heating at night', description: 'Keeps every office unit two degrees lower between 22:00 and 05:00.', owner: 'ines@example.test' },
  intentVersions: { results: [{ version: 3, specDigest: hash('5c'), publishedBy: 'ines@example.test', createdAt: '2026-12-22T10:00:00Z',
    spec: JSON.stringify({ target: { group: 'office-units' }, set: { 'setpoint.offset': -2 }, during: { from: '22:00', to: '05:00' }, limits: { devicesPerWave: 20 } }) }] },
  previewIntentActivation: { digest: approval.digest, version: 3, specDigest: hash('5c'), cohortSize: 184, requiredApprovals: 2, maxDevicesPerWave: 20, maxWavesPerHour: 4, maxOpenWaves: 1,
    shadowReport: { from: '2026-12-22T10:00:00Z', to: '2026-12-25T10:00:00Z', plansRecorded: 71, wouldBeBulkChanges: 12, wouldBeLines: 368, refusals: [{ code: 'WAVE_LIMIT', count: 2 }] }, approval },
};

type Answers = Record<string, unknown>;
const everything: Answers = {
  AgentApprovalAccess: { agentApprovalAccess: { instanceEnabled: true, canApprove: true } },
  ApprovalStanding: { agentApprovalAccess: { instanceEnabled: true, canApprove: true, canApproveKinds: ['ALARM_ACK', 'ALARM_CLEAR', 'COMMAND_SEND', 'BULK_CHANGE', 'INTENT_PUBLISH'], mayConfirmOwn: true } },
  AgentPolicy: { agentPolicy: { published: null, operatorSuspended: false, actuationOff: false, instanceEnabled: true, actuationInEffect: true } },
  AgentProposals: { agentProposals: pages([alarm, agentChange]) }, AgentProposalDetail: { agentProposal: alarm },
  IntentAgentProposals: { agentProposals: pages([agentIntent]) }, IntentAgentProposalDetail: { agentProposal: agentIntent },
  CommandAgentProposals: { agentProposals: pages([{ ...command, rationale: undefined, payload: undefined }]) }, CommandAgentProposalDetail: { agentProposal: command },
  AutomationApprovalsWaiting: { automationApprovalsWaiting: { limited: false, policyChanges: [policyChange], reviews: [{ ...ruleReview, approvals: 1 }] } },
  AutomationReviewDetail: { automationReview: { ...ruleReview, approvals: [{ principal: 'maintainer@example.test', approvedAt: '2026-12-24T18:00:00Z', policyRevision: 3 }] } },
  AutomationReviewPolicy: { automationReviewPolicy: policy },
  BulkChangesWaiting: { bulkChanges: pages([bulk]) }, BulkChange: { bulkChange: bulk }, BulkChangeContract: { bulkChange: bulk }, BulkChangeLines: { bulkChangeLines: pages(lines) },
  UpdateRollouts: { updateRollouts: pages([rollout]) }, UpdateRollout: { updateRollout: rollout }, UpdateRolloutTargets: { updateRolloutTargets: pages(rolloutTargets) },
  IntentApprovalsWaiting: { intentApprovalsWaiting: { limited: false, reviews: [{ token: 'night-setback', cohortSize: 184, requiredApprovals: 2, approval }] } },
  IntentReview: intentReview,
};
const nothing: Answers = {
  ...everything, AgentProposals: { agentProposals: pages([]) }, CommandAgentProposals: { agentProposals: pages([]) }, IntentAgentProposals: { agentProposals: pages([]) },
  AutomationApprovalsWaiting: { automationApprovalsWaiting: { limited: false, policyChanges: [], reviews: [] } },
  BulkChangesWaiting: { bulkChanges: pages([]) }, UpdateRollouts: { updateRollouts: pages([]) }, IntentApprovalsWaiting: { intentApprovalsWaiting: { limited: false, reviews: [] } },
};
const wordy = { ...alarm, rationale: longReason, targets: ['pump-house-2-pressure-sensor-on-the-north-discharge-manifold-behind-valve-seven-of-twelve'], targetCount: 1 };

interface Case { name: string; language?: string; path?: string; answers?: Answers; authorities?: string[]; expected: RegExp }
const opened = (kind: string, id: string) => `/approvals?kind=${kind}&id=${encodeURIComponent(id)}`;
const cases: Case[] = [
  { name: 'all-kinds', expected: /Lower heating|night-setback/ },
  { name: 'nothing-waiting', answers: nothing, expected: /Nothing waits for your approval/ },
  { name: 'area-not-answering', answers: { ...everything, CommandAgentProposals: null }, expected: /Agent proposals for commands: no answer/ },
  { name: 'long-reason', answers: { ...nothing, AgentProposals: { agentProposals: pages([wordy]) } }, expected: /SYSTEM NOTICE/ },
  { name: 'long-reason-open', path: opened('alarm-proposal', 'alarm-1'), answers: { ...nothing, AgentProposals: { agentProposals: pages([wordy]) }, AgentProposalDetail: { agentProposal: wordy } }, expected: /Approve/ },
  { name: 'may-not-approve', authorities: ['device:read', 'alarm:read'], expected: /You have no permission to approve anything/ },
  { name: 'may-not-approve-link', path: opened('alarm-proposal', 'alarm-1'), authorities: ['device:read', 'alarm:read', 'command:read'],
    answers: { ...everything, ApprovalStanding: { agentApprovalAccess: { instanceEnabled: true, canApprove: false, canApproveKinds: [], mayConfirmOwn: true } } }, expected: /Night shift assistant/ },
  { name: 'open-alarm', path: opened('alarm-proposal', 'alarm-1'), expected: /Approve/ },
  { name: 'open-agent-change', path: opened('change-proposal', 'agp_change'), answers: { ...everything, AgentProposalDetail: { agentProposal: agentChange }, BulkChangeProposal: { agentProposal: agentChangePlan } }, expected: /reporting\.intervalSeconds|Set configuration/ },
  { name: 'open-agent-intent', path: opened('intent-proposal', 'agp_intent'), expected: /Lower heating at weekends/ },
  { name: 'open-command', path: opened('command-proposal', 'cmd-1'), expected: /keepNetwork/ },
  { name: 'open-rule', path: opened('rule-review', 'rev-1'), expected: /Door left open/ },
  { name: 'open-protection', path: opened('protection-change', JSON.stringify(['pump-station', 'chg-1'])), expected: /Approve/ },
  { name: 'open-bulk', path: opened('bulk-change', 'bulk-1'), expected: /reporting\.intervalSeconds/ },
  { name: 'open-rollout', path: opened('rollout-stage', 'spring'), expected: /canary/ },
  { name: 'open-intent', path: opened('intent-review', intentId), expected: /setpoint\.offset/ },
];

async function visit(page: Page, baseURL: string, item: Case, theme: string, width: number) {
  await page.setViewportSize({ width, height: 900 });
  await page.clock.setFixedTime(NOW);
  await prepareReview(page, '/approvals', 'populated', item.language ?? 'en', theme, baseURL, item.authorities);
  await page.route('**/api/**/graphql', async route => {
    const { query } = route.request().postDataJSON();
    if (/\bfunctionalAreas\b/.test(query)) return route.fulfill({ json: { data: { functionalAreas:
      ['device-management', 'command-delivery', 'user-management', 'update-management', 'automation', 'event-management', 'device-state'] } } });
    const operation = /(?:query|mutation)\s+(\w+)/.exec(query)?.[1] ?? '';
    const answers = item.answers ?? everything;
    if (!(operation in answers)) return route.fallback();
    if (answers[operation] === null) return route.fulfill({ status: 503, body: 'no healthy upstream' });
    return route.fulfill({ json: { data: answers[operation] } });
  });
  await page.goto(item.path ?? '/approvals');
  await expect(page.getByRole('main').getByText(item.expected).first()).toBeVisible();
  await expect(page.locator('[data-shot="loading"]')).toHaveCount(0);
  await page.evaluate(() => document.fonts.ready);
}

/** What a person would call broken: sideways scrolling, cut-off text, a control the browser draws itself. */
const faults = (page: Page) => page.evaluate(() => {
  const found: string[] = [];
  if (document.documentElement.scrollWidth > innerWidth) found.push(`the page is ${document.documentElement.scrollWidth} wide`);
  const visible = (element: Element) => { const box = element.getBoundingClientRect(); return box.width > 1 && box.height > 1 && !element.closest('[aria-hidden="true"]'); };
  for (const element of document.querySelectorAll('select,summary,progress,meter,input[type="checkbox"],input[type="radio"],input[type="date"],input[type="number"],input[type="range"],input[type="file"]')) {
    if (visible(element)) found.push(`native ${element.localName}`);
  }
  for (const element of document.querySelectorAll<HTMLElement>('main *')) {
    const { overflowX, textOverflow } = getComputedStyle(element);
    if (visible(element) && overflowX !== 'visible' && textOverflow !== 'ellipsis' && element.scrollWidth > element.clientWidth + 1 && !element.closest('table') && !element.querySelector('table')) {
      found.push(`${element.localName}.${element.className.slice(0, 60)} holds ${element.scrollWidth} in ${element.clientWidth}`);
    }
    if (visible(element) && element.getBoundingClientRect().right > innerWidth + 1 && !element.closest('table') && !element.querySelector('table')) found.push(`${element.localName} ends outside the window: ${element.textContent?.slice(0, 40)}`);
  }
  return found;
});

async function shot(page: Page, name: string) {
  if (!process.env.APPROVALS_SHOTS) return;
  // The page scrolls inside the shell: make the window as tall as what it holds.
  const extra = await page.evaluate(() => Math.max(0, ...[...document.querySelectorAll('main, main *')].filter(e => /auto|scroll/.test(getComputedStyle(e).overflowY) && e.clientHeight > 300).map(e => e.scrollHeight - e.clientHeight)));
  const { width, height } = page.viewportSize()!;
  await page.setViewportSize({ width, height: height + extra });
  await page.screenshot({ path: join(process.env.APPROVALS_SHOTS, `${name}.png`), animations: 'disabled' });
  await page.setViewportSize({ width, height });
}

for (const width of [1440, 400]) for (const theme of ['light', 'dark']) for (const item of cases) {
  // The look of the dark theme is for the pictures: its layout is the light one's.
  if (theme === 'dark' && !process.env.APPROVALS_SHOTS) continue;
  test(`${item.name} ${width} ${theme}`, async ({ page, baseURL }) => {
    await visit(page, baseURL!, item, theme, width);
    await shot(page, `${item.name}-${width}-${theme}`);
    expect(await faults(page)).toEqual([]);
  });
}

// What a person reads before the decision is sent.
for (const width of [1440, 400]) for (const [name, button, says] of [
  ['open-alarm', 'Approve', /clear these 2 alarms/], ['open-command', 'Approve', /This is the final approval/], ['open-intent', 'Approve', /184 devices/],
  ['open-intent', 'Revoke this review', /every vote in it/], ['open-alarm', 'Reject', /Nothing is carried out/],
] as const) test(`${name} ${button} says what follows, ${width}`, async ({ page, baseURL }) => {
  await visit(page, baseURL!, cases.find(item => item.name === name)!, 'light', width);
  await page.getByRole('button', { name: button, exact: true }).click();
  await expect(page.getByText(says)).toBeVisible();
  if (process.env.APPROVALS_SHOTS) await page.screenshot({ path: join(process.env.APPROVALS_SHOTS, `decide-${name.slice(5)}-${button.split(' ')[0].toLowerCase()}-${width}.png`), animations: 'disabled' });
  expect(await faults(page)).toEqual([]);
});

// The longest words the navigation entry has to hold, with the widest count.
for (const language of ['en', 'de', 'es', 'zh-CN']) for (const width of [1440, 400]) test(`the navigation entry stays on one line, ${language} ${width}`, async ({ page, baseURL }) => {
  await visit(page, baseURL!, { name: 'navigation', language, answers: { ...everything, CommandAgentProposals: null,
    AgentProposals: { agentProposals: pages(Array.from({ length: 100 }, (_, i) => ({ ...alarm, token: `alarm-${i}` }))) } }, expected: /pump-station/ }, 'light', width);
  if (width === 400) await page.locator('[data-sidebar="trigger"]').click();
  const entry = page.locator('a[href="/approvals"]').filter({ hasText: '106+' });
  await expect(entry).toBeVisible();
  await shot(page, `navigation-${language}-${width}`);
  const lines = await entry.evaluate(link => {
    const range = document.createRange();
    const right = link.getBoundingClientRect().right;
    return [...link.querySelectorAll('span:not(.sr-only),div:not(.sr-only)')].filter(part => !part.closest('.sr-only') && part.textContent).map(part => {
      range.selectNodeContents(part);
      return { text: part.textContent, height: part.getBoundingClientRect().height, tall: new Set([...range.getClientRects()].map(r => Math.round(r.top / 6))).size, cut: part.scrollWidth > part.clientWidth + 1 && part.clientWidth > 0, inside: part.getBoundingClientRect().right <= right + 1 };
    });
  });
  expect(lines.filter(part => part.height > 26 || part.cut || !part.inside)).toEqual([]);
});
