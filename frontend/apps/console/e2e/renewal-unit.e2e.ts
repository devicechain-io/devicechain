// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { join } from 'node:path';
import { expect, test, type Locator, type Page } from '@playwright/test';
import en from '../src/i18n/locales/en/provisioning.json' with { type: 'json' };
import de from '../src/i18n/locales/de/provisioning.json' with { type: 'json' };
import { openPage } from './page-checks';
import { prepareReview } from './review-fixtures';

const route = '/provisioning-profiles/certificate-fleet';
const profile = {
  id: 'certificate-fleet', token: 'certificate-fleet', provisionKey: 'certificate-fleet', name: 'Certificate fleet',
  description: null, strategy: 'ALLOW_NEW', credentialType: 'X509_CERTIFICATE', enabled: true,
  expiresAt: null, maxDevices: null, provisionedDeviceCount: 0, secretIssued: false,
  x509RenewalEnabled: true, x509RenewalGraceSeconds: 86_400, x509RetireOnFirstUse: false,
  createdAt: '2026-10-01T00:00:00Z', updatedAt: '2026-10-01T00:00:00Z',
  deviceType: { id: 'gateway', token: 'gateway', name: 'Gateway' },
  trustAnchor: { token: 'device-ca', name: 'Device CA' },
};

async function openRenewal(page: Page, baseURL: string, width: number, locale: string, theme: string) {
  await page.setViewportSize({ width, height: 840 });
  await prepareReview(page, route, 'populated', locale, theme, baseURL);
  const saves: unknown[] = [];
  await page.route('**/api/device-management/graphql', async (request) => {
    const { query, variables } = request.request().postDataJSON();
    if (query.includes('query ProvisioningProfileByToken')) {
      return request.fulfill({ json: { data: { provisioningProfilesByToken: [profile] } } });
    }
    if (query.includes('mutation SetProvisioningProfileRenewal')) {
      saves.push(variables);
      return request.fulfill({ json: { data: { setProvisioningProfileRenewal: {
        ...profile, x509RenewalGraceSeconds: variables.input.graceSeconds,
      } } } });
    }
    return request.fallback();
  });
  await openPage(page, route);
  await expect(page.locator('html')).toHaveAttribute('lang', locale);
  return saves;
}

async function expectTextFits(locator: Locator) {
  await expect.poll(() => locator.evaluate((node) => {
    const range = document.createRange();
    range.selectNodeContents(node);
    const text = range.getBoundingClientRect();
    const control = node.closest('[role="combobox"], [role="option"]')!;
    const box = control.getBoundingClientRect();
    const icon = control.querySelector('svg')?.getBoundingClientRect();
    return text.left >= box.left && text.right <= (icon?.left ?? box.right) && text.bottom <= box.bottom;
  })).toBe(true);
}

for (const width of [1440, 1024, 390]) {
  for (const theme of ['light', 'dark']) {
    for (const [locale, copy] of [['en', en], ['de', de]] as const) {
      test(`renewal unit keyboard and focus at ${width}px ${theme} ${locale}`, async ({ page, baseURL }) => {
        const saves = await openRenewal(page, baseURL!, width, locale, theme);
        const grace = page.getByRole('textbox', { name: copy.renewalGrace, exact: true });
        const unit = page.getByRole('combobox', { name: copy.renewalGraceUnit, exact: true });
        const save = page.getByRole('button', { name: copy.renewalSave, exact: true });
        await expect(unit).toHaveText(copy.renewalUnitDays);
        const unfocused = await unit.evaluate((node) => getComputedStyle(node).boxShadow);
        await grace.press('Tab');
        await expect(unit).toBeFocused();
        expect(await unit.evaluate((node) => node.matches(':focus-visible'))).toBe(true);
        expect(await unit.evaluate((node) => getComputedStyle(node).boxShadow)).not.toBe(unfocused);
        await unit.evaluate((node) => node.scrollIntoView({ block: 'center' }));
        const shot = process.env.C16_SHOTS_DIR;
        if (shot) await page.screenshot({ path: join(shot, `renewal-focus-${width}-${theme}-${locale}.png`), animations: 'disabled' });

        await page.keyboard.press('Enter');
        const list = page.getByRole('listbox');
        const days = list.getByRole('option', { name: copy.renewalUnitDays });
        const hours = list.getByRole('option', { name: copy.renewalUnitHours });
        await expect(days).toBeFocused();
        const box = (await list.boundingBox())!;
        expect(box.x).toBeGreaterThanOrEqual(0);
        expect(box.x + box.width).toBeLessThanOrEqual(width);
        if (shot) await page.screenshot({ path: join(shot, `renewal-menu-${width}-${theme}-${locale}.png`), animations: 'disabled' });
        await page.keyboard.press('ArrowUp');
        await expect(hours).toBeFocused();
        await page.keyboard.press('Escape');
        await expect(unit).toBeFocused();
        await expect(grace).toHaveValue('1');
        await page.keyboard.press('Space');
        await page.keyboard.press('Home');
        await expect(hours).toBeFocused();
        await page.keyboard.press('Enter');
        await expect(unit).toBeFocused();
        await expect(grace).toHaveValue('24');
        await expect(save).toBeDisabled();
        await grace.fill('48');
        await save.press('Enter');
        await expect(page.getByText(copy.renewalSaved, { exact: true })).toBeVisible();
        expect(saves).toEqual([{ token: profile.token, input: { graceSeconds: 172_800 } }]);
      });
    }
  }
}

test('a long translated unit fits in both the selected value and the popup at 390px', async ({ page, baseURL }) => {
  await openRenewal(page, baseURL!, 390, 'de', 'dark');
  const unit = page.getByRole('combobox', { name: de.renewalGraceUnit, exact: true });
  await expect(unit).toHaveText(de.renewalUnitDays);
  // Exercise translation expansion without changing the shipped catalog.
  const label = 'Vierundzwanzigstundeneinheiten für die Nachfrist';
  await page.evaluate(async ({ label, config }) => {
    const { default: i18n } = await import(config);
    i18n.addResource('de', 'provisioning', 'renewalUnitDays', label);
    await i18n.changeLanguage('en');
    await i18n.changeLanguage('de');
  }, { label, config: '/src/i18n/config.ts' });
  await expect(unit).toHaveText(label);
  await expectTextFits(unit.getByText(label, { exact: true }));
  await unit.evaluate((node) => node.scrollIntoView({ block: 'center' }));
  await unit.press('Enter');
  const list = page.getByRole('listbox');
  await expectTextFits(list.getByText(label, { exact: true }));
  const box = (await list.boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(0);
  expect(box.x + box.width).toBeLessThanOrEqual(390);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  if (process.env.C16_SHOTS_DIR) {
    await page.screenshot({ path: join(process.env.C16_SHOTS_DIR, 'renewal-long-label-390-dark-de.png'), animations: 'disabled' });
  }
});
