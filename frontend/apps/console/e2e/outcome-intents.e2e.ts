// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The outcome intents pages in a real browser: every state that decides whether something may change a
// device, on a desktop and a phone, light and dark, with a mocked server. It checks that nothing scrolls
// sideways or is cut off, that no native control is drawn, and that the navigation entry stays on one line.
// OUTCOME_SHOTS names a directory to also save a picture of every case.

import { expect, test, type Page } from '@playwright/test';
import { active, approval, approved, DECLARATION, DIGEST, minutes, publication, run, SPEC, TERMS, trial } from '../src/routes/outcome-intents/fixtures';
import { faults, fullPageShot } from './page-checks';
import { prepareReview } from './review-fixtures';

type Answers = Record<string, unknown>;
const pages = (results: unknown[]) => ({ results, pagination: { pageStart: results.length ? 1 : 0, pageEnd: results.length, totalRecords: results.length } });
const rows = (...list: unknown[]) => ({ rows: list, nextCursor: null });
const token = 'room-201-comfort';
const target = { token, version: 3, reviewDigest: DIGEST };
const { profileVersion: _version, ...draft } = JSON.parse(DECLARATION);
const metric = (metricKey: string) => ({ id: metricKey, token: metricKey, name: null, description: null, metricKey, dataType: 'DOUBLE', unit: '°C', minValue: null, maxValue: null, enum: null, descriptor: null, metadata: null, expression: null, calculated: false });
const profile = (change: object = {}) => ({ deviceProfilesByToken: [{ token: 'air-handler', outcome: JSON.stringify(draft), configurationDeclaration: [{ key: 'supply-setpoint', valueType: 'LONG' }],
  activeProfileVersion: { version: 3, outcome: DECLARATION }, ...change }] });
const device = (outcome: string | null) => ({ devicesByToken: [{ token: 'ahu-201', deviceType: { profile: { token: 'air-handler', name: 'Air handler', activeProfileVersion: { version: 3, outcome } } } }] });
const members = (...devices: string[]) => ({ entityGroupsByToken: [{ token: 'room-201-unit', members: { results: devices.map(name => ({ token: name })) } }] });
const checked = (change: object = {}) => ({ checkOutcomeIntent: { canonicalSpec: SPEC, specDigest: DIGEST, nextVersion: 4, targetDigest: TERMS, profileVersion: 'air-handler@3', trialAllowed: true,
  actingAvailable: false, reasons: ['PROFILE_NOT_APPROVED'], ...change } });
const REFUSED = (message: string, code?: string) => ({ errors: [{ message, ...code && { extensions: { code } } }] });

// The bulk change an intent made to set one device, paused: it can be aborted here, not resumed.
const change = { token: 'intent-change-7', name: 'Supply setpoint', kind: 'config.set', dispatch: 'PAUSED', evidence: 'OPEN', createdAt: minutes(-20), expiresAt: minutes(40),
  initiator: `intent:${token}`, targetKind: 'DEVICE_LIST', targetCount: 1, executor: 'IDLE', pauseReason: null, holdCode: null, holdSince: null, lastProgressAt: null, lastErrorCode: null, lastErrorAt: null,
  reversalOf: null, safety: { effectivePostsPerSecond: 1, effectiveFailureThreshold: 1, effectiveAmbiguityThreshold: 1 }, contractVersion: 1, contractDigest: DIGEST,
  contract: JSON.stringify({ v: 1, kind: 'config.set', planDigest: TERMS, intent: { key: 'supply-setpoint', valueType: 'LONG', value: '185', unset: false }, safety: { maxPostsPerSecond: 1, failureThreshold: 1, ambiguityThreshold: 1, settleDeadlineSeconds: 600 } }),
  progress: { planned: 1, retrying: 0, posted: 0, refused: 0, skipped: 0, cancelled: 0, confirmed: 0, serverApplied: 0, failed: 0, superseded: 0, ambiguous: 0, resolved: 0, awaitingEvidence: 0 } };

