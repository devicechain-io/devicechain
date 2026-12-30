// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A tenant chooser taller than the screen still scrolls to its first tenant.

import { expect, test } from '@playwright/test';

test('the first of many tenants can be reached', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const memberships = Array.from({ length: 24 }, (_, i) => ({ tenant: `tenant-${i + 1}`, roles: [], ssoRequired: false }));
  await page.route('**/api/**/graphql', (route) => {
    const { query } = route.request().postDataJSON();
    if (/\blogin\(/.test(query)) return route.fulfill({ json: { data: { login: { identityToken: 'id', memberships, mfaRequired: false } } } });
    return route.fulfill({ json: { errors: [{ message: 'not served' }] } });
  });
  await page.goto('/dash/');
  await page.locator('input[type=email]').fill('a@example.test');
  await page.locator('input[type=password]').fill('password');
  await page.locator('input[type=password]').press('Enter');
  const first = page.getByRole('button', { name: 'tenant-1', exact: true });
  await first.scrollIntoViewIfNeeded();
  await expect(first).toBeInViewport({ ratio: 1 });
});
