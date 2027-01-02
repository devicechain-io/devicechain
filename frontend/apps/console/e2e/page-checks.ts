// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { Locator, Page } from '@playwright/test';
import { join } from 'node:path';

/** Give lazy routes time to mount before the first assertion starts its five-second clock. */
export async function openPage(page: Page, url: string, ready: Locator = page.locator('main h1')) {
  await page.goto(url);
  await ready.waitFor({ state: 'visible', timeout: 30_000 });
}

/** What a person would call broken: sideways scrolling, cut-off text, a control the browser draws itself. `within` is the part of the page to measure. */
export const faults = (page: Page, within = 'main') => page.evaluate((within) => {
  const found: string[] = [];
  if (document.documentElement.scrollWidth > innerWidth) found.push(`the page is ${document.documentElement.scrollWidth} wide`);
  // A row of tabs that does not fit scrolls by itself.
  const inTabs = (element: Element) => !!element.closest('[role="tablist"]') || !!element.querySelector(':scope > [role="tablist"]');
  const visible = (element: Element) => { const box = element.getBoundingClientRect(); return box.width > 1 && box.height > 1 && !element.closest('[aria-hidden="true"]'); };
  for (const element of document.querySelectorAll('select,summary,progress,meter,input[type="checkbox"],input[type="radio"],input[type="date"],input[type="number"],input[type="range"],input[type="file"]')) {
    if (visible(element)) found.push(`native ${element.localName}`);
  }
  for (const element of document.querySelectorAll<HTMLElement>(`${within} *`)) {
    if (inTabs(element)) continue;
    const { overflowX, textOverflow } = getComputedStyle(element);
    // A text field scrolls by itself.
    if (visible(element) && element.localName !== 'input' && overflowX !== 'visible' && textOverflow !== 'ellipsis' && element.scrollWidth > element.clientWidth + 1 && !element.closest('table') && !element.querySelector('table')) {
      found.push(`${element.localName}.${element.className.slice(0, 60)} holds ${element.scrollWidth} in ${element.clientWidth}`);
    }
    if (visible(element) && element.getBoundingClientRect().right > innerWidth + 1 && !element.closest('table') && !element.querySelector('table')) found.push(`${element.localName} ends outside the window: ${element.textContent?.slice(0, 40)}`);
  }
  return found;
}, within);

/** A picture of the whole page, when a directory is given. */
export async function fullPageShot(page: Page, directory: string | undefined, name: string) {
  if (!directory) return;
  // The page scrolls inside the shell: make the window as tall as what it holds.
  const extra = await page.evaluate(() => Math.max(0, ...[...document.querySelectorAll('main, main *')].filter(e => /auto|scroll/.test(getComputedStyle(e).overflowY) && e.clientHeight > 300).map(e => e.scrollHeight - e.clientHeight)));
  const { width, height } = page.viewportSize()!;
  await page.setViewportSize({ width, height: height + extra });
  await page.screenshot({ path: join(directory, `${name}.png`), animations: 'disabled' });
  await page.setViewportSize({ width, height });
}
