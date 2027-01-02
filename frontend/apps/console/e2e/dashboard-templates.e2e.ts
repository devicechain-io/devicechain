// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, test } from '@playwright/test';
import axe from 'axe-core';
import { openPage } from './page-checks';

const fixture = '/e2e/page/dashboard-templates.html';
const cards = '[data-shot="dashboard-template"]';

for (const theme of ['light', 'dark']) {
  for (const width of [1440, 1024, 390]) {
    test(`starter gallery is readable at ${width} in ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      // Exercise wrapping with longer translated card labels as well as the English view.
      await page.goto(fixture + '?theme=' + theme + '&lang=' + (width === 1024 ? 'de' : 'en'));
      await page.locator('[data-shot="new-button"]').click();
      const dialog = page.getByRole('dialog');
      await expect(dialog.locator(cards)).toHaveCount(8);
      for (const card of await dialog.locator(cards).all()) {
        await card.scrollIntoViewIfNeeded();
        const img = card.locator('img:visible');
        await expect.poll(() => img.evaluate((element) => (element as HTMLImageElement).naturalWidth)).toBeGreaterThan(0);
      }
      const overflowing = await dialog.evaluate((element) => {
        const bounds = element.getBoundingClientRect();
        return [...element.querySelectorAll<HTMLElement>('[data-shot="dashboard-template"]')]
          .filter((card) => {
            const box = card.getBoundingClientRect();
            return box.left < bounds.left || box.right > bounds.right || card.scrollWidth > card.clientWidth + 1;
          })
          .map((card) => card.getAttribute('aria-label'));
      });
      expect(overflowing).toEqual([]);
      if (width === 390) {
        const leftEdges = await dialog.locator(cards).evaluateAll((elements) =>
          elements.map((element) => element.getBoundingClientRect().left));
        expect(new Set(leftEdges).size).toBe(1);
      }
      await page.addScriptTag({ content: axe.source });
      const violations = await dialog.evaluate(async (element) => {
        const browserAxe = (window as unknown as { axe: typeof axe }).axe;
        return (await browserAxe.run(element, { runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa'] } })).violations;
      });
      expect(violations.map(({ id, nodes }) => ({ id, targets: nodes.map((node) => node.target) }))).toEqual([]);
    });
  }
}

test('keyboard focus returns to New dashboard and a template opens import review', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(fixture + '?limited');
  const opener = page.getByRole('button', { name: 'New dashboard' });
  await opener.focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('dialog', { name: 'New dashboard' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(opener).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('button', { name: 'Start with a blank dashboard' })).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(page.getByRole('button', { name: 'Smart building' })).toBeFocused();
  await page.keyboard.press('Enter');
  const review = page.getByRole('dialog', { name: 'Import dashboard' });
  await expect(review.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue('Smart building');
  await expect(review.locator('[data-shot="combobox"]')).toHaveCount(0);
  await expect(review.getByRole('alert')).toHaveCount(0);
});

test('an author with device read access can pick a meter in import review', async ({ page }) => {
  await page.goto(fixture);
  await page.getByRole('button', { name: 'New dashboard' }).click();
  await page.getByRole('button', { name: 'Energy', exact: true }).click();
  const picker = page.getByRole('dialog', { name: 'Import dashboard' }).locator('[data-shot="combobox"]');
  await picker.click();
  await page.locator('[data-shot="combobox-option"][data-shot-value="main-panel-meter"]').click();
  await expect(picker).toContainText('main panel meter');
});

const widgetsByStarter = {
  'fleet-overview': 8,
  'device-detail': 8,
  'alarms-board': 6,
  'smart-building': 5,
  energy: 5,
  'cold-chain': 5,
  'indoor-air-quality': 5,
  'operations-wallboard': 5,
};

for (const [id, count] of Object.entries(widgetsByStarter)) {
  test(`${id} opens unbound and stacks without overlap on a phone`, async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await openPage(page, fixture + '?unbound&board=' + id);
    const board = page.getByTestId('starter-board');
    const widgets = board.locator('[data-widget]');
    await expect(widgets).toHaveCount(count);
    if (id !== 'alarms-board') await expect(board.locator('[data-empty-state="unbound"]').first()).toBeVisible();
    if (id === 'cold-chain') {
      await expect(board.locator('[data-widget="alarm-count"] [data-empty-state="unbound"]')).toBeVisible();
      await expect(board.locator('[data-widget="alarms"] [data-empty-state="unbound"]')).toBeVisible();
    }
    const rectangles = await widgets.evaluateAll((nodes) => nodes.map((node) => node.getBoundingClientRect().toJSON()));
    rectangles.sort((a, b) => a.top - b.top);
    for (const [index, box] of rectangles.entries()) {
      expect(box.left).toBeCloseTo(rectangles[0].left);
      expect(box.right).toBeLessThanOrEqual(390);
      if (index > 0) expect(box.top).toBeGreaterThanOrEqual(rectangles[index - 1].bottom);
    }
  });
}
