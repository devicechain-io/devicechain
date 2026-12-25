// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, test } from '@playwright/test';
import { resolve } from 'node:path';
import { prepareReview } from './review-fixtures';

const board = 'cold-chain-overview';
const customerToken = 'harbor-foods';
const link = {
  id: 'public-link-fixture',
  version: 4,
  customerToken,
  createdAt: '2026-12-18T09:00:00Z',
  expiresAt: '2026-12-25T09:00:00Z',
  revokedAt: null,
};

for (const width of [1280, 360]) {
  for (const theme of ['light', 'dark']) {
    test(`public links fit and work by keyboard at ${width}px in ${theme}`, async ({ page, baseURL }) => {
      const route = width === 360 ? `/dashboards/${board}` : '/dashboards';
      await page.setViewportSize({ width, height: 800 });
      await page.clock.setFixedTime(new Date('2026-12-19T12:00:00Z'));
      await prepareReview(page, route, 'populated', 'en', theme, baseURL!);
      await page.route('**/api/dashboard-management/graphql', async (request) => {
        const { query, variables } = request.request().postDataJSON();
        if (/query DashboardSharing\b/.test(query)) {
          return request.fulfill({ json: { data: { dashboard: {
            token: board, publishedVersion: 4, sharedWith: [{ kind: 'CUSTOMER', token: customerToken }],
          } } } });
        }
        if (/query ListDashboardShareLinks\b/.test(query)) {
          return request.fulfill({ json: { data: { dashboardShareLinks: [
            link,
            { ...link, id: 'revoked-fixture', version: 3, revokedAt: '2026-12-18T10:00:00Z' },
          ] } } });
        }
        if (/mutation IssueDashboardShareLink\b/.test(query)) {
          expect(variables.input).toEqual({ dashboardToken: board, customerToken, version: 4, expiresInSeconds: 604800 });
          return request.fulfill({ json: { data: { createDashboardShareLink: {
            link: { ...link, id: 'new-link-fixture' }, credential: 'mock-public-viewer-credential',
          } } } });
        }
        return request.fallback();
      });

      await page.goto(route);
      const opener = width === 360
        ? page.getByRole('button', { name: 'Actions', exact: true })
        : page.locator('[data-shot="dashboard-share-button"]').first();
      const openShare = async () => {
        await opener.press('Enter');
        if (width === 360) await page.getByRole('menuitem', { name: 'Share', exact: true }).press('Enter');
      };
      await openShare();
      const drawer = page.getByRole('dialog', { name: 'Share Cold-chain overview' });
      const signedIn = drawer.getByRole('tab', { name: 'Signed-in access' });
      await signedIn.focus();
      await signedIn.press('ArrowRight');
      const panel = drawer.getByRole('tabpanel', { name: 'Public link' });
      await expect(panel).toBeVisible();
      await expect(panel.getByText('Harbor Foods').first()).toBeVisible();
      await expect(panel.getByText('Revoked', { exact: true })).toBeVisible();
      expect(await drawer.evaluate((element) => element.scrollWidth)).toBeLessThanOrEqual(await drawer.evaluate((element) => element.clientWidth));
      expect(await page.locator('html').evaluate((element) => element.classList.contains('dark'))).toBe(theme === 'dark');

      if (process.env.SHARE_LINK_SHOTS) {
        await page.evaluate(() => document.fonts.ready);
        await page.screenshot({ path: resolve(process.env.SHARE_LINK_SHOTS, `public-link-${theme}-${width}.png`) });
      }

      const expiry = panel.getByRole('combobox', { name: /Expires after/ });
      await expiry.press('Enter');
      await expect(page.getByRole('option', { name: '1 day', exact: true })).toBeFocused();
      await page.keyboard.press('End');
      await expect(page.getByRole('option', { name: '7 days', exact: true })).toBeFocused();
      await page.keyboard.press('Enter');
      await expect(expiry).toContainText('7 days');
      await panel.getByRole('button', { name: 'Create public link' }).press('Enter');
      await expect(panel.getByRole('button', { name: 'Copy link' })).toBeFocused();
      await expect(panel.getByTestId('issued-public-link')).toContainText('/dash/share.html#mock-public-viewer-credential');
      expect(page.url()).not.toContain('mock-public-viewer-credential');

      await page.keyboard.press('Escape');
      await expect(drawer).toHaveCount(0);
      await expect(opener).toBeFocused();
      await openShare();
      await drawer.getByRole('tab', { name: 'Public link' }).click();
      await expect(panel.getByRole('button', { name: 'Create public link' })).toBeVisible();
      await expect(panel.getByTestId('issued-public-link')).toHaveCount(0);
    });
  }
}
