// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { test, expect, type Page } from '@playwright/test';
import { join } from 'node:path';
import { openPage } from './page-checks';
import { prepareReview } from './review-fixtures';

const deviceToken = 'pier-04-temperature-sensor';
const device = `/devices/${deviceToken}?tab=esim`;
const eid = '89012345678901234567890123455678';
const iccid = '89123456789012345678';
const provider = 'Harbor Mobile';
const reported = {
  eid, iccid, connectivityProvider: provider, activeProfile: 'Cold chain primary',
  source: 'DEVICE_REPORT', observedAt: '2026-12-18T10:30:00Z',
};

async function mockInventory(page: Page, options: {
  inventory?: () => typeof reported | null;
  old?: boolean;
  onSeed?: (request: Record<string, string>) => boolean;
} = {}) {
  await page.route('**/api/device-management/graphql', (route) => {
    const body = route.request().postDataJSON();
    if (/query DeviceESIM\b/.test(body.query)) {
      if (options.old) return route.fulfill({ json: { errors: [{
        message: 'Cannot query field "esim" on type "Device".', locations: [{ line: 4, column: 7 }],
      }] } });
      const esim = options.inventory ? options.inventory() : reported;
      return route.fulfill({ json: { data: { devicesByToken: [{ esim }] } } });
    }
    if (/mutation SeedDeviceEsim\b/.test(body.query) && options.onSeed) {
      const seedDeviceEsim = options.onSeed(body.variables.request);
      return route.fulfill({ json: { data: { seedDeviceEsim } } });
    }
    return route.fallback();
  });
}

