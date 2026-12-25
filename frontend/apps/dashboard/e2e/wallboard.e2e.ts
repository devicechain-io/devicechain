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
const frameTitle = 'Hourly water temperature readings from the secondary circulation pump';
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
  width = 360, locale = 'en', kiosk = false, frameReview = false, bucketCount = 1, wallboardEvidence = false,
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
    if (query.includes('publishedDashboard(')) {
      const board = frameReview ? {
        ...definition,
        schemaVersion: 2,
        canvas: { ...definition.canvas, grid: { columns: 4 }, breakpoints: { base: 0, wide: { minWidth: 800, columns: 12 } } },
        widgets: [
          { ...definition.widgets[0], frame: { header: 'show' }, options: { title: frameTitle, pageSize: 24 }, layout: {
            base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 3 },
            wide: { mode: 'grid', col: 5, row: 0, cols: 7, rows: 3 },
          } },
          { ...definition.widgets[1], layout: {
            base: { mode: 'grid', col: 0, row: 3, cols: 4, rows: 3 },
            wide: { mode: 'grid', col: 0, row: 0, cols: 5, rows: 3 },
          } },
        ],
      } : definition;
      return reply({ publishedDashboard: { definition: JSON.stringify(wallboardEvidence ? { ...board, wallboardEvidence } : board) } });
    }
    if (query.includes('devicesByToken(')) return reply({ devicesByToken: variables.tokens.map((token: string) => ({ token })) });
    if (query.includes('bucketedMeasurements(')) {
      reads.push(variables.criteria);
      if (failure) return route.fulfill({ status: 503, json: { errors: [{ message: 'Disconnected' }] } });
      const value = variables.criteria.deviceToken === 'pump-2' ? 42 : 99;
      return reply({ bucketedMeasurements: Array.from({ length: bucketCount }, (_, index) => ({
        bucketStart: new Date(Date.parse('2026-12-08T12:30:00Z') + index * 60_000).toISOString(),
        name: 'temperature', count: 1, avg: value, min: value, max: value, sum: value,
      })) });
    }
    return reply({ tenantBasemap: null });
  });
  await page.addInitScript((language) => localStorage.setItem('dc.locale', language), locale);
  await page.setViewportSize({ width, height: 800 });
  const search = new URLSearchParams({ dashboard: 'wall', theme, palette, from: start, to: end, 'bind.pump': 'pump-2' });
  if (kiosk) search.set('kiosk', '1');
  await page.goto(`/dash/?${search}`);
  return { reads, fail: () => { failure = true; }, recover: () => { failure = false; } };
}

const frameText = (page: Page, text: string) => page.locator('[data-widget="history"]').getByText(text, { exact: true });
const frameTip = (page: Page, text: string) => page.locator('[role="tooltip"]').filter({ hasText: text });

for (const width of [1440, 1024, 390]) {
  for (const theme of ['light', 'dark']) {
    for (const locale of ['en', 'de']) {
      test(`Depth frame tooltip fits at ${width}px ${theme} ${locale}`, async ({ page }) => {
        await openWallboard(page, theme, 'standard', { width, locale, frameReview: true });
        await expect(page.locator('html')).toHaveAttribute('lang', locale);
        await expect(page.locator('[data-dc-depth="glass"]')).toBeVisible();
        const trigger = frameText(page, frameTitle);
        // Use the frame control on the right edge at desktop width as well as at phone width.
        const exporter = page.locator('[data-widget="history"] button[aria-haspopup="menu"]');
        await exporter.hover();
        const exportTip = frameTip(page, (await exporter.getAttribute('aria-label'))!);
        await expect(exportTip).toBeVisible();
        const popup = exportTip.locator('..');
        const box = (await popup.boundingBox())!;
        expect(box.x).toBeGreaterThanOrEqual(8);
        expect(box.x + box.width).toBeLessThanOrEqual(width - 7);
        expect(box.y + box.height).toBeLessThanOrEqual(800);
        if (process.env.C16_SHOTS_DIR && width === 390 && theme === 'dark' && locale === 'de') {
          await page.screenshot({ path: join(process.env.C16_SHOTS_DIR, 'viewer-right-edge-390-dark-de.png') });
        }

        await trigger.hover();
        const tip = frameTip(page, frameTitle);
        await expect(tip).toBeVisible();
        const tipBox = (await tip.locator('..').boundingBox())!;
        expect(tipBox.x).toBeGreaterThanOrEqual(8);
        expect(tipBox.x + tipBox.width).toBeLessThanOrEqual(width - 7);
        if (process.env.C16_SHOTS_DIR) {
          await page.screenshot({ path: join(process.env.C16_SHOTS_DIR, `viewer-depth-${width}-${theme}-${locale}.png`) });
        }
      });
    }
  }
}

