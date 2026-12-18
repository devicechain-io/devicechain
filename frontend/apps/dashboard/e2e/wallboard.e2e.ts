// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { readFile } from 'node:fs/promises';
import { expect, test, type Page } from '@playwright/test';
import { strFromU8, unzipSync } from 'fflate';

const start = '2026-12-08T12:00:00Z';
const end = '2026-12-08T13:00:00Z';
const datasource = { kind: 'slot', slot: 'pump', measurements: ['temperature'] };
const layout = (row: number) => ({ base: { mode: 'grid', col: 0, row, cols: 4, rows: 3 } });
const definition = {
  schemaVersion: 1,
  title: 'Pump wallboard',
  canvas: { columns: 4 },
  slots: { pump: { type: 'device', label: 'Pump', defaultBinding: { kind: 'device', deviceToken: 'pump-1' } } },
  widgets: [
    { id: 'history', type: 'history-table', layout: layout(0), datasource, options: { title: 'Pump history' } },
    { id: 'chart', type: 'timeseries-chart', layout: layout(3), datasource, options: { title: 'Pump trend' } },
  ],
};

async function openWallboard(page: Page, theme: string, palette: string) {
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
  await page.setViewportSize({ width: 360, height: 800 });
  const search = new URLSearchParams({ dashboard: 'wall', theme, palette, from: start, to: end, 'bind.pump': 'pump-2' });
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
