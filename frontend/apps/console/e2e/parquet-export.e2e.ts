// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The Parquet export page in a real browser, on a desktop and a phone, in every language, with a mocked
// server: nothing scrolls sideways or is cut off and no native control is drawn.
// PARQUET_SHOTS names a directory to also save a picture of every case.

import { expect, test } from '@playwright/test';
import { faults, fullPageShot } from './page-checks';
import { prepareReview } from './review-fixtures';

const target = { endpoint: 'https://s3.eu-central-1.amazonaws.com', region: 'eu-central-1', bucket: 'harbor-operations-telemetry-archive', credentialConfigured: true, tested: true };
const run = { cycle: '2027-01-14T09:00:00Z', state: 'PUBLISHED', finishedAt: '2027-01-14T10:03:12Z', readings: 184203, published: 184190, missing: 13,
  rootKey: 'exports/2f0c1b7e-6f1a-4c5e-9a53-0b7c6a1f2d44/runs/8d1f0a52-5b0e-4c0c-8a5e-7f2f1f0f9f10/manifest.json', gaps: null };
const status = (change: object = {}) => ({ parquetExport: { available: true, expected: 'v1', state: 'ACTIVE', schedule: 'HOURLY', target, runs: { nodes: [run], nextCursor: 'older' }, ...change } });
const cases = {
  first: status({ state: 'NONE', schedule: null, target: null, runs: { nodes: [], nextCursor: null } }),
  ready: status({ state: 'NONE', schedule: null, runs: { nodes: [], nextCursor: null } }),
  active: status(),
  held: status({ holdReason: 'CONFLICT' }),
  restored: status({ state: 'RESTORE_HOLD' }),
};

for (const width of [1440, 390]) for (const language of ['en', 'de', 'es', 'zh-CN']) for (const theme of language === 'en' ? ['light', 'dark'] : ['light']) {
  for (const [name, answer] of Object.entries(cases)) test(`${name} ${width} ${language} ${theme}`, async ({ page, baseURL }) => {
    await page.setViewportSize({ width, height: 900 });
    await prepareReview(page, '/parquet-export', 'populated', language, theme, baseURL!);
    await page.route('**/api/event-management/graphql', route => {
      const { query } = route.request().postDataJSON();
      return /query Parquet(Export|Available)\b/.test(query) ? route.fulfill({ json: { data: answer } }) : route.fallback();
    });
    await page.goto('/parquet-export');
    await expect(page.locator('input[name="bucket"]')).toBeVisible({ timeout: 15_000 });
    await page.evaluate(() => document.fonts.ready);
    await fullPageShot(page, process.env.PARQUET_SHOTS, `${name}-${width}-${language}-${theme}`);
    expect(await faults(page)).toEqual([]);
    if (width > 1000) await expect(page.locator('a[href="/parquet-export"]').first()).toBeVisible();
  });
}
