// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, test, type Locator, type Page } from '@playwright/test';
import axe from 'axe-core';
import path from 'node:path';
import { openPage } from './page-checks';
import { prepareReview } from './review-fixtures';

test.use({ viewport: { width: 1440, height: 1000 } });

const board = '/dashboards/cold-chain-overview';
const surfaces = [
  { name: 'sign-in', route: '/login' },
  { name: 'home', route: '/' },
  { name: 'search-palette', route: '/' },
  { name: 'devices', route: '/devices' },
  { name: 'device-detail', route: '/devices/pier-04' },
  { name: 'alarms', route: '/alarms' },
  { name: 'rules-canvas', route: '/device-profiles/cold-chain' },
  { name: 'dashboards', route: '/dashboards' },
  { name: 'dashboard-editor', route: board },
  { name: 'dashboard-viewer', route: `${board}?published=1` },
  { name: 'bulk-changes', route: '/bulk-changes' },
  { name: 'settings', route: '/admin/settings' },
] as const;

async function settle(page: Page, session: Awaited<ReturnType<typeof prepareReview>>) {
  await expect.poll(session.quiet).toBe(true);
  await expect(page.locator('[data-shot="loading"]:visible')).toHaveCount(0);
  await expect(page.locator('[data-shot="error"]:visible, vite-error-overlay')).toHaveCount(0);
  expect(session.errors).toEqual([]);
  expect(session.api.filter(({ errors }) => errors.length)).toEqual([]);
  await page.evaluate(() => document.fonts.ready);
}

async function open(page: Page, baseURL: string, route: string, theme: string) {
  const session = await prepareReview(page, route, 'populated', 'en', theme, baseURL);
  await openPage(page, route);
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
  await expect(page).toHaveURL(`${baseURL}${route}`);
  await expect(page.locator('html')).toHaveClass(theme === 'dark' ? /\bdark\b/ : /^(?!.*\bdark\b).*$/);
  await settle(page, session);
  return session;
}

async function violations(page: Page) {
  if (!(await page.evaluate(() => 'axe' in window))) await page.addScriptTag({ content: axe.source });
  return page.evaluate(async () => {
    const browserAxe = (window as unknown as { axe: typeof axe }).axe;
    const report = await browserAxe.run({ runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] } });
    return report.violations.map(({ id, nodes }) => ({
      id,
      nodes: nodes.map(({ target, failureSummary }) => ({ target, failureSummary })),
    }));
  });
}

async function screenshot(page: Page, name: string) {
  const directory = process.env.CONSOLE_A11Y_SHOTS;
  if (directory) await page.screenshot({ path: path.join(directory, `${name}.png`), animations: 'disabled' });
}

for (const theme of ['light', 'dark']) {
  test.describe(theme, () => {
    for (const { name, route } of surfaces) {
      test(name, async ({ page, baseURL }) => {
        const session = await open(page, baseURL!, route, theme);
        if (name === 'sign-in') {
          await page.locator('input[type="email"]').fill('operator@example.test');
          await page.locator('[data-shot="login-continue"]').click();
          await expect(page.locator('input[type="password"]')).toBeVisible();
        }
        if (name === 'search-palette') {
          await page.keyboard.press('Control+k');
          await expect(page.getByRole('combobox', { name: 'Search console' })).toBeFocused();
        }
        if (name === 'rules-canvas') {
          await page.getByRole('tab', { name: 'Detection rules', exact: true }).click();
          await page.locator('[data-shot="definition-add"]').click();
          await page.getByRole('radio', { name: 'Canvas' }).click();
          await expect(page.locator('.react-flow')).toBeVisible();
          await expect.poll(() => session.api.some(({ operation }) => /Compile/.test(operation))).toBe(true);
        }
        if (name === 'dashboard-editor') {
          await page.locator('[data-shot="dashboard-edit"]').click();
          await expect(page.getByRole('button', { name: 'Add widget', exact: true })).toBeVisible();
        }
        if (name === 'dashboard-viewer') {
          await expect(page.getByText('Cold storage temperature', { exact: true })).toBeVisible();
        }
        await settle(page, session);

        await screenshot(page, `${name}.${theme}`);
        if (process.env.CONSOLE_A11Y_PLANT === '1' && name === 'home' && theme === 'light') {
          await page.locator('main').evaluate((main) => main.append(document.createElement('button')));
        }
        expect(await violations(page)).toEqual([]);
      });
    }
  });
}

// Use the real sequential focus order, including the shell and any controls added by the page.
async function tabTo(page: Page, target: Locator) {
  for (let count = 0; count < 80; count++) {
    if (await target.and(page.locator(':focus')).count()) break;
    await page.keyboard.press('Tab');
  }
  await expect(target).toBeFocused();
}