const usual: Answers = {
  BulkChange: { bulkChange: change }, BulkChangeContract: { bulkChange: change }, BulkChangeLines: { bulkChangeLines: pages([]) },
  OutcomeIntents: { outcomeIntents: rows(publication()) }, OutcomeExecutions: { outcomeExecutions: rows() }, OutcomeStopTargets: { outcomeStopTargets: rows() },
  OutcomeReviewPolicy: { intentActuationPolicy: { enabled: true } },
  CheckOutcomeIntent: checked(), OutcomeDevice: device(DECLARATION), OutcomeGroupMembers: members('ahu-201'),
  DeviceGroupTargets: { entityGroups: pages([{ token: 'room-201-unit', name: 'Room 201 unit', membershipMode: 'dynamic', activeVersion: 2 }]) },
  ProfileOutcome: profile(), MetricDefinitions: { metricDefinitions: pages([metric('room-temperature'), metric('supply-setpoint-actual')]) },
  IntentApprovalsWaiting: { intentApprovalsWaiting: { limited: false, reviews: [] } }, AutomationApprovalsWaiting: { automationApprovalsWaiting: { limited: false, policyChanges: [], reviews: [] } },
  OutcomeReviewsWaiting: { intentApprovalsWaiting: { outcomes: { limited: false, reviews: [{ token, requiredApprovals: 1, approval: approval() }] } } },
};
const reviewed = { approval: approved(), reviewedEvidence: trial() };
const shown = (row: object, more: Answers = {}): Answers => ({ OutcomeIntents: { outcomeIntents: rows(publication(row)) }, ...more });
const running = (change: object = {}): Answers => shown(reviewed, { OutcomeExecutions: { outcomeExecutions: rows(active(change)) }, OutcomeStopTargets: { outcomeStopTargets: rows(target) } });