test('Depth frame exposes its title and subject in the keyboard tab order', async ({ page }) => {
  await openWallboard(page, 'dark', 'standard', { width: 390, frameReview: true });
  const title = frameText(page, frameTitle);
  await expect(title).toBeVisible();
  for (let index = 0; index < 30 && !(await title.evaluate((node) => node === document.activeElement)); index++) {
    await page.keyboard.press('Tab');
  }
  await expect(title).toBeFocused();
  const tip = frameTip(page, frameTitle);
  await expect(tip).toBeVisible();
  if (process.env.C16_SHOTS_DIR) {
    await page.screenshot({ path: join(process.env.C16_SHOTS_DIR, 'viewer-keyboard-390-dark-en.png') });
  }
  await page.keyboard.press('Escape');
  await expect(tip).toBeHidden();
  await expect(title).toBeFocused();
  await page.keyboard.press('Tab');
  const subject = frameText(page, 'pump-2');
  await expect(subject).toBeFocused();
  await expect(frameTip(page, 'pump-2')).toBeVisible();
});

test('Depth frame has no native title before any pointer or keyboard input', async ({ page }) => {
  await openWallboard(page, 'light', 'standard', { width: 390, frameReview: true });
  await expect(frameText(page, frameTitle)).toBeVisible();
  await expect(page.locator('[data-widget="history"] [title]')).toHaveCount(0);
});

test('Escape dismisses a hovered frame tooltip while focus stays outside the board', async ({ page }) => {
  await openWallboard(page, 'light', 'standard', { width: 390, frameReview: true });
  const title = frameText(page, frameTitle);
  await title.hover();
  const tip = frameTip(page, frameTitle);
  await expect(tip).toBeVisible();
  await expect(title).not.toBeFocused();
  await page.keyboard.press('Escape');
  await expect(tip).toBeHidden();
  await page.mouse.move(2, 2);
  await title.hover();
  await expect(tip).toBeVisible();
});

test('a frame tooltip paints over a scrolled history table', async ({ page }) => {
  await openWallboard(page, 'dark', 'standard', { width: 1440, frameReview: true, bucketCount: 24 });
  const title = frameText(page, frameTitle);
  const rows = page.locator('[data-widget="history"] [data-history-scroll]');
  await expect(rows.locator('table')).toBeVisible();
  await rows.hover();
  await page.mouse.wheel(0, 240);
  await expect.poll(() => rows.evaluate((node) => node.scrollTop)).toBeGreaterThan(0);
  await title.hover();
  const popup = frameTip(page, frameTitle).locator('..');
  await expect(popup).toBeVisible();
  // Turn hit-testing on temporarily to verify the popup paints above the table, not underneath it.
  expect(await popup.evaluate((node: HTMLElement) => {
    node.style.pointerEvents = 'auto';
    const box = node.getBoundingClientRect();
    const hit = document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2);
    node.style.pointerEvents = 'none';
    return node.contains(hit);
  })).toBe(true);
  if (process.env.C16_SHOTS_DIR) {
    await page.screenshot({ path: join(process.env.C16_SHOTS_DIR, 'viewer-scrolled-table.png') });
  }
});

test('a frame tooltip is mounted inside the fullscreen Depth board', async ({ page }) => {
  await openWallboard(page, 'dark', 'standard', { width: 1024, frameReview: true });
  const title = frameText(page, frameTitle);
  await page.evaluate(() => {
    // The viewer can replace the widget while it switches to the frozen window. Use the
    // actual click target so the fullscreen request is bound to the current board.
    document.addEventListener('click', (event) => {
      const board = (event.target as Element).closest('[data-dc-depth]');
      if (board) void board.requestFullscreen();
    }, { capture: true, once: true });
  });
  await title.click();
  await expect.poll(() => page.evaluate(() => document.fullscreenElement?.getAttribute('data-dc-depth'))).toBe('glass');
  await page.mouse.move(2, 2);
  await title.hover();
  const tip = frameTip(page, frameTitle);
  await expect(tip).toBeVisible();
  await expect.poll(() => tip.evaluate((node) => document.fullscreenElement?.contains(node))).toBe(true);
  if (process.env.C16_SHOTS_DIR) {
    await page.screenshot({ path: join(process.env.C16_SHOTS_DIR, 'viewer-fullscreen-depth.png') });
  }
});

