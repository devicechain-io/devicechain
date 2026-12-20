// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { join } from 'node:path';
import { readFile } from 'node:fs/promises';
import { expect, test, type Page } from '@playwright/test';
import { strFromU8, unzipSync } from 'fflate';

const start = '2026-12-08T12:00:00Z';
const end = '2026-12-08T13:00:00Z';
const datasource = { kind: 'slot', slot: 'pump', measurements: ['temperature'] };
const layout = (row: number) => ({ base: { mode: 'grid', col: 0, row, cols: 12, rows: 3 } });
const definition = {
  schemaVersion: 1,
  title: 'Pump wallboard',
  canvas: { columns: 12, depth: 'glass' },
  slots: { pump: { type: 'device', label: 'Pump', defaultBinding: { kind: 'device', deviceToken: 'pump-1' } } },
  widgets: [
    { id: 'history', type: 'history-table', layout: layout(0), datasource, options: { title: 'Pump history' } },
    { id: 'chart', type: 'timeseries-chart', layout: layout(3), datasource, options: { title: 'Pump trend', timeBrush: true } },
  ],
};

async function openWallboard(page: Page, theme: string, palette: string, {
  width = 360, locale = 'en', kiosk = false,
} = {}) {
  let failure = false;
  const reads: { deviceToken: string; startTime: string; endTime: string }[] = [];
  const token = `h.${Buffer.from(JSON.stringify({ exp: Math.floor(Date.now() / 1000) + 3600 })).toString('base64url')}.s`;
  await page.addInitScript((accessToken) => sessionStorage.setItem('dc-dash-sso-session', JSON.stringify({
    accessToken, refreshToken: accessToken,
  })), token);
  await page.routeWebSocket('**/graphql', (socket) => {
    socket.onMessage((message) => {
      if (JSON.parse(message.toString()).type === 'connection_init') socket.send('{"type":"connection_ack"}');
    });
  });
  await page.route('**/api/**/graphql', async (route) => {
    const { query, variables } = route.request().postDataJSON();
    const reply = (data: unknown) => route.fulfill({ json: { data } });
    if (query.includes('publishedDashboard(')) return reply({ publishedDashboard: { definition: JSON.stringify(definition) } });
    if (query.includes('devicesByToken(')) return reply({ devicesByToken: variables.tokens.map((token: string) => ({ token })) });
    if (query.includes('bucketedMeasurements(')) {
      reads.push(variables.criteria);
      if (failure) return route.fulfill({ status: 503, json: { errors: [{ message: 'Disconnected' }] } });
      const value = variables.criteria.deviceToken === 'pump-2' ? 42 : 99;
      return reply({ bucketedMeasurements: [
        { bucketStart: '2026-12-08T12:30:00Z', name: 'temperature', count: 1, avg: value, min: value, max: value, sum: value },
      ] });
    }
    return reply({ tenantBasemap: null });
  });
  await page.addInitScript((language) => localStorage.setItem('dc.locale', language), locale);
  await page.setViewportSize({ width, height: 800 });
  const search = new URLSearchParams({ dashboard: 'wall', theme, palette, from: start, to: end, 'bind.pump': 'pump-2' });
  if (kiosk) search.set('kiosk', '1');
  await page.goto(`/dash/?${search}`);
  return { reads, fail: () => { failure = true; } };
}

