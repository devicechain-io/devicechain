// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, test, type Page } from '@playwright/test';
import { openPage } from './page-checks';
import { navigateReview, prepareReview, publicRoutes, reviewPath, reviewRoutes } from './review-fixtures';

async function openPhoneRoute(page: Page, baseURL: string, route: string, search = '') {
  await page.setViewportSize({ width: 390, height: 640 });
  await prepareReview(page, route, 'populated', 'en', 'light', baseURL);
  await openPage(page, reviewPath(route, 'populated') + search);
}

for (const { name, route, selector } of [
  { name: 'Devices row', route: '/devices', selector: 'tbody tr' },
  { name: 'dashboard widget', route: '/dashboards/:token', selector: '[data-widget="reading-1"]' },
]) {
  test(`the first ${name} fits on the first screen at 390 px`, async ({ page, baseURL }) => {
    await openPhoneRoute(page, baseURL!, route);
    const first = page.locator(selector).first();
    await expect(first).toBeInViewport();
    // Tables can scroll horizontally. Require the entire height of the first row.
    await expect.poll(async () => {
      const box = await first.boundingBox();
      return box !== null && box.y >= 0 ? box.y + box.height : Infinity;
    }).toBeLessThanOrEqual(640);
  });
}

test('device filters announce their count and return focus to the trigger', async ({ page, baseURL }) => {
  await openPhoneRoute(page, baseURL!, '/devices', '?q=pier&type=temperature-sensor');
  await expect(page.getByRole('searchbox', { name: 'Search' })).toHaveValue('pier');
  const trigger = page.getByRole('button', { name: /^Filters/ });
  await expect(trigger).toHaveAccessibleName('Filters (1)');
  await trigger.press('Enter');
  const filters = page.getByRole('dialog', { name: 'Filters' });
  await expect(filters).toBeVisible();
  await filters.getByRole('button', { name: 'Clear filters' }).press('Enter');
  await expect(page).toHaveURL(/\/devices$/);
  await page.keyboard.press('Escape');
  await expect(filters).toBeHidden();
  await expect(trigger).toBeFocused();
  await expect(trigger).toHaveAccessibleName('Filters');
});

test('dashboard actions work from the keyboard and return focus after cancellation', async ({ page, baseURL }) => {
  await openPhoneRoute(page, baseURL!, '/dashboards/:token');
  const trigger = page.getByRole('button', { name: 'Actions', exact: true });
  await trigger.press('ArrowDown');
  await expect(page.getByRole('menuitem', { name: 'Export', exact: true })).toBeFocused();
  await page.keyboard.press('ArrowRight');
  await expect(page.getByRole('menuitem', { name: 'Download JSON' })).toBeFocused();
  await page.keyboard.press('ArrowLeft');
  await page.keyboard.press('Escape');
  await expect(trigger).toBeFocused();

  await trigger.press('ArrowDown');
  await page.getByRole('menuitem', { name: 'History', exact: true }).press('Enter');
  const history = page.getByRole('dialog', { name: 'Version history' });
  await expect(history).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(history).toBeHidden();
  await expect(trigger).toBeFocused();

  await trigger.press('ArrowDown');
  await page.keyboard.press('End');
  await expect(page.getByRole('menuitem', { name: 'Delete', exact: true })).toBeFocused();
  await page.keyboard.press('Enter');
  const confirmation = page.getByRole('dialog', { name: 'Delete dashboard' });
  await expect(confirmation).toBeVisible();
  await confirmation.getByRole('button', { name: 'Cancel' }).press('Enter');
  await expect(confirmation).toBeHidden();
  await expect(trigger).toBeFocused();
  await expect(page).toHaveURL(/\/dashboards\/cold-chain-overview$/);
});

test('every console route fits the page at 390 px', async ({ browser, baseURL }) => {
  test.setTimeout(240_000);
  const groups = [
    reviewRoutes.filter((route) => !route.startsWith('/admin') && !publicRoutes.has(route)),
    reviewRoutes.filter((route) => route.startsWith('/admin')),
    ...[...publicRoutes].map((route) => [route]),
  ];

  for (const routes of groups) {
    const context = await browser.newContext({
      baseURL,
      viewport: { width: 390, height: 844 },
      reducedMotion: 'reduce',
    });
    try {
      const page = await context.newPage();
      const session = await prepareReview(page, routes[0], 'populated', 'en', 'light', baseURL!);
      for (const [index, route] of routes.entries()) {
        await test.step(route, async () => {
          session.begin(route);
          const requested = reviewPath(route, 'populated');
          if (index > 0) {
            await navigateReview(page, requested, true);
          } else if (route === '/login/sso/complete') {
            // The SSO result has no heading. Both success and refusal offer a way back.
            await openPage(page, requested, page.getByRole('button'));
          } else if (route === '/security' || route === '/invitation') {
            // These standalone pages put their heading outside the console's main landmark.
            await openPage(page, requested, page.locator('h1'));
          } else {
            await openPage(page, requested);
          }
          const expected = route === '/admin' ? '/admin/tenants' : route === '/unknown-review-route' ? '/' : requested;
          await expect(page).toHaveURL((url) => url.pathname === new URL(expected, baseURL).pathname);
          await expect.poll(session.quiet).toBe(true);
          await page.waitForFunction(() => {
            const content = document.querySelector('[data-shot="page"]') ?? document.getElementById('root');
            return content?.textContent?.trim() && !content.querySelector('[data-shot="loading"]');
          }, undefined, { timeout: 10_000 });
          await expect.poll(session.quiet).toBe(true);
          await page.evaluate(() => document.fonts.ready);
          const overflow = await page.evaluate(() => {
            // The shell clips the document, so also measure the page's own scroll surface.
            // Nested tables, tabs and other intentional scrollers keep their own width.
            const page = document.querySelector('[data-shot="page"]');
            const surfaces = [document.documentElement, page, page?.firstElementChild,
              ...Array.from(page?.querySelectorAll(':scope > div > .overflow-auto') ?? [])];
            return surfaces.map((surface) => surface ? surface.scrollWidth - surface.clientWidth : 0);
          });
          expect.soft(Math.max(...overflow), `${route} horizontal page overflow in pixels`).toBe(0);
        });
      }
    } finally {
      await context.close();
    }
  }
});