interface Case { name: string; path?: string; answers?: Answers; authorities?: string[]; claims?: object; expected: RegExp; act?: (page: Page) => Promise<void> }
const one = `/outcome-intents/${token}`;
const create = `/outcome-intents/new?from=${token}`;
const check = async (page: Page) => page.getByRole('button', { name: 'Check', exact: true }).click();
const cases: Case[] = [
  { name: 'list', expected: /May change the setting/, answers: { ...running(), OutcomeIntents: { outcomeIntents: rows(publication(reviewed),
    publication({ token: 'lab-humidity', version: 1, evidenceDigest: `outcome:${DIGEST}` }), publication({ token: 'lobby-comfort', version: 2, trial: trial({ coveredMinutes: 410, longestGapMinutes: 12, counts: false }) }),
    publication({ token: 'lobby-comfort', version: 1, retired: true, trial: null })) } } },
  { name: 'list-empty', answers: { OutcomeIntents: { outcomeIntents: rows() } }, expected: /No outcome intent has been published yet/ },
  { name: 'list-stop-only', authorities: ['device:write'], answers: running(), expected: /You can stop what is running/ },
  { name: 'list-not-known', answers: { OutcomeExecutions: null, OutcomeStopTargets: null }, expected: /something may be running/ },
  { name: 'list-superuser', claims: { sudo: true }, answers: running(), expected: /acting in this tenant as a superuser/ },
  { name: 'trial-running', path: one, answers: shown({ trial: trial({ since: minutes(-600), firstAt: minutes(-590), coveredMinutes: 580, longestGapMinutes: 860, counts: false }) }), expected: /Still missing/ },
  { name: 'trial-complete', path: one, answers: shown({ evidenceDigest: `outcome:${DIGEST}` }), expected: /The trial is complete/ },
  { name: 'trial-refused', path: one, answers: shown({ trial: trial({ counts: false, refusal: 'IMPLAUSIBLE' }) }), expected: /The trial ended/ },
  { name: 'in-review', path: one, answers: shown({ approval: approval(), reviewedEvidence: trial({ coveredMinutes: 1390 }) }), expected: /Waiting for someone else to approve/ },
  { name: 'approved', path: one, answers: shown(reviewed), expected: /The approval alone changes nothing/ },
  { name: 'offered', path: one, answers: shown(reviewed, { OutcomeExecutions: { outcomeExecutions: rows(run()) } }), expected: /Starting is not available yet/ },
  { name: 'withdrawal-unconfirmed', path: one, answers: shown({ ...reviewed, approval: approval({ state: 'REVOKED', revokedAt: minutes(-3) }) }, { OutcomeExecutions: { outcomeExecutions: rows(run()) } }), expected: /has not confirmed it/ },
  { name: 'awaiting', path: one, answers: running({ state: 'AWAITING_CONFIRMATION', confirmedUntil: null, lastBulkChange: null }), expected: /Someone started it/ },
  { name: 'active', path: one, answers: running(), expected: /may change the setting on the device by itself/ },
  { name: 'permission-ended', path: one, answers: running({ state: 'EXPIRED', confirmedUntil: minutes(-8) }), expected: /cannot be renewed/ },
  { name: 'stopped', path: one, answers: shown(reviewed, { OutcomeExecutions: { outcomeExecutions: rows(active({ state: 'CLOSED', stoppedAt: minutes(-6), stopCode: 'PROGRESS', deliveryStatus: 'HANDED' })) } }), expected: /did not improve enough/ },
  { name: 'stop-asks', path: one, answers: running(), expected: /This cannot be undone/, act: page => page.getByRole('button', { name: `Stop ${token}, version 3` }).click() },
  { name: 'preview-unknown', path: one, answers: shown({ approval: approval(), reviewedEvidence: trial() }, { CheckOutcomeIntent: REFUSED('the observation seam query is not served') }), expected: /It is not known whether this instance takes outcome intents/ },
  { name: 'create-empty', path: '/outcome-intents/new', expected: /Checking changes nothing/ },
  { name: 'create-filled', path: create, expected: /It keeps room-temperature/ },
  { name: 'create-checked', path: create, act: check, expected: /This can be published as version 4/ },
  { name: 'create-refused', path: create, act: check, answers: { CheckOutcomeIntent: checked({ trialAllowed: false, targetDigest: '', reasons: ['TARGET_CHANGED'] }) }, expected: /This cannot be published/ },
  { name: 'create-no-limits', path: create, answers: { OutcomeDevice: device(null) }, expected: /declares no limits/ },
  { name: 'create-no-group', path: create, answers: { OutcomeGroupMembers: members('ahu-201', 'ahu-202') }, expected: /No published device group/ },
  { name: 'create-preview-unknown', path: create, answers: { CheckOutcomeIntent: REFUSED('the observation seam query is not served') }, expected: /It is not known whether this instance takes outcome intents/ },
  { name: 'profile-limits', path: '/device-profiles/air-handler?tab=outcome-limits', expected: /Same as version 3/ },
  { name: 'profile-limits-problems', path: '/device-profiles/air-handler?tab=outcome-limits', expected: /Correct the marked fields/, act: async page => {
    await page.getByLabel('Changes in 24 hours, at most').fill('9'); await page.getByLabel('One change').fill('0.5');
    await page.getByRole('button', { name: 'Save to the draft' }).click();
  } },
  { name: 'profile-limits-empty', path: '/device-profiles/air-handler?tab=outcome-limits', answers: { ProfileOutcome: profile({ outcome: null, activeProfileVersion: null }) }, expected: /Not declared/ },
  { name: 'bulk-change', path: '/bulk-changes/intent-change-7', expected: /cannot be started or resumed by hand/ },
  { name: 'inbox', path: '/approvals', expected: new RegExp(token) },
  { name: 'inbox-open', path: `/approvals?kind=outcome-review&id=${encodeURIComponent(JSON.stringify([token, 3, approval().digest]))}`,
    answers: shown({ approval: approval(), reviewedEvidence: trial() }), expected: /Trial under review/ },
];

