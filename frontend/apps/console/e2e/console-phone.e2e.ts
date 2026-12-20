// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, test } from '@playwright/test';
import { navigateReview, prepareReview, publicRoutes, reviewPath, reviewRoutes } from './review-fixtures';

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
          await navigateReview(page, requested, index > 0);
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
