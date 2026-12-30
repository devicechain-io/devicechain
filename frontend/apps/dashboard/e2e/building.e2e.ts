// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A published board with a building widget in the built /dash app: the same saved board, opened by two
// customers, shows each their own rooms. BUILDING_WIDGET_SHOTS names a directory for pictures.
import { expect, test, type Page } from '@playwright/test';
import { join } from 'node:path';
import { BUILDING_BOARD, buildingAnswer } from '../../../testdata/building-board';

const shots = process.env.BUILDING_WIDGET_SHOTS;

async function open(page: Page, customer: string, theme: string, size: { width: number; height: number }) {
  const token = `h.${Buffer.from(JSON.stringify({ exp: Math.floor(Date.now() / 1000) + 3600, scp: [`customer:${customer}`] })).toString('base64url')}.s`;
  await page.addInitScript((accessToken) => sessionStorage.setItem('dc-dash-sso-session', JSON.stringify({ accessToken, refreshToken: accessToken })), token);
  await page.routeWebSocket('**/graphql', (socket) => socket.onMessage((message) => { if (JSON.parse(message.toString()).type === 'connection_init') socket.send('{"type":"connection_ack"}'); }));
  await page.route('**/api/**/graphql', async (route) => {
    const { query, variables } = route.request().postDataJSON();
    if (query.includes('publishedDashboard(')) return route.fulfill({ json: { data: { publishedDashboard: { definition: BUILDING_BOARD } } } });
    const claims = JSON.parse(Buffer.from(route.request().headers().authorization.split('.')[1], 'base64url').toString());
    return route.fulfill({ json: { data: buildingAnswer(query, variables, claims.scp[0].split(':')[1]) ?? { tenantBasemap: null } } });
  });
  await page.setViewportSize(size);
  await page.goto(`/dash/?dashboard=plan&theme=${theme}`);
  await expect(page.locator('[data-building-state="ready"]')).toBeVisible();
}

/** Text that is cut off, or that leaves the widget. */
const cut = (page: Page) => page.locator('[data-widget="house"]').evaluate((widget) => {
  const edge = widget.getBoundingClientRect();
  return [...widget.querySelectorAll<HTMLElement>('[data-building-state] *')].filter((element) => {
    const box = element.getBoundingClientRect();
    return !element.closest('svg') && box.width > 0 && (box.right > edge.right + 1 || box.left < edge.left - 1);
  }).map((element) => element.textContent?.slice(0, 40));
});

for (const width of [1440, 390]) for (const theme of ['light', 'dark']) test(`a customer sees their rooms of the building, ${width} ${theme}`, async ({ page }) => {
  await open(page, 'harbor', theme, { width, height: 900 });
  await expect(page.locator('[data-room-drawing]')).toHaveCount(2);
  await expect(page.locator('[data-pin="cold-1"]')).toHaveAttribute('aria-label', /Alarm, 9\.6 temperature/);
  await expect(page.locator('[data-pin="fan-1"]')).toHaveAttribute('aria-label', /No reading/);
  expect(await cut(page)).toEqual([]);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  if (shots) { await page.evaluate(() => document.fonts.ready); await page.screenshot({ path: join(shots, `dash-${width}-${theme}.png`), animations: 'disabled' }); }
});

test('another customer opens the same board and sees only theirs', async ({ page }) => {
  await open(page, 'quayside', 'light', { width: 1440, height: 900 });
  await expect(page.locator('[data-room-drawing]')).toHaveCount(1);
  await expect(page.getByText('Fume hood').first()).toBeVisible();
  expect(await page.locator('body').textContent()).not.toMatch(/Plant room|Cold store|Pump|Buffer/);
  expect(BUILDING_BOARD).not.toMatch(/room|pump|Laboratory|Juniper House/i);
  if (shots) await page.screenshot({ path: join(shots, 'dash-second-customer.png'), animations: 'disabled' });
});

test('a floor and a device are chosen with the keyboard', async ({ page }) => {
  await open(page, 'harbor', 'light', { width: 390, height: 900 });
  await page.getByRole('button', { name: 'Floor 2' }).focus();
  await page.keyboard.press('Enter');
  await expect(page.locator('[data-pin]')).toHaveCount(0);
  await page.getByRole('region', { name: 'Rooms and devices' }).getByRole('button', { name: /^Pump 1/ }).focus();
  await page.keyboard.press('Space');
  await expect(page.locator('[data-pin="pump-1"]')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-chosen-device]')).toContainText('3.2');
});
