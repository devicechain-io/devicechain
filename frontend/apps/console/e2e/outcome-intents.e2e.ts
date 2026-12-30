// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The outcome intents pages in a real browser: every state that decides whether something may change a
// device, on a desktop and a phone, light and dark, with a mocked server. It checks that nothing scrolls
// sideways or is cut off and that no native control is drawn.
// OUTCOME_SHOTS names a directory to also save a picture of every case.

import { expect, test, type Page } from '@playwright/test';
import { DECLARATION } from '../src/routes/outcome-intents/fixtures';
import { faults, fullPageShot } from './page-checks';
import { prepareReview } from './review-fixtures';

type Answers = Record<string, unknown>;
const pages = (results: unknown[]) => ({ results, pagination: { pageStart: results.length ? 1 : 0, pageEnd: results.length, totalRecords: results.length } });
const { profileVersion: _version, ...draft } = JSON.parse(DECLARATION);
const metric = (metricKey: string) => ({ id: metricKey, token: metricKey, name: null, description: null, metricKey, dataType: 'DOUBLE', unit: '°C', minValue: null, maxValue: null, enum: null, descriptor: null, metadata: null, expression: null, calculated: false });
const profile = (change: object = {}) => ({ deviceProfilesByToken: [{ token: 'air-handler', outcome: JSON.stringify(draft), configurationDeclaration: [{ key: 'supply-setpoint', valueType: 'LONG' }],
  activeProfileVersion: { version: 3, outcome: DECLARATION }, ...change }] });
const usual: Answers = {
  ProfileOutcome: profile(), MetricDefinitions: { metricDefinitions: pages([metric('room-temperature'), metric('supply-setpoint-actual')]) },
};

interface Case { name: string; path: string; answers?: Answers; authorities?: string[]; claims?: object; expected: RegExp; act?: (page: Page) => Promise<void> }
const cases: Case[] = [
  { name: 'profile-limits', path: '/device-profiles/air-handler?tab=outcome-limits', expected: /Same as version 3/ },
  { name: 'profile-limits-problems', path: '/device-profiles/air-handler?tab=outcome-limits', expected: /Correct the marked fields/, act: async page => {
    await page.getByLabel('Changes in 24 hours, at most').fill('9'); await page.getByLabel('One change').fill('0.5');
    await page.getByRole('button', { name: 'Save to the draft' }).click();
  } },
  { name: 'profile-limits-empty', path: '/device-profiles/air-handler?tab=outcome-limits', answers: { ProfileOutcome: profile({ outcome: null, activeProfileVersion: null }) }, expected: /Not declared/ },
];

async function visit(page: Page, baseURL: string, item: Case, theme: string, width: number, language = 'en') {
  await page.setViewportSize({ width, height: 900 });
  await prepareReview(page, '/device-profiles', 'populated', language, theme, baseURL, item.authorities, item.claims);
  const answers = { ...usual, ...item.answers };
  await page.route('**/api/**/graphql', async route => {
    const { query } = route.request().postDataJSON();
    if (/\bfunctionalAreas\b/.test(query)) return route.fulfill({ json: { data: { functionalAreas: ['device-management', 'command-delivery', 'user-management', 'automation', 'event-management', 'device-state'] } } });
    const operation = /(?:query|mutation)\s+(\w+)/.exec(query)?.[1] ?? '';
    if (!(operation in answers)) return route.fallback();
    const answer = answers[operation] as object;
    return route.fulfill({ json: 'errors' in answer ? answer : { data: answer } });
  });
  await page.goto(item.path);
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
  ['profile-limits', '/device-profiles/air-handler?tab=outcome-limits', /°C/],
] as const) test(`${name} fits in ${language}, ${width}`, async ({ page, baseURL }) => {
  await visit(page, baseURL!, { name, path, expected }, 'light', width, language);
  await fullPageShot(page, process.env.OUTCOME_SHOTS, `${name}-${width}-${language}`);
  expect(await faults(page)).toEqual([]);
});
