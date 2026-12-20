// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, test, type Page } from '@playwright/test';

const fixture = '/e2e/page/gate.html';

async function open(page: Page, query: string) {
  await page.goto(`${fixture}?${query}`);
  await expect(page.locator('html')).toHaveAttribute('data-gate', 'ready');
  await expect(page.locator('[data-widget="return"]')).toContainText('28.7');
}

test('a legacy board renders the same pixels with or without unused elevation hints', async ({ page }) => {
  await open(page, 'depth=off&legacy');
  const card = page.locator('[data-widget="supply"]');
  await expect(card).toContainText('16.4');
  const before = await card.screenshot({ animations: 'disabled' });
  await open(page, 'depth=off');
  await expect(card).toContainText('16.4');
  expect((await card.screenshot({ animations: 'disabled' })).equals(before)).toBe(true);
  await expect(page.locator('[data-dc-resting], [data-dc-depth-styles]')).toHaveCount(0);
});

test('Depth layers real shadows and follows alarm state, motion preference and the operator palette', async ({ page }) => {
  await open(page, 'depth=glass&palette=operator');
  const board = page.locator('[data-dc-depth="glass"]');
  await expect(board).toHaveAttribute('data-palette', 'operator');
  await expect(page.locator('[data-widget="supply"] [data-dc-resting]')).toHaveAttribute('data-dc-resting', 'raised');
  await expect(page.locator('[data-widget="incidents"] [data-dc-lift]')).toHaveAttribute('data-dc-lift', 'critical');
  await expect(page.locator('[data-widget="backup"] [data-dc-lift]')).toHaveCount(0);

  const alarm = page.locator('[data-widget="return"] [data-dc-lift="critical"]');
  const healthy = page.locator('[data-widget="pressure"] [data-dc-resting]');
  const shadow = () => alarm.evaluate((el) => getComputedStyle(el, '::after').boxShadow);
  await expect.poll(shadow).toContain('44px');
  const lightShadow = await shadow();
  const restingShadow = () => healthy.evaluate((el) => getComputedStyle(el, '::before').boxShadow);
  const subdued = await restingShadow();
  await board.evaluate((el: HTMLElement) => el.style.setProperty('--dc-depth-rest-strength', '1'));
  expect(await restingShadow()).not.toBe(subdued);
  await board.evaluate((el: HTMLElement) => el.style.removeProperty('--dc-depth-rest-strength'));
  expect(await alarm.evaluate((el) => getComputedStyle(el.firstElementChild!, '::after').borderLeftWidth)).toBe('2px');
  expect(await alarm.evaluate((el) => getComputedStyle(el).transform)).toBe('none');
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await expect.poll(() => alarm.evaluate((el) => getComputedStyle(el).transform)).toBe('matrix(1, 0, 0, 1, 0, -3)');
  await page.locator('html').evaluate((el) => el.classList.add('dark'));
  await expect.poll(shadow).not.toBe(lightShadow);
  await board.evaluate((el: HTMLElement) => el.style.setProperty('--dc-depth-flat', 'rgb(1, 2, 3) 1px 2px 4px'));
  expect(await healthy.evaluate((el) => getComputedStyle(el, '::before').boxShadow)).toContain('rgb(1, 2, 3)');
});
