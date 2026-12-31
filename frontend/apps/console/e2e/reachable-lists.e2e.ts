// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The end of a long value, and the last of many entries, can be read and reached.

import { expect, test, type Locator, type Page } from '@playwright/test';
import { prepareReview, reviewResponse } from './review-fixtures';

const PHONE = { width: 390, height: 844 };
const DESKTOP = { width: 1440, height: 900 };

async function open(page: Page, surface: string, viewport = PHONE) {
  await page.setViewportSize(viewport);
  await page.goto(`/e2e/page/reachable.html?surface=${surface}`);
}

// How many of the elements cut their own text off.
const clipped = (elements: Locator) => elements.evaluateAll((all) => all.filter((e) => e.scrollWidth > e.clientWidth).length);

test('picker options show their whole label and description', async ({ page }) => {
  await open(page, 'pickers');
  for (const id of ['multi', 'combo', 'async']) {
    await page.getByTestId(id).getByRole('button').first().click();
    const text = page.locator('[data-shot="combobox-option"] span span');
    await expect(text.first()).toBeVisible();
    expect(await clipped(text), id).toBe(0);
    await page.keyboard.press('Escape');
    await expect(text).toHaveCount(0);
  }
});

test('a long select item stays on a phone screen', async ({ page }) => {
  await open(page, 'pickers');
  await page.getByRole('combobox', { name: 'Connector' }).click();
  const box = (await page.getByRole('option').boundingBox())!;
  expect(box.x + box.width).toBeLessThanOrEqual(PHONE.width);
});

test('a long confirmation keeps its buttons reachable on a desktop', async ({ page }) => {
  await open(page, 'confirm', DESKTOP);
  await page.getByRole('button', { name: 'open' }).click();
  const confirm = page.getByRole('dialog').getByRole('button', { name: 'Backfill' });
  await confirm.scrollIntoViewIfNeeded();
  await expect(confirm).toBeInViewport({ ratio: 1 });
});

test('the pie legend scrolls to an entry that has no slice', async ({ page }) => {
  await open(page, 'pie', DESKTOP);
  const last = page.locator('[data-pie-legend] li').last();
  await page.locator('[data-pie-legend]').hover();
  await page.mouse.wheel(0, 2000);
  await expect(last).toBeInViewport({ ratio: 0.9 });
});

const LONG = 'tenant-harbor-operations-site-north-pier-zone-cold-storage-rack-four-unit-0001';

// The console route, with one field of the services' answers replaced by a long value.
async function longValues(page: Page, baseURL: string, route: string, field: string, long = LONG) {
  await prepareReview(page, route, 'populated', 'en', 'light', baseURL);
  await page.route('**/api/**/graphql', async (intercept) => {
    const area = /\/api\/(.+)\/graphql$/.exec(new URL(intercept.request().url()).pathname)![1]!;
    const result = await reviewResponse(area, intercept.request().postDataJSON(), 'populated', route);
    const body = JSON.stringify(result, (key, value) => (key === field ? long : value));
    await intercept.fulfill({ contentType: 'application/json', body });
  });
  await page.goto(route);
}

test('the command palette shows the whole ID of the active row', async ({ page, baseURL }) => {
  await page.setViewportSize(PHONE);
  await longValues(page, baseURL!, '/devices', 'token');
  await page.locator('tbody tr').first().waitFor();
  await page.keyboard.press('Control+k');
  await page.getByRole('dialog').getByRole('combobox').fill('cold');
  const detail = page.locator('[role="option"][aria-selected="true"] .font-mono');
  await expect(detail).toHaveText(LONG);
  expect(await clipped(detail)).toBe(0);
});

test('a long command result is shown in full', async ({ page, baseURL }) => {
  await page.setViewportSize(DESKTOP);
  await longValues(page, baseURL!, '/command-batches/north-harbor', 'error');
  const cell = page.locator('td').filter({ hasText: LONG }).first();
  await expect(cell).toBeVisible();
  expect(await clipped(cell.locator('xpath=descendant-or-self::*'))).toBe(0);
  await expect(cell.locator('> div')).not.toHaveAttribute('tabindex');
});

test('a very long command result scrolls within its row, by keyboard too', async ({ page, baseURL }) => {
  await page.setViewportSize(DESKTOP);
  await longValues(page, baseURL!, '/command-batches/north-harbor', 'error', 'x'.repeat(8000));
  const box = page.locator('td').filter({ hasText: 'x'.repeat(100) }).first().locator('> div');
  await expect(box).toHaveAttribute('tabindex', '0');
  expect((await box.boundingBox())!.height).toBeLessThanOrEqual(160);
  await box.focus();
  await page.keyboard.press('End');
  await expect.poll(() => box.evaluate((e) => e.scrollHeight - e.scrollTop - e.clientHeight)).toBeLessThan(2);
});