test('keyboard creates a device after an announced save error', async ({ page, baseURL }) => {
  const session = await open(page, baseURL!, '/devices', 'light');
  let refused = false;
  await page.route('**/api/device-management/graphql', async (route) => {
    const { query, variables } = route.request().postDataJSON();
    if (/query DeviceByToken\b/.test(query) && variables?.tokens?.[0] === 'keyboard-sensor') {
      return route.fulfill({ json: { data: { devicesByToken: [] } } });
    }
    if (!refused && /mutation CreateDevice\b/.test(query)) {
      refused = true;
      return route.fulfill({ json: { errors: [{ message: 'The device could not be created. Try again.' }] } });
    }
    return route.fallback();
  });
  const opener = page.getByRole('button', { name: 'New device', exact: true });
  await page.keyboard.press('Tab');
  await expect(page.getByRole('link', { name: 'Skip to content' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.locator('#console-content')).toBeFocused();
  await tabTo(page, opener);
  await page.keyboard.press('Enter');
  const drawer = page.getByRole('dialog', { name: 'New device' });
  const name = drawer.getByRole('textbox', { name: 'Name', exact: true });
  await expect(name).toBeFocused();
  await page.keyboard.type('Keyboard sensor');
  const token = drawer.getByRole('textbox', { name: 'ID', exact: true });
  await expect(token).toHaveValue('keyboard-sensor');
  const type = drawer.getByRole('button', { name: /^Device type/ });
  await tabTo(page, type);
  await page.keyboard.press('Enter');
  await expect(page.getByRole('textbox', { name: 'Search…', exact: true })).toBeFocused();
  await expect(page.locator('[data-shot="combobox-option"]')).toHaveCount(3);
  expect(await violations(page)).toEqual([]);
  await page.keyboard.press('Enter');
  await expect(type).toBeFocused();
  await page.keyboard.press('Tab');
  const clear = drawer.getByRole('button', { name: 'Clear', exact: true });
  await expect(clear).toBeFocused();
  await tabTo(page, drawer.getByRole('textbox', { name: 'Description' }));
  const submit = drawer.getByRole('button', { name: 'Create device', exact: true });
  await tabTo(page, submit);
  await page.keyboard.press('Enter');
  await expect(drawer.getByRole('alert')).toHaveText('The device could not be created. Try again.');
  await expect(token).toHaveValue('keyboard-sensor');
  await screenshot(page, 'device-create-error.light');
  expect(await violations(page)).toEqual([]);
  await tabTo(page, submit);
  await page.keyboard.press('Enter');
  await expect(drawer).toBeHidden();
  await expect(opener).toBeFocused();
  const toast = page.locator('[aria-live="polite"]').filter({ hasText: 'Keyboard sensor' });
  await expect(toast).toContainText(/Device.*Keyboard sensor.*created/);
  await screenshot(page, 'device-created-toast.light');
  expect(session.api.some(({ operation, errors }) => operation === 'CreateDevice' && !errors.length)).toBe(true);
});

for (const width of [1440, 390]) {
  test(`keyboard pins a page and removes a favourite at ${width} px`, async ({ page, baseURL }) => {
    await page.setViewportSize({ width, height: 800 });
    let pins = [{ kind: 'DEVICE', key: '12' }, { kind: 'DASHBOARD', key: '7' }];
    await prepareReview(page, '/devices', 'populated', 'en', 'light', baseURL!);
    await page.route('**/api/*/graphql', async (route) => {
      const { query, variables } = route.request().postDataJSON();
      const answer = (data: object) => route.fulfill({ json: { data } });
      if (/query MyFavourites\b/.test(query)) return answer({ myFavourites: pins });
      if (/query FavouriteDevices\b/.test(query)) return answer({ devicesById: [{ id: '12', token: 'pier-04', name: 'Pier 04 temperature sensor' }] });
      if (variables?.criteria?.ids) return answer({ dashboards: { results: [], pagination: { pageStart: 0, pageEnd: 0, totalRecords: 0 } } });
      if (!/mutation SetFavourite\b/.test(query)) return route.fallback();
      const { kind, key } = variables.target;
      pins = pins.filter((pin) => pin.kind !== kind || pin.key !== key);
      if (variables.pinned) pins = [{ kind, key }, ...pins];
      return answer({ setFavourite: pins });
    });
    await page.goto('/devices');
    const star = page.getByRole('button', { name: 'Pin to favourites', exact: true });
    await star.press('Enter');
    await expect(star).toHaveAttribute('aria-pressed', 'true');
    await expect(star).toBeFocused();

    if (width < 768) await page.getByRole('button', { name: 'Toggle sidebar' }).press('Enter');
    const entry = page.getByRole('button', { name: /^Favourites/ });
    await entry.press('Enter');
    const list = page.getByRole('dialog', { name: 'Favourites' });
    await expect(list.getByRole('listitem')).toHaveCount(3);
    await expect(list.getByText('Unavailable')).toHaveCount(1);
    await expect(list).toBeInViewport({ ratio: 1 });
    expect(await violations(page)).toEqual([]);
    await screenshot(page, `favourites.${width}`);
    await tabTo(page, list.getByRole('button', { name: 'Remove Unavailable from favourites' }));
    await page.keyboard.press('Enter');
    await expect(list.getByRole('listitem')).toHaveCount(2);
    await tabTo(page, list.getByRole('link', { name: 'Pier 04 temperature sensor' }));
    await page.keyboard.press('Enter');
    await expect(page).toHaveURL(/\/devices\/pier-04$/);
    await expect(list).toBeHidden();
  });
}

test('keyboard cancels a confirmation and returns to its row action', async ({ page, baseURL }) => {
  await open(page, baseURL!, '/dashboards', 'dark');
  const row = page.getByRole('row', { name: /Cold-chain overview/ });
  const link = row.getByRole('link', { name: 'Cold-chain overview' });
  await tabTo(page, link);
  for (const name of ['Share', 'Clone', 'Delete']) {
    await page.keyboard.press('Tab');
    await expect(row.getByRole('button', { name, exact: true })).toBeFocused();
  }
  await page.keyboard.press('Enter');
  const dialog = page.getByRole('dialog', { name: 'Delete dashboard' });
  const cancel = dialog.getByRole('button', { name: 'Cancel' });
  await expect(cancel).toBeFocused();
  await page.keyboard.press('Shift+Tab');
  await expect(dialog.getByRole('button', { name: 'Delete' })).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(cancel).toBeFocused();
  await screenshot(page, 'delete-dashboard-dialog.dark');
  expect(await violations(page)).toEqual([]);
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await expect(row.getByRole('button', { name: 'Delete' })).toBeFocused();
});

test('keyboard opens, explores and dismisses the search palette', async ({ page, baseURL }) => {
  await open(page, baseURL!, '/', 'light');
  const opener = page.getByRole('button', { name: 'Search', exact: true });
  await tabTo(page, opener);
  await page.keyboard.press('Control+k');
  const palette = page.getByRole('dialog', { name: 'Search console' });
  const input = palette.getByRole('combobox');
  await expect(input).toBeFocused();
  const active = await input.getAttribute('aria-activedescendant');
  await page.keyboard.press('ArrowDown');
  await expect(input).not.toHaveAttribute('aria-activedescendant', active!);
  await expect(palette.getByRole('option', { selected: true })).toHaveCount(1);
  await page.keyboard.press('Tab');
  await expect(palette.getByRole('button', { name: 'Close' })).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(input).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(palette).toBeHidden();
  await expect(opener).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(input).toBeFocused();
  await page.keyboard.type('Dashboards');
  await expect(palette.getByRole('option', { name: 'Dashboards', exact: true, selected: true })).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(`${baseURL}/dashboards`);
});

test('keyboard moves a dashboard widget, undoes the move and leaves edit mode', async ({ page, baseURL }) => {
  await open(page, baseURL!, board, 'dark');
  const edit = page.getByRole('button', { name: 'Edit', exact: true });
  await tabTo(page, edit);
  await page.keyboard.press('Enter');
  const add = page.getByRole('button', { name: 'Add widget', exact: true });
  await expect(add).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('menu')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(add).toBeFocused();
  const widget = page.getByTestId('canvas-widget-reading-1');
  await tabTo(page, widget);
  const position = await widget.getAttribute('aria-label');
  await page.keyboard.press('ArrowDown');
  await expect(widget).not.toHaveAttribute('aria-label', position!);
  await expect(page.getByRole('status').filter({ hasText: 'Cold storage temperature is now' })).toBeAttached();
  await page.keyboard.press('Control+z');
  await expect(widget).toHaveAttribute('aria-label', position!);
  await tabTo(page, page.getByRole('button', { name: 'Done', exact: true }));
  await page.keyboard.press('Enter');
  await expect(edit).toBeFocused();
});

test('keyboard wires and unwires a node on the rules canvas', async ({ page, baseURL }) => {
  const session = await open(page, baseURL!, '/device-profiles/cold-chain', 'light');
  await page.getByRole('tab', { name: 'Detection rules', exact: true }).click();
  await page.locator('[data-shot="definition-add"]').click();
  await page.getByRole('radio', { name: 'Canvas' }).click();
  await expect(page.locator('.react-flow')).toBeVisible();
  await expect.poll(() => session.api.some(({ operation }) => /Compile/.test(operation))).toBe(true);

  // Add a threshold from the palette with the keyboard; it opens in the panel beside the canvas.
  const add = page.getByRole('button', { name: /^Threshold$/ });
  await tabTo(page, add);
  await page.keyboard.press('Enter');
  const wires = page.getByTestId('canvas-wires');
  await expect(wires).toBeVisible();
  await expect(wires.getByText('Nothing is wired to this node yet.')).toBeVisible();

  // Connect: the select offers only what the canvas accepts, and picking one makes the wire.
  const connect = wires.getByRole('combobox', { name: 'Add a wire' });
  await tabTo(page, connect);
  await page.keyboard.press('Enter');
  await page.getByRole('option', { name: /Take from .* \(out\)/ }).first().focus();
  await page.keyboard.press('Enter');
  await expect(wires.getByText(/\(out\) → .* \(in\)/)).toBeVisible();
  expect(await violations(page)).toEqual([]);

  // Remove it from the keyboard.
  const remove = wires.getByRole('button', { name: /^Remove wire / });
  await tabTo(page, remove);
  await page.keyboard.press('Enter');
  await expect(wires.getByText('Nothing is wired to this node yet.')).toBeVisible();
});