test('a frame tooltip flips above the trigger at the bottom of the viewport', async ({ page }) => {
  await openWallboard(page, 'light', 'standard', { width: 390, locale: 'de', frameReview: true });
  const title = frameText(page, frameTitle);
  await expect(page.getByRole('region', { name: frameTitle }).getByText('42', { exact: true })).toBeVisible();
  const bottom = await title.evaluate((node) => node.getBoundingClientRect().bottom);
  await page.setViewportSize({ width: 390, height: Math.ceil(bottom + 8) });
  await title.hover();
  const tip = frameTip(page, frameTitle);
  await expect(tip).toBeVisible();
  await expect.poll(async () => {
    const [popup, trigger] = await Promise.all([tip.locator('..').boundingBox(), title.boundingBox()]);
    return popup && trigger ? popup.y + popup.height - trigger.y : Infinity;
  }).toBeLessThanOrEqual(0);
  if (process.env.C16_SHOTS_DIR) {
    await page.screenshot({ path: join(process.env.C16_SHOTS_DIR, 'viewer-bottom-edge-390-light-de.png') });
  }
});

for (const theme of ['light', 'dark']) {
  for (const palette of ['standard', 'operator']) {
    const width = palette === 'standard' ? 360 : 1024;
    test(`a frozen wallboard exports its selected range at ${width}px in ${theme} ${palette}`, async ({ page }, info) => {
      const { reads, fail, recover } = await openWallboard(page, theme, palette, { width, wallboardEvidence: true });
      const download = page.getByRole('button', { name: 'Download board data' });
      const reading = page.getByRole('region', { name: 'Pump history' }).getByText('42', { exact: true });
      await expect(reading).toBeVisible();
      await expect(page.locator('canvas').first()).toBeVisible();
      await expect(page.locator('time').filter({ hasText: 'Most recent successful update' })).toBeVisible();
      const beforeExport = reads.length;
      const customRange = page.getByRole('button', { name: 'Custom range' });
      let reachedRange = false;
      for (let i = 0; i < 20 && !(await download.evaluate((el) => el === document.activeElement)); i++) {
        await page.keyboard.press('Tab');
        reachedRange ||= await customRange.evaluate((el) => el === document.activeElement);
      }
      expect(reachedRange).toBe(true);
      await expect(download).toBeFocused();
      expect((await download.boundingBox())!.x + (await download.boundingBox())!.width).toBeLessThanOrEqual(width);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
      const saved = page.waitForEvent('download');
      await page.keyboard.press('Enter');
      const archive = await saved;
      const files = unzipSync(await readFile((await archive.path())!));
      expect(JSON.parse(strFromU8(files['board-context.json']))).toMatchObject({
        title: 'Pump wallboard',
        range: { mode: 'fixed', startTime: new Date(start).toISOString(), endTime: new Date(end).toISOString() },
        selection: [{ slot: 'pump', kind: 'device', token: 'pump-2' }],
        freshness: { stale: false },
      });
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
      recover();
      await page.getByRole('button', { name: 'Refresh data' }).press('Enter');
      await expect(page.getByRole('alert').filter({ hasText: 'Data is stale' })).toBeHidden();
      await page.screenshot({ path: info.outputPath('wallboard.png') });
    });
  }
}

test('the existing archive format is kept when wallboard evidence is unset', async ({ page }) => {
  await openWallboard(page, 'light', 'standard');
  await expect(page.locator('time').filter({ hasText: 'Last updated' })).toBeVisible();
  await expect(page.locator('canvas').first()).toBeVisible();
  const saved = page.waitForEvent('download');
  await page.getByRole('button', { name: 'Download board data' }).press('Enter');
  const archive = await saved;
  expect(Object.keys(unzipSync(await readFile((await archive.path())!)))).not.toContain('board-context.json');
});

for (const theme of ['light', 'dark']) {
  test(`phone kiosk evidence controls leave room for the board in ${theme}`, async ({ page }) => {
    await openWallboard(page, theme, 'operator', { kiosk: true, wallboardEvidence: true });
    const header = page.locator('.wallboard-evidence-header');
    const reading = page.getByRole('region', { name: 'Pump history' }).getByText('42', { exact: true });
    await expect(reading).toBeVisible();
    const download = header.getByRole('button', { name: 'Download board data' });
    for (let i = 0; i < 12 && !(await download.evaluate((el) => el === document.activeElement)); i++) {
      await page.keyboard.press('Tab');
    }
    await expect(download).toBeFocused();
    const fullscreen = header.locator('[data-shot="dash-fullscreen"] button');
    await expect(fullscreen).toBeVisible();
    const controls = (await header.boundingBox())!;
    expect((await reading.boundingBox())!.y).toBeGreaterThanOrEqual(controls.y + controls.height);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(360);
  });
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