test('a seed that loses to a device report shows no success', async ({ page, baseURL }) => {
  await prepareReview(page, device, 'populated', 'en', 'light', baseURL!);
  let inventory: typeof reported | null = null;
  await mockInventory(page, {
    inventory: () => inventory,
    onSeed: (request) => {
      expect(request).toMatchObject({ deviceToken, eid });
      inventory = reported;
      return false;
    },
  });
  await openPage(page, device);
  await expect(page.getByText(/No eSIM inventory yet/)).toBeVisible();
  await page.getByRole('button', { name: 'Record eSIM' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByLabel('EID', { exact: true })).toBeFocused();
  await dialog.getByLabel('EID', { exact: true }).fill(eid);
  await dialog.getByRole('button', { name: 'Record eSIM' }).click();
  await expect(dialog.getByRole('alert')).toHaveText('The device has already reported its eSIM. Nothing was saved.');
  await expect(page.getByText('eSIM inventory recorded.')).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(page.getByText(provider)).toBeVisible();
});

test('exact search and export keep the identifier out of every navigation entry', async ({ page, baseURL }) => {
  await prepareReview(page, '/devices', 'populated', 'en', 'light', baseURL!);
  await page.addInitScript((identifiers) => {
    const changes: string[] = [];
    for (const method of ['replaceState', 'pushState'] as const) {
      const original = history[method].bind(history);
      history[method] = (data, unused, url) => {
        if (identifiers.some((identifier) => JSON.stringify([data, url]).includes(identifier))) changes.push(method);
        original(data, unused, url);
      };
    }
    document.addEventListener('DOMContentLoaded', () => {
      document.body.dataset.esimHistory = changes.join(',');
    });
    window.addEventListener('esim-history-check', () => {
      document.body.dataset.esimHistory = changes.join(',');
    });
  }, [eid, iccid]);
  await page.goto('/devices');
  await page.getByRole('button', { name: 'More filters' }).click();
  const form = page.getByRole('form', { name: 'eSIM filters' });
  await form.getByRole('button', { name: 'Has eSIM' }).click();
  await page.getByRole('button', { name: 'Has inventory' }).click();
  await form.getByLabel('Connectivity provider').fill(provider);
  await form.getByLabel('Exact EID').fill(eid);
  await form.getByLabel('Exact ICCID').fill(iccid);
  const list = page.waitForResponse((r) => r.url().endsWith('/device-management/graphql') &&
    r.request().postDataJSON()?.variables?.criteria?.eid === eid);
  await form.getByLabel('Exact EID').press('Enter');
  const criteria = (await list).request().postDataJSON().variables.criteria;
  expect(criteria).toMatchObject({ eid, iccid, esimProvider: provider, hasEsim: true });
  const exportResponse = page.waitForResponse((r) => r.url().endsWith('/device-management/graphql') &&
    r.request().postDataJSON()?.variables?.criteria?.eid === eid);
  await page.getByRole('button', { name: 'Export CSV' }).click();
  expect((await exportResponse).request().postDataJSON().variables.criteria)
    .toMatchObject({ eid, iccid, esimProvider: provider, hasEsim: true });
  await expect(page).toHaveURL(new URL('/devices', baseURL!).href);
  await page.evaluate(() => window.dispatchEvent(new Event('esim-history-check')));
  await expect(page.locator('body')).toHaveAttribute('data-esim-history', '');
});

test('an older pod cannot broaden a filtered list or export', async ({ page, baseURL }) => {
  await prepareReview(page, '/devices', 'populated', 'en', 'light', baseURL!);
  await page.route('**/api/device-management/graphql', (route) => {
    const { variables } = route.request().postDataJSON();
    if (variables?.criteria?.esimProvider !== provider) return route.fallback();
    return route.fulfill({ json: { errors: [{
      message: 'Variable "criteria" got invalid value. Field "esimProvider" is not defined by type "DeviceSearchCriteria".',
    }] } });
  });
  await page.goto('/devices');
  await page.getByRole('button', { name: 'More filters' }).click();
  await page.getByLabel('Connectivity provider').fill(provider);
  await page.getByRole('button', { name: 'Apply eSIM filters' }).click();
  await expect(page.getByText(/This server cannot filter by eSIM yet/)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Export CSV' })).toBeDisabled();
  await expect(page.getByLabel('Connectivity provider')).toHaveValue(provider);
});

test('a device page still loads when the previous schema refuses eSIM', async ({ page, baseURL }) => {
  await prepareReview(page, device, 'populated', 'en', 'light', baseURL!);
  await mockInventory(page, { old: true });
  const refusal = page.waitForResponse((r) => r.url().endsWith('/device-management/graphql') &&
    /query DeviceESIM\b/.test(r.request().postDataJSON()?.query));
  await openPage(page, device);
  await refusal;
  await expect(page.getByRole('tab', { name: 'Overview' })).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByRole('heading', { name: /Pier 04 temperature sensor/ })).toBeVisible();
  await expect(page.getByRole('tab', { name: 'eSIM', exact: true })).toHaveCount(0);
});

test('a reader without identifier access sees masked identifiers and no exact search', async ({ page, baseURL }) => {
  await prepareReview(page, device, 'populated', 'en', 'light', baseURL!, ['device:read', 'device:write']);
  // Even an accidentally unmasked response must be masked in the console.
  await mockInventory(page);
  await page.goto(device);
  await expect(page.getByText('****5678', { exact: true })).toHaveCount(2);
  await expect(page.getByText(eid)).toHaveCount(0);
  await expect(page.getByText(iccid)).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Record eSIM' })).toHaveCount(0);
  await page.goto('/devices');
  await page.getByRole('button', { name: 'More filters' }).click();
  await expect(page.getByLabel('Connectivity provider')).toBeVisible();
  await expect(page.getByLabel('Exact EID')).toHaveCount(0);
  await expect(page.getByLabel('Exact ICCID')).toHaveCount(0);
});

for (const { name, theme, width } of [
  { name: 'light', theme: 'light', width: 1440 },
  { name: 'dark', theme: 'dark', width: 1440 },
  { name: 'phone', theme: 'light', width: 390 },
]) {
  test(`${name} inventory fits its viewport`, async ({ page, baseURL }) => {
    await page.setViewportSize({ width, height: 900 });
    await prepareReview(page, device, 'populated', 'en', theme, baseURL!, ['device:read']);
    await mockInventory(page);
    await openPage(page, device);
    await expect(page.getByText(provider)).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    if (process.env.ESIM_SCREENSHOTS) {
      await page.screenshot({ path: join(process.env.ESIM_SCREENSHOTS, `device-esim-${name}.png`) });
    }
  });
}
