// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The dashboard editor's "Add widget" menu holds more entries than a laptop screen has room for. It must
// stay on the screen and scroll with the mouse wheel, so that the last widget can be picked and lands on the board.

import { expect, test } from '@playwright/test';
import { navigateReview, prepareReview, reviewPath } from './review-fixtures';

test('the last widget of the Add widget menu can be reached with the mouse at 1440x900', async ({ page, baseURL }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await prepareReview(page, '/dashboards/:token', 'populated', 'en', 'light', baseURL!);
  await navigateReview(page, reviewPath('/dashboards/:token', 'populated'), false);
  const onBoard = page.locator('[data-testid^="canvas-widget-"]');

  await page.getByRole('button', { name: 'Edit', exact: true }).click();
  await expect(onBoard).toHaveCount(3);

  await page.getByRole('button', { name: 'Add widget' }).click();
  const menu = page.getByRole('menu');
  const last = menu.getByRole('menuitem').last();
  await expect(last).not.toBeInViewport();
  // Measured once the menu has finished growing into place: while it is still scaled down it looks
  // smaller than it is, and hides an edge that ends up off the screen.
  await menu.evaluate((el) => Promise.all(el.getAnimations().map((animation) => animation.finished)));
  await expect.poll(async () => {
    const box = (await menu.boundingBox())!;
    return box.y >= 0 && box.y + box.height <= 900;
  }, 'the menu stays on the screen').toBe(true);

  // The mouse only: locator.click() would scroll the entry into view by itself.
  const box = (await menu.boundingBox())!;
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.mouse.wheel(0, 10_000);
  await expect(last).toBeInViewport({ ratio: 1 });
  const target = (await last.boundingBox())!;
  await page.mouse.click(target.x + target.width / 2, target.y + target.height / 2);
  await expect(menu).toBeHidden();
  await expect(onBoard).toHaveCount(4);
});
