// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, test } from '@playwright/test';

const plan = {
  schemaVersion: 2,
  title: 'Building plan',
  canvas: { grid: { columns: 4, gutter: 0, padding: 0 } },
  slots: { device: { type: 'device' } },
  widgets: [{
    id: 'plan', type: 'image',
    layout: { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 2 } },
    options: {
      title: 'Building plan', url: '/test-floor-plan.svg', alt: 'Floor plan', fit: 'fill',
      selectionTarget: 'device', openBoardSlot: 'device',
      hotspots: [
        { x: 0.35, y: 0.4, label: 'North mechanical room air handling unit', labelMode: 'both', deviceToken: 'air-handler', measurement: 'temperature', unit: '°C', action: 'device' },
        { x: 0.38, y: 0.43, label: 'Supply fan', labelMode: 'value', deviceToken: 'supply-fan', measurement: 'temperature', unit: '°C' },
        { x: 0.982, y: 0.04, label: 'East electrical and controls equipment room', labelMode: 'name', action: 'board', boardToken: 'east-room', deviceToken: 'room-sensor' },
        { x: 0.018, y: 0.96, label: 'South loading bay', labelMode: 'both', deviceToken: 'loading-bay', measurement: 'temperature', unit: '°C' },
      ],
      thresholds: [
        { measurement: 'temperature', value: 0, level: 'normal' },
        { measurement: 'temperature', value: 35, level: 'critical', label: 'Overheat' },
      ],
    },
  }],
};

for (const theme of ['light', 'dark']) {
  test(`floor plan labels stay readable and a room opens by keyboard in ${theme}`, async ({ page }, info) => {
    const dark = theme === 'dark';
    const token = `h.${Buffer.from(JSON.stringify({ exp: Math.floor(Date.now() / 1000) + 3600 })).toString('base64url')}.s`;
    await page.addInitScript((accessToken) => sessionStorage.setItem('dc-dash-sso-session', JSON.stringify({
      accessToken, refreshToken: accessToken,
    })), token);
    await page.route('**/test-floor-plan.svg', (route) => route.fulfill({
      contentType: 'image/svg+xml',
      body: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 800 400">
        <rect width="800" height="400" fill="${dark ? '#252d39' : '#eef2f6'}"/>
        <path d="M12 12H788V388H12ZM12 238H788M306 12V238M538 12V238M220 238V388M506 238V388"
              fill="none" stroke="${dark ? '#8fabc4' : '#65809b'}" stroke-width="3"/>
        <path d="M80 238H130M350 238H400M608 238H658" stroke="${dark ? '#252d39' : '#eef2f6'}" stroke-width="5"/>
      </svg>`,
    }));
    await page.routeWebSocket('**/graphql', (socket) => {
      socket.onMessage((message) => {
        const frame = JSON.parse(message.toString());
        if (frame.type === 'connection_init') socket.send('{"type":"connection_ack"}');
        if (frame.type !== 'subscribe' || !frame.payload.query.includes('measurementStream(')) return;
        const { deviceToken } = frame.payload.variables;
        const value = deviceToken === 'air-handler' ? 42 : deviceToken === 'supply-fan' ? 27 : 19;
        socket.send(JSON.stringify({
          type: 'next', id: frame.id, payload: { data: { measurementStream: {
            id: deviceToken, deviceToken, eventType: 0, occurredTime: new Date().toISOString(),
            name: 'temperature', value, classifier: null,
          } } },
        }));
      });
    });
    await page.route('**/api/**/graphql', async (route) => {
      const { query, variables } = route.request().postDataJSON();
      const reply = (data: unknown) => route.fulfill({ json: { data } });
      if (query.includes('publishedDashboard(')) {
        const board = variables.token === 'east-room' ? { ...plan, title: 'East room', widgets: [] } : plan;
        return reply({ publishedDashboard: { definition: JSON.stringify(board) } });
      }
      if (query.includes('devicesByToken(')) return reply({ devicesByToken: variables.tokens.map((token: string) => ({ token })) });
      return reply({ tenantBasemap: null });
    });

    await page.setViewportSize(dark ? { width: 390, height: 760 } : { width: 920, height: 720 });
    await page.goto(`/dash/?dashboard=plan&theme=${theme}`);
    const image = page.getByRole('img', { name: 'Floor plan' });
    const labels = page.locator('[data-image-hotspot-label]');
    await expect(labels).toHaveText([
      'North mechanical room air handling unit · 42 °C', '27 °C',
      'East electrical and controls equipment room', 'South loading bay · 19 °C',
    ]);
    await expect(page.getByRole('button', { name: /42 °C · Overheat/ })).toBeVisible();
    const box = (await image.boundingBox())!;
    const bounds = await Promise.all((await labels.all()).map((label) => label.boundingBox()));
    for (const [index, a] of bounds.entries()) {
      expect(a).not.toBeNull();
      expect(a!.x).toBeGreaterThanOrEqual(box.x);
      expect(a!.x + a!.width).toBeLessThanOrEqual(box.x + box.width);
      expect(a!.y).toBeGreaterThanOrEqual(box.y);
      expect(a!.y + a!.height).toBeLessThanOrEqual(box.y + box.height);
      for (const b of bounds.slice(index + 1)) {
        expect(a!.x + a!.width <= b!.x || b!.x + b!.width <= a!.x ||
          a!.y + a!.height <= b!.y || b!.y + b!.height <= a!.y).toBe(true);
      }
    }
    await page.locator('[data-widget="plan"]').screenshot({ path: info.outputPath(`floor-plan-${theme}.png`) });

    const equipment = page.getByRole('button', { name: /^North mechanical/ });
    await equipment.focus();
    await page.keyboard.press('Space');
    await expect(page).toHaveURL(/bind\.device=air-handler/);

    const room = page.getByRole('button', { name: /^East electrical/ });
    await room.focus();
    await page.keyboard.press('Enter');
    await expect(page).toHaveURL(/dashboard=east-room/);
    expect(new URL(page.url()).searchParams.get('bind.device')).toBe('room-sensor');
    await expect(page.getByText('East room', { exact: true })).toBeVisible();
  });
}