for (const theme of ['light', 'dark']) {
  for (const palette of ['standard', 'operator']) {
    test(`a frozen wallboard exports its selected range at 360px in ${theme} ${palette}`, async ({ page }, info) => {
      const { reads, fail } = await openWallboard(page, theme, palette);
      const download = page.getByRole('button', { name: 'Download board data' });
      const reading = page.getByRole('region', { name: 'Pump history' }).getByText('42', { exact: true });
      await expect(reading).toBeVisible();
      await expect(page.locator('canvas').first()).toBeVisible();
      await expect(page.locator('time').filter({ hasText: 'Last updated' })).toBeVisible();
      const beforeExport = reads.length;
      const customRange = page.getByRole('button', { name: 'Custom range' });
      let reachedRange = false;
      for (let i = 0; i < 20 && !(await download.evaluate((el) => el === document.activeElement)); i++) {
        await page.keyboard.press('Tab');
        reachedRange ||= await customRange.evaluate((el) => el === document.activeElement);
      }
      expect(reachedRange).toBe(true);
      await expect(download).toBeFocused();
      expect((await download.boundingBox())!.x + (await download.boundingBox())!.width).toBeLessThanOrEqual(360);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(360);
      const saved = page.waitForEvent('download');
      await page.keyboard.press('Enter');
      const archive = await saved;
      const files = unzipSync(await readFile((await archive.path())!));
      const history = Object.entries(files).find(([name]) => name.includes('Pump-history') && name.endsWith('.csv'));
      expect(history).toBeDefined();
      const csv = strFromU8(history![1]);
      expect(csv).toContain('42');
      expect(csv).toContain('2026-12-08T12:30:00.000Z');
      expect(csv).not.toContain('99');
      const image = Object.entries(files).find(([name]) => name.endsWith('.png'));
      expect(Array.from(image?.[1].slice(0, 8) ?? [])).toEqual([137, 80, 78, 71, 13, 10, 26, 10]);
      expect(reads).toHaveLength(beforeExport);
      expect(reads.every((read) => read.deviceToken === 'pump-2' && Date.parse(read.startTime) >= Date.parse(start) &&
        Date.parse(read.endTime) <= Date.parse(end))).toBe(true);

      fail();
      await page.getByRole('button', { name: 'Refresh data' }).click();
      await expect(page.getByRole('alert').filter({ hasText: 'Data is stale' })).toBeVisible();
      // The chart seed uses the exact endpoint; the history table uses completed minute buckets.
      await expect.poll(() => [...new Set(reads.slice(beforeExport).map((read) => Date.parse(read.endTime)))].sort())
        .toEqual([Date.parse(end) - 1, Date.parse(end)]);
      await expect(reading).toBeVisible();
      await page.screenshot({ path: info.outputPath('wallboard.png') });
    });
  }
}