async function visit(page: Page, baseURL: string, item: Case, theme: string, width: number, language = 'en') {
  await page.setViewportSize({ width, height: 900 });
  await prepareReview(page, '/outcome-intents', 'populated', language, theme, baseURL, item.authorities, item.claims);
  const answers = { ...usual, ...item.answers };
  await page.route('**/api/**/graphql', async route => {
    const { query } = route.request().postDataJSON();
    if (/\bfunctionalAreas\b/.test(query)) return route.fulfill({ json: { data: { functionalAreas: ['device-management', 'command-delivery', 'user-management', 'automation', 'event-management', 'device-state'] } } });
    const operation = /(?:query|mutation)\s+(\w+)/.exec(query)?.[1] ?? '';
    if (!(operation in answers)) return route.fallback();
    const answer = answers[operation] as object | null;
    if (answer === null) return route.fulfill({ status: 503, body: 'no healthy upstream' });
    return route.fulfill({ json: 'errors' in answer ? answer : { data: answer } });
  });
  await page.goto(item.path ?? '/outcome-intents');
  if (item.act) {
    await expect(page.locator('[data-shot="loading"]')).toHaveCount(0);
    await item.act(page);
  }
  // The page, its texts and its answers all load first, which can take long on a busy machine.
  await expect(page.getByText(item.expected).filter({ visible: true }).first()).toBeVisible({ timeout: 15_000 });
  await expect(page.locator('[data-shot="loading"]')).toHaveCount(0);
  await page.evaluate(() => document.fonts.ready);
}

for (const width of [1440, 390]) for (const theme of ['light', 'dark']) for (const item of cases) {
  // The look of the dark theme is for the pictures: its layout is the light one's.
  if (theme === 'dark' && !process.env.OUTCOME_SHOTS) continue;
  test(`${item.name} ${width} ${theme}`, async ({ page, baseURL }) => {
    await visit(page, baseURL!, item, theme, width);
    await fullPageShot(page, process.env.OUTCOME_SHOTS, `${item.name}-${width}-${theme}`);
    expect(await faults(page)).toEqual([]);
  });
}

for (const language of ['de', 'es', 'zh-CN']) for (const width of [1440, 390]) for (const [name, path, expected] of [
  ['active', one, new RegExp(token)], ['profile-limits', '/device-profiles/air-handler?tab=outcome-limits', /°C/],
] as const) test(`${name} fits in ${language}, ${width}`, async ({ page, baseURL }) => {
  await visit(page, baseURL!, { name, path, answers: running(), expected }, 'light', width, language);
  await fullPageShot(page, process.env.OUTCOME_SHOTS, `${name}-${width}-${language}`);
  expect(await faults(page)).toEqual([]);
});

for (const language of ['en', 'de', 'es', 'zh-CN']) test(`the navigation entry stays on one line, ${language}`, async ({ page, baseURL }) => {
  await visit(page, baseURL!, { name: 'navigation', answers: running(), expected: new RegExp(token) }, 'light', 1440, language);
  const entry = page.locator('a[href="/outcome-intents"]').first();
  await expect(entry).toBeVisible();
  expect(await entry.evaluate(link => {
    const label = [...link.querySelectorAll('span')].find(part => part.textContent && !part.closest('.sr-only'))!;
    const range = document.createRange(); range.selectNodeContents(label);
    return { lines: new Set([...range.getClientRects()].map(box => Math.round(box.top / 6))).size, cut: label.scrollWidth > label.clientWidth + 1 };
  })).toEqual({ lines: 1, cut: false });
});

test('Stop is reached and confirmed with the keyboard alone', async ({ page, baseURL }) => {
  await visit(page, baseURL!, { name: 'keyboard', path: one, answers: running(), expected: /Started and not stopped/ }, 'light', 1440);
  const stop = page.getByRole('button', { name: `Stop ${token}, version 3` });
  for (let i = 0; i < 80 && !await stop.evaluate(button => button === document.activeElement); i++) await page.keyboard.press('Tab');
  await expect(stop).toBeFocused();
  await page.keyboard.press('Enter');
  const confirm = page.getByRole('dialog').getByRole('button', { name: 'Stop', exact: true });
  for (let i = 0; i < 6 && !await confirm.evaluate(button => button === document.activeElement); i++) await page.keyboard.press('Tab');
  await expect(confirm).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(stop).toBeFocused();
});
