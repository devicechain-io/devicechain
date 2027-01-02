// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Long names and many entries must not push content out of reach, on a phone and on a desktop.

import { expect, test } from '@playwright/test';
import { openPage } from './page-checks';
import { prepareReview, reviewResponse } from './review-fixtures';

test('many device-type tabs leave the alarm rows on screen', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  // These standalone fixtures render a single widget without a page heading.
  await openPage(page, '/e2e/page/layout.html?surface=alarm-tabs', page.locator('[data-widget="alarms"]'));
  await expect(page.getByRole('tab').nth(24)).toBeAttached();
  await expect.poll(() => page.getByRole('tabpanel').evaluate((e) => e.clientHeight)).toBeGreaterThan(100);
});

test('a long device ID does not cover the fleet readings', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openPage(page, '/e2e/page/layout.html?surface=fleet-name', page.locator('[data-widget="fleet"]'));
  const reading = page.locator('td[data-measurement="temperature"]');
  await expect.poll(() => reading.evaluate((cell) => {
    cell.closest('[data-fleet-scroll]')!.scrollLeft = 1e6;
    const box = cell.getBoundingClientRect();
    return cell.contains(document.elementFromPoint(box.left + 4, box.top + 4));
  })).toBe(true);
});

test('many layout findings leave the dashboard preview on screen', async ({ page, baseURL }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const route = '/dashboards/:token';
  await prepareReview(page, route, 'populated', 'en', 'light', baseURL!);
  const widgets = Array.from({ length: 45 }, (_, i) => ({
    id: `w${i}`, type: 'gauge', options: { title: `sensor-${i}`, min: 0, max: 100 },
    datasource: { kind: 'device', deviceToken: `sensor-${i}`, measurements: ['t'] },
    layout: { base: { mode: 'grid', col: (i % 4) * 3, row: Math.floor(i / 4) * 3, cols: 3, rows: 3 } },
  }));
  await page.route('**/api/dashboard-management/graphql', async (intercept) => {
    const result = await reviewResponse('dashboard-management', intercept.request().postDataJSON(), 'populated', route);
    const json = JSON.stringify(result, (key, value) => key === 'definition' ? JSON.stringify({ version: 1, title: 'Plant', widgets }) : value);
    await intercept.fulfill({ contentType: 'application/json', body: json });
  });
  await page.goto('/dashboards/cold-chain-overview');
  await page.getByRole('combobox', { name: 'Preview width' }).click();
  await page.getByRole('option').nth(1).click();
  await expect(page.getByRole('status').filter({ has: page.getByRole('listitem') })).toBeVisible();
  await expect(page.locator('[data-widget="w0"]')).toBeInViewport();
});