test.describe('wallboard range controls', () => {
  test.use({ timezoneId: 'America/New_York' });

  for (const { name, civilFrom, civilTo, from, to } of [
    { name: 'spring gap', civilFrom: '2026-03-08 02:15', civilTo: '2026-03-08 04:15', from: '2026-03-08T07:15:00.000Z', to: '2026-03-08T08:15:00.000Z' },
    { name: 'fall fold', civilFrom: '2026-11-01 01:15', civilTo: '2026-11-01 02:15', from: '2026-11-01T05:15:00.000Z', to: '2026-11-01T07:15:00.000Z' },
  ]) {
    test(`the absolute picker and time brush keep the same instants across the ${name}`, async ({ page }) => {
      await page.clock.setFixedTime(new Date('2026-12-09T12:00:00Z'));
      await openWallboard(page, 'light', 'standard', { width: 1200 });
      await page.getByRole('button', { name: 'Custom range' }).click();
      await page.getByRole('textbox', { name: 'From' }).fill(civilFrom);
      await page.getByRole('textbox', { name: 'To' }).fill(civilTo);
      await page.getByRole('button', { name: 'Apply', exact: true }).click();
      const fixed = page.locator('[data-time-range-absolute]');
      await expect(fixed).toHaveAttribute('aria-description', `${from} – ${to} (UTC)`);

      await page.getByRole('button', { name: 'Select time range' }).click();
      await page.getByRole('slider', { name: 'Selection start' }).press('ArrowRight');
      await page.getByRole('slider', { name: 'Selection end' }).press('ArrowLeft');
      await page.getByRole('button', { name: 'Apply to board' }).click();
      const movedFrom = new Date(Date.parse(from) + 1000).toISOString();
      const movedTo = new Date(Date.parse(to) - 1000).toISOString();
      await expect(fixed).toHaveAttribute('aria-description', `${movedFrom} – ${movedTo} (UTC)`);
    });
  }

  test('the time brush opens and applies from the keyboard, and its button stays clickable in a short cell with a wide font', async ({ page }) => {
    await openWallboard(page, 'light', 'standard', { width: 1200 });
    await page.addStyleTag({ content: '* { font-family: Verdana, "DejaVu Sans", sans-serif !important; }' });
    const open = page.getByRole('button', { name: 'Select time range' });
    await open.focus();
    await page.keyboard.press('Enter');
    const start = page.getByRole('slider', { name: 'Selection start' });
    await expect(start).toBeVisible();
    await start.focus();
    await page.keyboard.press('ArrowRight');
    await expect(start).toHaveAttribute('aria-valuenow', /\d+/);
    await page.getByRole('button', { name: 'Apply to board' }).press('Enter');
    await expect(page.getByRole('slider', { name: 'Selection start' })).toBeHidden();
  });

  for (const theme of ['light', 'dark']) {
    for (const [width, locale, calendar] of [
      [1440, 'es', 'Abrir calendario'],
      [390, 'zh-CN', '打开日历'],
    ] as const) {
      test(`opens a ${locale} calendar on a ${width}px ${theme} depth board`, async ({ page }) => {
        await openWallboard(page, theme, 'standard', { width, locale });
        await expect(page.locator('[data-dc-depth="glass"]')).toBeVisible();
        await page.locator('[data-time-range-custom]').click();
        await page.getByRole('button', { name: calendar }).first().click();
        const grid = page.getByRole('grid');
        await expect(grid).toBeVisible();
        expect((await grid.boundingBox())!.width).toBeLessThan(width);
        if (process.env.C16_SHOTS_DIR) {
          await page.screenshot({ path: join(process.env.C16_SHOTS_DIR, `board-${theme}-${width}-${locale}.png`) });
        }
        await page.keyboard.press('ArrowRight');
        await expect(grid.getByRole('button', { name: locale === 'es' ? /, 9 de diciembre/ : /12月9日/ })).toBeFocused();
        await page.keyboard.press('Escape');
        await expect(grid).toBeHidden();
        await expect(page.getByRole('button', { name: calendar }).first()).toBeFocused();
      });
    }
  }

  test('keeps an open picker clickable when the header enters fullscreen and text reflows', async ({ page }) => {
    await openWallboard(page, 'dark', 'standard', { width: 390 });
    await page.locator('[data-time-range-custom]').click();
    const from = page.getByRole('textbox', { name: 'From' });
    await from.fill('2026-12-08 07:15');

    // Let the picker mount before requesting fullscreen. In the same-click path either can win.
    const title = page.getByText('Pump wallboard', { exact: true });
    await title.evaluate((node) => {
      node.addEventListener('click', () => void node.closest('header')?.requestFullscreen(), { once: true });
    });
    await title.click();
    await expect.poll(() => page.evaluate(() => document.fullscreenElement?.tagName)).toBe('HEADER');

    // Swap text metrics after the transition, as a late font can do. This resizes the picker.
    await page.addStyleTag({ content: 'header, [data-absolute-picker] { font-family: monospace; line-height: 1.5; }' });
    const calendar = page.getByRole('button', { name: 'Open calendar' }).first();
    const hitTarget = await calendar.evaluate(async (button) => {
      // Let the popup's ResizeObserver place it using the new measurements.
      await new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve())));
      const { x, y, width, height } = button.getBoundingClientRect();
      const hit = document.elementFromPoint(x + width / 2, y + height / 2);
      if (button.contains(hit)) return 'calendar button';
      return hit?.closest('[data-time-range-absolute]') ? 'fixed-window label' : hit?.tagName;
    });
    expect(hitTarget).toBe('calendar button');
    await expect(from).toHaveValue('2026-12-08 07:15');
    await calendar.click();
    const grid = page.getByRole('grid');
    await expect(grid).toBeVisible();
    expect(await grid.evaluate((node) => document.fullscreenElement?.contains(node))).toBe(true);
  });

  test('keeps popups inside the fullscreen element and kiosk chrome available', async ({ page }) => {
    await openWallboard(page, 'dark', 'standard', { width: 390, kiosk: true });
    const fullscreen = page.locator('[data-shot="dash-fullscreen"] button');
    await fullscreen.click();
    await expect.poll(() => page.evaluate(() => Boolean(document.fullscreenElement))).toBe(true);

    await openWallboard(page, 'dark', 'standard', { width: 390 });
    await page.locator('[data-time-range-custom]').evaluate((button) => {
      button.addEventListener('click', () => void button.closest('header')?.requestFullscreen(), { once: true });
    });
    await page.locator('[data-time-range-custom]').click();
    await page.getByRole('button', { name: 'Open calendar' }).first().click();
    await expect(page.getByRole('grid')).toBeVisible();
    expect(await page.getByRole('grid').evaluate((grid) => document.fullscreenElement?.contains(grid))).toBe(true);
    await page.keyboard.press('Escape');
    await expect(page.getByRole('grid')).toBeHidden();
    await page.keyboard.press('Escape');
    // The tooltip on the absolute window is a library popup too, and must also stay inside the fullscreen element.
    await page.mouse.move(2, 2);
    await page.locator('[data-time-range-absolute]').hover();
    const tip = page.locator('[role="tooltip"]');
    await expect(tip).toBeVisible();
    expect(await tip.evaluate((node) => document.fullscreenElement?.contains(node))).toBe(true);
  });
});
