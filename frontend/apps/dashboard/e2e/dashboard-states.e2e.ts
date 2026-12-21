// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, test } from '@playwright/test';

const layout = { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 2 } };
const board = {
  schemaVersion: 3, title: 'Plant overview',
  canvas: { grid: { columns: 4 }, depth: 'glass', fullPage: true },
  slots: { picked: { type: 'device', defaultBinding: { kind: 'device', deviceToken: 'pump-1' } } },
  widgets: [{
    id: 'overview-card', type: 'latest-card', layout, pushState: 'detail', options: { title: 'Pump 7' },
    datasource: { kind: 'device', deviceToken: 'pump-7', measurements: ['temperature'] },
  }],
  states: [{
    id: 'detail', name: 'Pump detail', deviceSlot: 'picked',
    widgets: [{
      id: 'detail-card', type: 'latest-card', layout, options: { title: 'Pump temperature' },
      datasource: { kind: 'slot', slot: 'picked', measurements: ['temperature'] },
    }],
  }],
};

test('drills into a device, restores the detail URL, and returns to the overview', async ({ page }) => {
  const token = `h.${Buffer.from(JSON.stringify({ exp: Math.floor(Date.now() / 1000) + 3600 })).toString('base64url')}.s`;
  await page.addInitScript((accessToken) => sessionStorage.setItem('dc-dash-sso-session', JSON.stringify({
    accessToken, refreshToken: accessToken,
  })), token);
  await page.route('**/api/**/graphql', async (route) => {
    const { query, variables } = route.request().postDataJSON();
    if (query.includes('publishedDashboard(')) {
      return route.fulfill({ json: { data: { publishedDashboard: { definition: JSON.stringify(board) } } } });
    }
    if (query.includes('devicesByToken(')) {
      return route.fulfill({ json: { data: { devicesByToken: variables.tokens.filter((token: string) => token === 'pump-7').map((token: string) => ({ token })) } } });
    }
    if (query.includes('latestMeasurements(')) return route.fulfill({ json: { data: { latestMeasurements: [] } } });
    return route.fulfill({ json: { data: { tenantBasemap: null } } });
  });
  await page.routeWebSocket('**/graphql', (socket) => {
    socket.onMessage((message) => {
      const frame = JSON.parse(message.toString());
      if (frame.type === 'connection_init') socket.send('{"type":"connection_ack"}');
      if (frame.type !== 'subscribe' || !frame.payload.query.includes('measurementStream(')) return;
      const { deviceToken } = frame.payload.variables;
      socket.send(JSON.stringify({
        type: 'next', id: frame.id, payload: { data: { measurementStream: {
          id: deviceToken, deviceToken, eventType: 0, occurredTime: new Date().toISOString(),
          name: 'temperature', value: deviceToken === 'pump-7' ? 47 : 11, classifier: null,
        } } },
      }));
    });
  });

  await page.goto('/dash/?dashboard=plant');
  await expect(page.locator('[data-full-page]')).toBeVisible();
  await expect(page.locator('[data-dc-depth="glass"]')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Sign out' })).toHaveCount(0);
  await page.getByRole('button', { name: 'Open detail view' }).click();
  await expect(page).toHaveURL(/boardState=detail%7Epump-7/);
  await expect(page.getByRole('navigation', { name: 'Dashboard path' })).toContainText('Pump detail');
  await expect(page.locator('[data-widget="detail-card"]')).toContainText('47');
  await page.getByRole('button', { name: 'Back', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Open detail view' })).toBeVisible();
  await expect(page).toHaveURL(/dashboard=plant$/);

  await page.goto('/dash/?dashboard=plant&boardState=detail~pump-7');
  await expect(page.locator('[data-widget="detail-card"]')).toContainText('47');
  await page.getByRole('button', { name: 'Plant overview' }).click();
  await expect(page.getByRole('button', { name: 'Open detail view' })).toBeVisible();
  await expect(page).toHaveURL(/dashboard=plant$/);

  await page.goto('/dash/?dashboard=plant&boardState=detail~pump-2');
  await expect(page.getByRole('main').getByRole('alert')).toHaveText('This detail view is unavailable.');
  await expect(page.locator('[data-widget="detail-card"]')).toHaveCount(0);
});
