// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Run against the lab's /scene.html. Counts actual WebGL frames and releases,
// including teardown during a context loss. No instrumentation in the widget.
import { chromium } from '@playwright/test';
import assert from 'node:assert/strict';

const browser = await chromium.launch({
  executablePath: process.env.CHROMIUM_PATH,
  args: ['--enable-unsafe-swiftshader'],
});
try {
  const page = await browser.newPage({ viewport: { width: 1920, height: 1080 } });
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  await page.addInitScript(() => {
    const stats = (window.stats = { mounted: 0, lost: 0, frames: [], renderer: '' });
    const seen = new WeakSet();
    const proto = WebGL2RenderingContext.prototype;
    const clear = proto.clear;
    proto.clear = function (mask) {
      if (this.canvas.matches?.('.sc-stage canvas') && mask & this.COLOR_BUFFER_BIT) {
        if (!seen.has(this)) {
          seen.add(this);
          stats.mounted++;
          const info = this.getExtension('WEBGL_debug_renderer_info');
          stats.renderer = info ? this.getParameter(info.UNMASKED_RENDERER_WEBGL) : this.getParameter(this.RENDERER);
          this.canvas.addEventListener('webglcontextlost', () => stats.lost++, { once: true });
        }
        stats.frames.push(performance.now());
      }
      return clear.call(this, mask);
    };
  });
  const url = process.argv[2] ?? 'http://localhost:5176/scene.html';
  await page.goto(url);
  await page.waitForFunction(() => window.stats.frames.length > 5);
  const nav = page.locator('nav button');
  async function measure() {
    const info = await page.evaluate(async () => {
      const { frames, renderer } = window.stats;
      const start = frames.length;
      await new Promise((resolve) => setTimeout(resolve, 5000));
      const values = frames.slice(start);
      const gaps = values
        .slice(1)
        .map((v, i) => v - values[i])
        .sort((a, b) => a - b);
      const canvas = document.querySelector('canvas');
      return {
        renderer,
        width: canvas.width,
        height: canvas.height,
        count: values.length,
        mean: (values.at(-1) - values[0]) / gaps.length,
        p95: gaps[Math.floor(0.95 * gaps.length)],
      };
    });
    console.log(info);
    assert(info.count > 2);
  }
  await measure();
  // Raycast a real surface, then check that the same part opens via keyboard.
  const tank = page.locator('.sc-pin').last();
  const { x, y } = await tank.boundingBox();
  await page.mouse.move(x, y);
  await page.waitForSelector('.sc-pin[data-active=true] span');
  await page.mouse.click(x, y);
  await page.waitForSelector('[data-part=tank][aria-pressed=true]');
  await page.locator('.sc-actions button').last().click();
  await page.locator('[data-part=bearing]').press('Enter');
  await page.waitForSelector('[data-part=bearing][aria-pressed=true]');
  await nav.last().click();
  await page.waitForFunction(() => window.stats.mounted === 2);
  await measure();
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.waitForSelector('.dc-scene[data-moving=false]');
  await page.waitForTimeout(500);
  const frames = () => page.evaluate(() => window.stats.frames.length);
  const stopped = await frames();
  await page.waitForTimeout(1600);
  assert.equal(await frames(), stopped, 'a still model kept drawing');
  await page.setViewportSize({ width: 640, height: 600 });
  for (let i = 3; i <= 50; i++) {
    await nav.nth((i - 1) % 2).click();
    await page.waitForFunction((n) => window.stats.mounted === n && window.stats.lost === n - 1, i);
  }
  await page.locator('canvas').evaluate((el) => el.getContext('webgl2').getExtension('WEBGL_lose_context').loseContext());
  await page.waitForSelector('.sc-layout[data-lost=true]');
  assert.equal(await page.locator('.sc-row').count(), 9);
  assert.deepEqual(
    await page.evaluate(() => [window.stats.mounted, window.stats.lost, document.querySelectorAll('canvas').length]),
    [50, 50, 0],
  );
  assert.deepEqual(errors, []);
  console.log('50 contexts released (49 switches + forced loss), no canvas left, 9 rows retained.');
} finally {
  await browser.close();
}
