// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, test, type Locator } from '@playwright/test';

// Scroll only containers that the viewer can scroll. Every text fragment must then fit inside
// every clipping ancestor, including the real frame. A DOM visibility check alone misses this.
async function expectReadable(line: Locator) {
  await expect(line).toBeVisible();
  expect(await line.evaluate((element) => {
    const range = document.createRange();
    range.selectNodeContents(element);
    for (let parent = element.parentElement; parent; parent = parent.parentElement) {
      if (!/^(auto|scroll)$/.test(getComputedStyle(parent).overflowY)) continue;
      parent.scrollTop += range.getBoundingClientRect().top - parent.getBoundingClientRect().top;
    }
    for (const fragment of range.getClientRects()) {
      for (let parent = element.parentElement; parent; parent = parent.parentElement) {
        const style = getComputedStyle(parent);
        const box = parent.getBoundingClientRect();
        if (style.overflowY !== 'visible' && (fragment.top < box.top - 1 || fragment.bottom > box.bottom + 1)) return element.textContent;
        if (style.overflowX !== 'visible' && (fragment.left < box.left - 1 || fragment.right > box.right + 1)) return element.textContent;
      }
    }
    return null;
  })).toBeNull();
}

for (const theme of ['light', 'dark']) {
  test(`minimum German fleet card keeps a terminal refusal readable (${theme})`, async ({ page }) => {
    await page.goto(`/e2e/page/gate.html?fleet=refused&theme=${theme}`);
    const refusal = page.locator('[data-fleet-state="FLEET_MIXED_UNITS"] [data-level-empty]');
    await expect(refusal).toContainText('verschiedenen Einheiten');
    await expectReadable(refusal);
  });

  for (const result of ['value', 'empty']) {
    test(`minimum German fleet card keeps coverage, age and refusal readable (${theme}, ${result})`, async ({ page }) => {
      await page.goto(`/e2e/page/gate.html?fleet=${result}&theme=${theme}`);
      const coverage = page.locator('[data-fleet-coverage]');
      const age = page.locator('[data-fleet-state] time');
      const notice = page.locator('[data-fleet-refresh-failed]');
      await expectReadable(coverage);
      await expectReadable(age);
      await expectReadable(notice);
      await expect(age).toHaveText(/Vor 2 Min\. berechnet/i);
      await expect(notice).toContainText('Die Ger\u00e4te konnten gerade nicht best\u00e4tigt werden');
      if (result === 'empty') {
        await expect(notice).not.toContainText('Die letzte Summe');
        await expectReadable(page.locator('[data-level-empty]'));
      }
    });
  }
}
