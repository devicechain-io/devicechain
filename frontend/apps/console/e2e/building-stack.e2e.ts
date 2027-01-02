// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The building in 3D in a real browser with a real graphics context: what can be chosen and how, that
// nothing is drawn while nothing changes, and what is left when the graphics go away. STACK_SHOTS names a
// directory for pictures; STACK_MEASURE=1 also measures frames on a building at the limits.

import { expect, test, type Page } from '@playwright/test';
import { KINDS, MAX_EQUIPMENT, MAX_PIECES, MAX_PIPES } from '../src/routes/buildings/equipment';
import { housingOf, partOf, trianglesOf } from '../src/routes/buildings/stack/bodies';
import { DESKTOP, PHONE } from '../src/routes/buildings/stack/geometry';
import { faults, fullPageShot, openPage } from './page-checks';
import { expectPainted, painted, watchPainted } from './painted';

const shots = process.env.STACK_SHOTS;

interface Gl {
  // Cumulative, including repeated submissions without a clear.
  frames: number;
  draws: number;
  mostCalls: number;
  mostTriangles: number;
  // Just the current frame.
  calls: number;
  triangles: number;
  dots: number;
  batches: { triangles: number; instances: number }[];
}

/** Counts what the page asks the graphics card for. */
const countDrawing = (page: Page) => page.addInitScript(() => {
  const empty = () => ({ calls: 0, triangles: 0, dots: 0, batches: [] });
  const gl: Gl = { frames: 0, draws: 0, mostCalls: 0, mostTriangles: 0, ...empty() };
  Object.assign(window, { gl });
  const proto = WebGL2RenderingContext.prototype;
  const { drawArrays, drawArraysInstanced, drawElements, drawElementsInstanced, clear } = proto;
  proto.clear = function (mask) {
    gl.frames += 1;
    Object.assign(gl, empty());
    clear.call(this, mask);
  };
  function countDraw(context: WebGL2RenderingContext, mode: number, count: number, times?: number) {
    gl.draws += 1;
    gl.calls += 1;
    const instances = times ?? 1;
    const vertices = count * instances;
    let triangles = 0;
    if (mode === context.TRIANGLES) triangles = count / 3;
    if (mode === context.TRIANGLE_STRIP || mode === context.TRIANGLE_FAN) triangles = Math.max(0, count - 2);
    if (times !== undefined) gl.batches.push({ triangles, instances });
    gl.triangles += triangles * instances;
    if (mode === context.POINTS) gl.dots += vertices;
    gl.mostCalls = Math.max(gl.mostCalls, gl.calls);
    gl.mostTriangles = Math.max(gl.mostTriangles, gl.triangles);
  }
  proto.drawArrays = function (mode, first, count) {
    countDraw(this, mode, count);
    drawArrays.call(this, mode, first, count);
  };
  proto.drawArraysInstanced = function (mode, first, count, times) {
    countDraw(this, mode, count, times);
    drawArraysInstanced.call(this, mode, first, count, times);
  };
  proto.drawElements = function (mode, count, type, offset) {
    countDraw(this, mode, count);
    drawElements.call(this, mode, count, type, offset);
  };
  proto.drawElementsInstanced = function (mode, count, type, offset, times) {
    countDraw(this, mode, count, times);
    drawElementsInstanced.call(this, mode, count, type, offset, times);
  };
});
const drawn = (page: Page) => page.evaluate(() => ({ ...(window as unknown as { gl: Gl }).gl }));
/** Give the browser opportunities to draw, even when the scene has no work scheduled. */
const afterFrames = (page: Page, count: number) => page.evaluate(async (n) => {
  for (let i = 0; i < n; i++) await new Promise<number>((resolve) => { requestAnimationFrame(resolve); });
  return { ...(window as unknown as { gl: Gl }).gl };
}, count);

/** For views that glide to a stop. Test the idle case separately, without waiting for quiet. */
async function settled(page: Page): Promise<Gl> {
  let last = await drawn(page);
  await expect.poll(async () => {
    const before = last;
    last = await afterFrames(page, 4);
    return last.calls > 0 && last.frames === before.frames && last.draws === before.draws;
  }).toBe(true);
  return last;
}

async function expectIdle(page: Page, before: Gl) {
  const after = await afterFrames(page, 12);
  expect(after.frames - before.frames, 'WebGL frames while idle').toBe(0);
  expect(after.draws - before.draws, 'WebGL draw calls while idle').toBe(0);
}

const errors: string[] = [];
test.beforeEach(async ({ page }) => {
  errors.length = 0;
  page.on('pageerror', ({ message }) => errors.push(message));
  // Looking at every frame takes time of its own.
  if (!process.env.STACK_MEASURE) await watchPainted(page);
});
test.afterEach(async ({ page }) => {
  expect(errors).toEqual([]);
  if (!process.env.STACK_MEASURE) expect((await painted(page)).empty, 'frames in which the building was missing').toBe(0);
});

const toFloor = (page: Page, short: string) => page.getByTestId('floors').getByRole('radio', { name: new RegExp(`^${short}\\b`) }).click();
const VIEWS = { plan: 'Flat plan', stack: 'Stacked floors', full: '3D with walls' };
const show = (page: Page, view: keyof typeof VIEWS) => page.getByRole('radio', { name: VIEWS[view] }).click();
const chosen = (page: Page) => page.locator('main').getAttribute('data-chosen');
async function open(page: Page, query = '', view: keyof typeof VIEWS = 'stack') {
  await countDrawing(page);
  await openPage(page, `/e2e/page/building-stack.html?${query}`);
  await expect(page.getByTestId('plan')).toBeVisible();
  if (view === 'plan') return;
  await show(page, view);
  // Long enough for a building at the limits, drawn without a graphics card on a busy machine.
  await expect(page.locator('[data-floor="g"], [data-floor="f0"]').first()).toBeVisible({ timeout: 20_000 });
}
/** Where the tip of a device's marker is: just below it is the floor of its room. */
async function under(page: Page, device: string) {
  await settled(page);
  const box = (await page.locator(`[data-pin="${device}"]`).boundingBox())!;
  return { x: box.x + box.width / 2, y: box.y + box.height + 5 };
}

/** Turns the building by hand for 120 frames and says how long they took. */
async function turning(page: Page) {
  const times = await page.evaluate(async () => {
    const target = document.querySelector('[role=application]')!;
    const box = target.getBoundingClientRect();
    const send = (type: string, x: number) => target.dispatchEvent(new PointerEvent(type, { pointerId: 1, clientX: box.left + x, clientY: box.top + 200, buttons: 1, bubbles: true }));
    Element.prototype.setPointerCapture = () => {};
    const all: number[] = [];
    const next = () => new Promise<number>((resolve) => { requestAnimationFrame(resolve); });
    send('pointerdown', 100);
    let last = await next();
    for (let i = 1; i <= 120; i++) { send('pointermove', 100 + i * 2); const now = await next(); all.push(now - last); last = now; }
    send('pointerup', 340);
    return all.sort((a, b) => a - b);
  });
  const card = await page.evaluate(() => { const gl = document.createElement('canvas').getContext('webgl2')!; return gl.getParameter(gl.getExtension('WEBGL_debug_renderer_info')!.UNMASKED_RENDERER_WEBGL); });
  return { middleMs: times[60], slowestTwentiethMs: times[114], card };
}

for (const view of ['stack', 'full'] as const) for (const theme of ['light', 'dark']) for (const width of [1440, 400]) {
  test(`${view}, ${theme}, ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await open(page, `theme=${theme}`, view);
    await expectPainted(page, theme);
    await fullPageShot(page, shots, `${view}-ground-${width}-${theme}`);
    expect(await faults(page)).toEqual([]);
    await toFloor(page, '2');
    await page.getByRole('button', { name: /^Cold store \d/ }).click();
    await expect(page.locator('[data-pin="cold-1"]')).toBeVisible();
    await settled(page);
    await page.getByRole('application').scrollIntoViewIfNeeded();
    // Which names show and where they are come from one look: between two, a frame can hide one and clear its place.
    const names = (await page.locator('[data-room-name]').evaluateAll((all) => all.filter((element) => getComputedStyle(element).visibility === 'visible').map((element) => { const { x, y, right, bottom } = element.getBoundingClientRect(); return { x, y: y + 2, right, bottom: bottom - 2 }; })));
    expect(names.length).toBeGreaterThan(1);
    expect(names.filter((a, i) => names.some((b, j) => j > i && a.x < b.right && b.x < a.right && a.y < b.bottom && b.y < a.bottom))).toEqual([]);
    await expectPainted(page, theme);
    await fullPageShot(page, shots, `${view}-cold-store-${width}-${theme}`);
    expect(await faults(page)).toEqual([]);
  });
}

for (const lang of ['de', 'es', 'zh-CN']) for (const width of [1440, 400]) test(`full in ${lang}, ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 });
  await page.goto(`/e2e/page/building-stack.html?lang=${lang}`);
  await page.locator('[data-shot-option="full"]').click();
  await expect(page.locator('[data-floor="g"]')).toBeVisible();
  await expectPainted(page);
  await fullPageShot(page, shots, `full-${lang}-${width}`);
  expect(await faults(page)).toEqual([]);
});

test('the floors are picked and listed from the lowest up', async ({ page }) => {
  await open(page, '', 'plan');
  expect(await page.getByTestId('floors').getByRole('radio').allTextContents()).toEqual(['B1', 'G', '1', '2']);
  const listed = await page.locator('section[aria-label]').evaluateAll((all) => all.map((section) => section.getAttribute('aria-label')!));
  expect(listed.filter((name) => /floor|Basement/i.test(name))).toEqual(['Basement', 'Ground floor', 'Floor 1', 'Floor 2']);
});

const screens = [
  { width: 390, height: 844, limits: PHONE, calls: 150, triangles: 150_000 },
  { width: 1920, height: 1080, limits: DESKTOP, calls: 500, triangles: 1_000_000 },
];

for (const { width, height } of screens) {
  test(`the flat plan downloads neither scene.js nor three.js until Stacked floors opens, ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    // A fresh browser context for each width. Count requests from navigation,
    // including preloads, even if a download has not finished yet.
    const asked: string[] = [];
    const scene = /\/buildings\/stack\/scene\.js$/;
    const meshes = /\/buildings\/stack\/(bodies|pipes|walls)\.ts$/;
    const three = /[/_.-]three[./_-]/i;
    const viewport = /\/viewport3d\/viewport\.js$/;
    page.on('request', (request) => {
      const path = new URL(request.url()).pathname;
      if (scene.test(path) || meshes.test(path) || three.test(path) || viewport.test(path)) asked.push(path);
    });
    await open(page, 'equipment&pipes', 'plan');
    await page.locator('[data-pin="fridge"]').press('Enter');
    await page.locator('[data-equipment="pipe-0"]').click();
    await expect(page.locator('[data-pipe]')).toHaveCount(5);
    await expect(page.locator('[data-body="pipe-0"]')).toHaveAttribute('aria-pressed', 'true');
    await page.getByRole('radio', { name: VIEWS.stack }).hover();
    const flat = await afterFrames(page, 4);
    expect(asked, '3D requests on the flat plan').toEqual([]);
    expect(flat.draws).toBe(0);

    await show(page, 'stack');
    await expect(page.locator('[data-floor="g"]')).toBeVisible();
    expect(asked).toEqual(expect.arrayContaining([expect.stringMatching(scene), expect.stringMatching(three)]));
    expect((await drawn(page)).triangles).toBeGreaterThan(0);
  });

  test(`the idle stack draws zero frames and wakes on one arrow key, ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    // One step, without a glide. Give the initial resize and intersection
    // observers a turn, then sample unconditionally, even for a perpetual loop.
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await open(page, 'equipment&pipes');
    const view = page.getByRole('application');
    await view.focus();
    const pin = page.locator('[data-pin="fridge"]');
    const position = () => pin.evaluate((element) => element.style.transform);
    const start = await afterFrames(page, 4);
    expect(start.frames).toBeGreaterThan(0);
    expect(start.triangles).toBeGreaterThan(0);
    const before = await position();
    await expectIdle(page, start);

    await page.keyboard.press('ArrowRight');
    const turned = await afterFrames(page, 4);
    expect(turned.frames - start.frames, 'frames after one turn').toBeGreaterThan(0);
    expect(turned.draws - start.draws, 'draws after one turn').toBeGreaterThan(0);
    expect(turned.triangles).toBeGreaterThan(0);
    expect(await position()).not.toBe(before);
    await expectIdle(page, turned);
  });
}

test('a room, a marker, a dot and a floor name are chosen with the mouse, and the choice stays from view to view', async ({ page }) => {
  await open(page);
  const cold = await under(page, 'cold-1');
  await page.mouse.click(cold.x, cold.y);
  expect(await chosen(page)).toBe('2/cold/');
  await show(page, 'full');
  await expect(page.locator('[data-pin="cold-1"]')).toBeVisible();
  expect(await chosen(page)).toBe('2/cold/');
  await page.locator('[data-pin="cold-1"]').click();
  await show(page, 'plan');
  await expect(page.locator('[data-testid=plan] [data-pin="cold-1"]')).toHaveAttribute('aria-pressed', 'true');
  await show(page, 'stack');
  await expect(page.locator('[data-testid=stack] [data-pin="cold-1"]')).toHaveAttribute('aria-pressed', 'true');
  expect(await chosen(page)).toBe('2/cold/cold-1');
  await page.locator('[data-floor="1"]').click();
  expect(await chosen(page)).toBe('1//');
  // Its floor is no longer the chosen one, so this device is a dot now, where its marker was.
  await page.locator('[data-floor="2"]').click();
  await settled(page);
  const spot = await under(page, 'studio-climate');
  await page.locator('[data-floor="2"]').click();
  await page.mouse.click(spot.x, spot.y - 5);
  expect(await chosen(page)).toMatch(/^2\/studio\//);
});

for (const width of [1440, 400]) test(`the name of a room stands in that room, ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 });
  await open(page);
  for (const floor of ['g', '2']) {
    await page.locator(`[data-floor="${floor}"]`).click();
    await settled(page);
    await page.getByRole('application').scrollIntoViewIfNeeded();
    // Which names show and where they are come from one look: between two, a frame can hide one and clear its place.
    const names = await page.locator('[data-room-name]').evaluateAll((all) => all.filter((element) => getComputedStyle(element).visibility === 'visible').map((element) => { const { x, y, width, height } = element.getBoundingClientRect(); return { room: element.getAttribute('data-room-name')!, x: x + width / 2, y: y + height / 2 }; }));
    expect(names.length).toBeGreaterThan(2);
    for (const { room, x, y } of names) {
      await page.mouse.click(x, y);
      expect(await chosen(page)).toBe(`${floor}/${room}/`);
    }
  }
});

test('a dot on another floor is chosen, and dragging turns the building without choosing', async ({ page }) => {
  await open(page);
  await expect(page.locator('[data-pin="lab-humidity"]')).toHaveCount(0);
  await settled(page);
  // The lab lies left of the cold store on the same floor: look for the dot along the way.
  const cold = await under(page, 'cold-1');
  let found = '';
  for (let dx = 60; dx < 200 && !found.endsWith('lab-humidity'); dx += 6) for (let dy = 20; dy < 110 && !found.endsWith('lab-humidity'); dy += 8) {
    await page.mouse.click(cold.x - dx, cold.y + dy);
    found = (await chosen(page))!;
    await page.keyboard.press('Escape');
    await toFloor(page, 'G');
  }
  expect(found).toBe('2/lab/lab-humidity');
  const before = await page.locator('[data-pin="fridge"]').boundingBox();
  await page.mouse.move(cold.x, cold.y);
  await page.mouse.down();
  await page.mouse.move(cold.x + 90, cold.y + 10, { steps: 5 });
  await page.mouse.up();
  expect(await chosen(page)).toBe('g//');
  expect((await page.locator('[data-pin="fridge"]').boundingBox())!.x).not.toBeCloseTo(before!.x, 0);
});

test('everything works with the keyboard alone', async ({ page }) => {
  await open(page);
  await page.getByRole('radio', { name: VIEWS.stack }).focus();
  await page.keyboard.press('Tab');
  await expect(page.getByRole('application')).toBeFocused();
  await page.keyboard.press('PageUp');
  await page.keyboard.press('PageUp');
  expect(await chosen(page)).toBe('2//');
  const pin = page.locator('[data-pin="cold-1"]');
  const before = (await pin.boundingBox())!;
  await page.keyboard.press('ArrowRight');
  await expect.poll(async () => (await pin.boundingBox())!.x).not.toBe(before.x);
  await page.keyboard.press('Home');
  await expect.poll(async () => Math.round((await pin.boundingBox())!.x)).toBe(Math.round(before.x));
  // From the picture on to the floor names, then the markers.
  await page.keyboard.press('Tab');
  await expect(page.locator('[data-floor="2"]')).toBeFocused();
  for (let i = 0; i < 4; i++) await page.keyboard.press('Tab');
  await expect(page.locator('[data-pin]:focus')).toHaveCount(1);
  await pin.focus();
  await page.keyboard.press('Enter');
  expect(await chosen(page)).toBe('2/cold/cold-1');
  await page.getByRole('button', { name: /^Lab \d/ }).focus();
  await page.keyboard.press('Space');
  expect(await chosen(page)).toBe('2/lab/');
  await page.getByRole('application').focus();
  await page.keyboard.press('Escape');
  expect(await chosen(page)).toBe('2//');
});

test.describe('on a touch screen', () => {
  test.use({ hasTouch: true, isMobile: true, viewport: { width: 400, height: 860 } });
  // The browser sends a finger's click some time after the finger has left, and the choice it made may have
  // moved the picture by then. On a busy machine that happens now and then; `early` makes it happen always.
  for (const early of [false, true]) test(`a tap chooses a room and a marker${early ? ', also when the picture moves before the click' : ''}`, async ({ page }) => {
    await open(page);
    const cold = await under(page, 'cold-1');
    if (early) await page.evaluate(({ x, y }) => {
      // The frame that the choice asks for, the next one asked for, is drawn at once: before the click.
      addEventListener('pointerup', () => {
        const real = window.requestAnimationFrame;
        window.requestAnimationFrame = (draw) => { window.requestAnimationFrame = real; queueMicrotask(() => draw(performance.now())); return 0; };
      }, { capture: true, once: true });
      addEventListener('touchend', () => Object.assign(window, { underFinger: document.elementFromPoint(x, y)?.closest('[data-pin]')?.getAttribute('data-pin') }), { once: true });
    }, cold);
    await page.touchscreen.tap(cold.x, cold.y);
    // The marker had come down to where the finger was, so the click had something to land on.
    if (early) await expect.poll(() => page.evaluate(() => (window as unknown as { underFinger?: string }).underFinger)).toBe('cold-1');
    expect(await chosen(page)).toBe('2/cold/');
    await expect(page.getByRole('application')).toBeFocused();
    await page.locator('[data-pin="cold-1"]').tap();
    expect(await chosen(page)).toBe('2/cold/cold-1');
  });
  test('a tap chooses equipment on the flat plan', async ({ page }) => {
    await open(page, 'equipment=crowd', 'plan');
    await toFloor(page, 'B1');
    await page.locator('[data-body="eq-27"]').tap();
    expect(await chosen(page)).toBe('b/plant/eq-27');
    // Five pixels wide here: the nearest one is meant.
    const valve = (await page.locator('[data-footprint="eq-21"] polygon').first().boundingBox())!;
    await page.touchscreen.tap(valve.x + valve.width / 2 + 3, valve.y + valve.height + 5);
    expect(await chosen(page)).toBe('b/plant/eq-21');
  });
});

const lose = (page: Page) => page.locator('[data-testid=stack] canvas').evaluate((canvas: HTMLCanvasElement) => canvas.getContext('webgl2')!.getExtension('WEBGL_lose_context')!.loseContext());

test('after the graphics context is lost the flat plan is back with the same choice, says why, and 3D can be opened again', async ({ page }) => {
  await open(page);
  await page.locator('[data-pin="cold-1"]').click();
  await page.getByRole('application').focus();
  await lose(page);
  await expect(page.getByRole('alert')).toContainText('The 3D view stopped');
  await expect(page.getByRole('alert')).toBeFocused();
  await expect(page.locator('[data-testid=plan] [data-pin="cold-1"]')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByTestId('chosen-device')).toContainText('Cold store temperature');
  await fullPageShot(page, shots, 'context-lost-1440-light');
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.locator('[data-testid=stack] [data-pin="cold-1"]')).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
});

// ---- Equipment

/** Just under its name, on the body itself. */
async function onBody(page: Page, name: string) {
  await settled(page);
  const box = (await page.locator('[data-tag]:visible').filter({ hasText: name }).boundingBox())!;
  return { x: box.x + box.width / 2, y: box.y + box.height + 9 };
}

for (const view of ['stack', 'full'] as const) for (const theme of ['light', 'dark']) for (const width of [1440, 400]) test(`equipment, ${view}, ${theme}, ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 });
  await open(page, `equipment&theme=${theme}`, view);
  await toFloor(page, 'B1');
  await expect(page.locator('[data-tag]:visible').filter({ hasText: 'Booster pump' })).toBeVisible();
  await settled(page);
  await expectPainted(page, theme);
  await fullPageShot(page, shots, `equipment-${view}-${width}-${theme}`);
  expect(await faults(page)).toEqual([]);
  await page.locator('[data-equipment]').filter({ hasText: 'Buffer tank' }).click();
  await expect(page.getByTestId('chosen-equipment')).toContainText('72% full');
  await expect(page.locator('[data-tag]:visible').filter({ hasText: 'Buffer tank' })).toHaveAttribute('aria-pressed', 'true');
  await page.getByRole('application').scrollIntoViewIfNeeded();
  await settled(page);
  await fullPageShot(page, shots, `equipment-tank-${view}-${width}-${theme}`);
  expect(await faults(page)).toEqual([]);
});

for (const lang of ['de', 'es', 'zh-CN']) test(`equipment in ${lang}`, async ({ page }) => {
  await page.setViewportSize({ width: 400, height: 900 });
  await page.goto(`/e2e/page/building-stack.html?equipment&lang=${lang}`);
  await page.locator('[data-equipment="eq-8"]').click();
  await expect(page.getByTestId('chosen-equipment')).toBeVisible();
  await page.locator('[data-shot-option="full"]').click();
  await expect(page.locator('[data-tag="eq-8"]')).toBeVisible();
  await fullPageShot(page, shots, `equipment-${lang}-400`);
  expect(await faults(page)).toEqual([]);
});

test('equipment is chosen on its body, by its name, with the keyboard and in the list, and stays chosen from view to view', async ({ page }) => {
  await open(page, 'equipment', 'full');
  await toFloor(page, 'B1');
  const tank = await onBody(page, 'Buffer tank');
  await page.mouse.click(tank.x, tank.y);
  expect(await chosen(page)).toBe('b/plant/eq-7');
  const pump = await onBody(page, 'Booster pump');
  await page.mouse.click(pump.x, pump.y);
  expect(await chosen(page)).toBe('b/plant/eq-2');
  await expect(page.getByTestId('chosen-equipment')).toContainText('Fault');
  await expect(page.locator('[data-equipment="eq-2"]')).toHaveAttribute('aria-pressed', 'true');
  await show(page, 'plan');
  await expect(page.getByTestId('chosen-equipment')).toContainText('Booster pump');
  await show(page, 'stack');
  await expect(page.locator('[data-tag="eq-2"]')).toHaveAttribute('aria-pressed', 'true');
  await page.locator('[data-tag="eq-2"]').click();
  expect(await chosen(page)).toBe('b//');
  await page.locator('[data-tag="eq-2"]').focus();
  await page.keyboard.press('Enter');
  expect(await chosen(page)).toBe('b/plant/eq-2');
  // One without a device says so, and is chosen from another floor too.
  await toFloor(page, '2');
  await page.locator('[data-equipment]').filter({ hasText: 'Spare tank' }).focus();
  await page.keyboard.press('Space');
  await expect(page.getByTestId('chosen-equipment')).toContainText('No device linked');
  expect(await chosen(page)).toBe('b/plant/eq-9');
  await expect(page.locator('[data-tag="eq-9"]')).toBeVisible();
  await page.getByRole('application').focus();
  await page.keyboard.press('Escape');
  expect(await chosen(page)).toBe('b//');
});

for (const crowd of [false, true]) for (const theme of ['light', 'dark']) for (const width of [1440, 400]) test(`equipment on the flat plan${crowd ? ', close together' : ''}, ${theme}, ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 });
  await open(page, `equipment${crowd ? '=crowd' : ''}&theme=${theme}`, 'plan');
  await toFloor(page, 'B1');
  const name = `equipment-plan${crowd ? '-crowd' : ''}-${width}-${theme}`;
  await page.getByTestId('plan').scrollIntoViewIfNeeded();
  await fullPageShot(page, shots, name);
  expect(await faults(page)).toEqual([]);
  // Nothing that can be read or hit lies on anything else, and what is at fault has its symbol.
  const over = () => page.getByTestId('plan').evaluate((plan) => {
    const boxes = [...plan.querySelectorAll('[data-pin], [data-label], [data-body]:not(:empty)')].map((element) => ({ of: element.getAttribute('data-pin') ?? element.getAttribute('data-label') ?? element.getAttribute('data-body'), box: element.getBoundingClientRect() }));
    return boxes.flatMap(({ of, box: a }, i) => boxes.slice(i + 1).filter(({ box: b }) => a.x + 1 < b.right && b.x + 1 < a.right && a.y + 1 < b.bottom && b.y + 1 < a.bottom).map((other) => `${of} on ${other.of}`));
  });
  expect(await over()).toEqual([]);
  await expect(page.locator('[data-body="eq-2"] [data-equipment-mark="fault"]')).toBeVisible();
  // One that found no room for its kind gets it once it is chosen.
  const last = crowd ? 'eq-15' : 'eq-7';
  await page.locator(`[data-equipment="${last}"]`).click();
  await expect(page.locator(`[data-body="${last}"]`)).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator(`[data-body="${last}"] [data-equipment-mark]`)).toBeVisible();
  expect(await over()).toEqual([]);
  await page.getByTestId('plan').scrollIntoViewIfNeeded();
  await fullPageShot(page, shots, `${name}-chosen`);
});

test('equipment on the flat plan is chosen on its outline, its symbol, with the keyboard and by touch, and stays chosen in 3D', async ({ page }) => {
  await open(page, 'equipment=crowd', 'plan');
  await toFloor(page, 'B1');
  // Valves of 30 cm in a row: the outline decides. The chosen one is large and covers those right beside it.
  const at = async (key: string) => { const box = (await page.locator(`[data-footprint="${key}"] polygon`).first().boundingBox())!; return [box.x + box.width / 2, box.y + box.height / 2] as const; };
  for (const key of ['eq-10', 'eq-13']) {
    await page.mouse.click(...await at(key));
    expect(await chosen(page)).toBe(`b/plant/${key}`);
    await expect(page.locator(`[data-equipment="${key}"]`)).toHaveAttribute('aria-pressed', 'true');
  }
  await page.locator('[data-body="eq-27"]').click();
  expect(await chosen(page)).toBe('b/plant/eq-27');
  await show(page, 'full');
  await expect(page.locator('[data-tag="eq-27"]')).toHaveAttribute('aria-pressed', 'true');
  await page.locator('[data-tag="eq-27"]').click();
  await show(page, 'plan');
  await expect(page.locator('[data-body][aria-pressed="true"]')).toHaveCount(0);
  await page.locator('[data-body="eq-12"]').focus();
  await page.keyboard.press('Enter');
  expect(await chosen(page)).toBe('b/plant/eq-12');
  await expect(page.locator('[data-body="eq-12"]')).toBeFocused();
  // Away from all of it a click still means the room.
  const box = (await page.locator('[data-room="Plant room"]').boundingBox())!;
  await page.mouse.click(box.x + box.width - 20, box.y + box.height - 10);
  expect(await chosen(page)).toBe('b/plant/');
});

test('the list keeps the equipment and the choice when the graphics go', async ({ page }) => {
  await open(page, 'equipment');
  await page.locator('[data-equipment="eq-2"]').click();
  await lose(page);
  await expect(page.getByRole('alert')).toContainText('The 3D view stopped');
  await expect(page.getByTestId('chosen-equipment')).toContainText('Booster pump');
  await expect(page.locator('[data-equipment]')).toHaveCount(10);
  await page.locator('[data-equipment="eq-7"]').click();
  await expect(page.getByTestId('chosen-equipment')).toContainText('72% full');
});

test('equipment whose place is withheld is in the list and nowhere in the picture', async ({ page }) => {
  await open(page, 'withheld');
  await toFloor(page, 'B1');
  const bare = await settled(page);
  await open(page, 'equipment&withheld');
  await toFloor(page, 'B1');
  const { triangles, calls } = await settled(page);
  expect([triangles, calls]).toEqual([bare.triangles, bare.calls]);
  await expect(page.locator('[data-tag]')).toHaveCount(0);
  await expect(page.locator('[data-equipment]')).toHaveCount(10);
  await show(page, 'plan');
  await expect(page.getByTestId('plan')).toBeVisible();
  await expect(page.locator('[data-footprint], [data-body]')).toHaveCount(0);
});

test('nothing is drawn while equipment that runs just stands there', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await open(page, 'equipment', 'full');
  await toFloor(page, 'B1');
  const before = await settled(page);
  await page.evaluate(() => (window as unknown as { readAgain(): void }).readAgain());
  await expectIdle(page, before);
});

for (const width of [1440, 400]) for (const view of ['stack', 'full'] as const) test(`two hundred pieces of equipment, ${view}, ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 });
  await open(page, 'equipment=200', view);
  const { calls, triangles } = await settled(page);
  expect(triangles).toBeGreaterThan(20_000);
  expect(triangles).toBeLessThanOrEqual(150_000);
  expect(calls).toBeLessThanOrEqual(150);
  if (process.env.STACK_MEASURE) console.log(JSON.stringify({ equipment: 200, view, width, calls, triangles, ...await turning(page) }));
});

// ---- Pipes

for (const view of ['plan', 'stack', 'full'] as const) for (const theme of ['light', 'dark']) for (const width of [1440, 390]) test(`pipes, ${view}, ${theme}, ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 });
  await open(page, `equipment&pipes&theme=${theme}`, view);
  await toFloor(page, 'B1');
  if (view !== 'plan') await settled(page);
  await fullPageShot(page, shots, `pipes-${view}-${width}-${theme}`);
  expect(await faults(page)).toEqual([]);
  await page.locator('[data-equipment="pipe-1"]').click();
  await expect(page.getByTestId('chosen-equipment')).toContainText('Flowing in reverse');
  await expect(page.locator(`[data-testid=${view === 'plan' ? 'plan' : 'stack'}] [aria-pressed="true"]`).filter({ has: page.locator('[data-equipment-mark]') })).toBeVisible();
  await page.getByTestId(view === 'plan' ? 'plan' : 'stack').scrollIntoViewIfNeeded();
  if (view !== 'plan') await settled(page);
  await fullPageShot(page, shots, `pipes-chosen-${view}-${width}-${theme}`);
  expect(await faults(page)).toEqual([]);
  if (view !== 'plan') return;
  const over = await page.getByTestId('plan').evaluate((plan) => {
    const boxes = [...plan.querySelectorAll('[data-pin], [data-label], [data-body]:not(:empty)')].map((element) => ({ of: element.getAttribute('data-pin') ?? element.getAttribute('data-label') ?? element.getAttribute('data-body'), box: element.getBoundingClientRect() }));
    return boxes.flatMap(({ of, box: a }, i) => boxes.slice(i + 1).filter(({ box: b }) => a.x + 1 < b.right && b.x + 1 < a.right && a.y + 1 < b.bottom && b.y + 1 < a.bottom).map((other) => `${of} on ${other.of}`));
  });
  expect(over).toEqual([]);
});

for (const lang of ['de', 'es', 'zh-CN']) test(`pipes in ${lang}`, async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await page.goto(`/e2e/page/building-stack.html?equipment&pipes&lang=${lang}`);
  await page.locator('[data-equipment="pipe-1"]').click();
  await expect(page.getByTestId('chosen-equipment')).toBeVisible();
  await fullPageShot(page, shots, `pipes-${lang}-390`);
  expect(await faults(page)).toEqual([]);
});

test('a pipe is chosen on the plan, in 3D, with the keyboard and in the list, and stays chosen when the graphics go', async ({ page }) => {
  await open(page, 'equipment&pipes', 'plan');
  await toFloor(page, 'B1');
  // On the long flat piece of the feed line, away from its sign and its arrows.
  const line = (await page.locator('[data-pipe="pipe-0"] polyline').first().boundingBox())!;
  await page.mouse.click(line.x + line.width * 0.37, line.y + 3);
  expect(await chosen(page)).toBe('b//pipe-0');
  await expect(page.locator('[data-equipment="pipe-0"]')).toHaveAttribute('aria-pressed', 'true');
  await page.locator('[data-body="pipe-4"]').focus();
  await page.keyboard.press('Enter');
  expect(await chosen(page)).toBe('b//pipe-4');
  await show(page, 'full');
  await settled(page);
  const tag = page.locator('[data-tag="pipe-4"]');
  await expect(tag).toHaveAttribute('aria-pressed', 'true');
  // Just under its name is the pipe itself. The first click lets go of it.
  const box = (await tag.boundingBox())!;
  const press = () => page.mouse.click(box.x + box.width / 2, box.y + box.height + 4);
  await press();
  expect(await chosen(page)).toBe('b//');
  await press();
  expect(await chosen(page)).toBe('b//pipe-4');
  await lose(page);
  await expect(page.getByRole('alert')).toContainText('The 3D view stopped');
  await expect(page.locator('[data-equipment^="pipe-"]')).toHaveCount(5);
  await expect(page.getByTestId('chosen-equipment')).toContainText('No flow');
  await expect(page.locator('[data-body="pipe-4"]')).toHaveAttribute('aria-pressed', 'true');
});

test('a pipe whose place is withheld is in the list and nowhere in the picture', async ({ page }) => {
  await open(page, 'withheld');
  await toFloor(page, 'B1');
  const bare = await settled(page);
  await open(page, 'equipment&pipes&withheld');
  await toFloor(page, 'B1');
  const { triangles, calls } = await settled(page);
  expect([triangles, calls]).toEqual([bare.triangles, bare.calls]);
  await expect(page.locator('[data-tag]')).toHaveCount(0);
  await expect(page.locator('[data-equipment="pipe-0"]')).toContainText('3.2 l/s');
  await show(page, 'plan');
  await expect(page.locator('[data-pipe], [data-body]')).toHaveCount(0);
});

test('nothing is drawn while pipes flow', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await open(page, 'equipment&pipes', 'full');
  await toFloor(page, 'B1');
  const before = await settled(page);
  await page.evaluate(() => (window as unknown as { readAgain(): void }).readAgain());
  await expectIdle(page, before);
});

for (const width of [1440, 390]) for (const view of ['plan', 'stack', 'full'] as const) test(`two hundred pieces of equipment and a thousand pieces of pipe, ${view}, ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 });
  await open(page, 'equipment=200&pipes=100', view);
  if (view === 'plan') { await expect(page.locator('[data-pipe]')).toHaveCount(100); return; }
  const { calls, triangles } = await settled(page);
  expect(triangles).toBeGreaterThan(40_000);
  expect(triangles).toBeLessThanOrEqual(150_000);
  expect(calls).toBeLessThanOrEqual(150);
  if (shots) await page.screenshot({ path: `${shots}/pipes-limit-${view}-${width}.png` });
  if (process.env.STACK_MEASURE) console.log(JSON.stringify({ equipment: 200, pieces: 1000, view, width, calls, triangles, ...await turning(page) }));
});

test('without WebGL the flat plan stays and says so', async ({ page }) => {
  await page.addInitScript(() => {
    const { getContext } = HTMLCanvasElement.prototype;
    HTMLCanvasElement.prototype.getContext = function (this: HTMLCanvasElement, kind: string, ...more: unknown[]) {
      return kind.startsWith('webgl') ? null : (getContext as (...args: unknown[]) => unknown).call(this, kind, ...more);
    } as typeof getContext;
  });
  await page.goto('/e2e/page/building-stack.html');
  await show(page, 'full');
  await expect(page.getByRole('alert')).toContainText('cannot be shown here');
  await expect(page.getByTestId('plan')).toBeVisible();
});

test('a withheld place is drawn neither as a marker nor as a dot, and its alarm still shows on the room and the floor', async ({ page }) => {
  await open(page);
  expect((await settled(page)).dots).toBeGreaterThan(5);
  await open(page, 'withheld');
  const { dots, triangles } = await settled(page);
  expect(triangles).toBeGreaterThan(0);
  expect(dots).toBe(0);
  await expect(page.locator('[data-testid=stack] [data-pin]')).toHaveCount(0);
  await expect(page.locator('[data-floor="2"]')).toHaveAccessibleName('Floor 2, 2 devices with an alarm');
  await page.locator('[data-floor="2"]').click();
  await expect(page.getByRole('button', { name: /^Cold store temperature/ }).first()).toContainText('Critical');
});

test('nothing is drawn while nothing changes, also when the plan was read again', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  for (const view of ['stack', 'full'] as const) {
    await open(page, '', view);
    const before = await settled(page);
    await page.evaluate(() => (window as unknown as { readAgain(): void }).readAgain());
    await expectIdle(page, before);
    // It glides to a new choice, and stops there.
    await toFloor(page, '2');
    await expect.poll(async () => (await drawn(page)).frames).toBeGreaterThan(before.frames + 5);
    await settled(page);
  }
});

for (const view of ['stack', 'full'] as const) test(`a new version with one more floor is drawn at once, ${view}`, async ({ page }) => {
  await open(page, '', view);
  await settled(page);
  await page.evaluate(() => (window as unknown as { addFloor(): void }).addFloor());
  await toFloor(page, '3');
  await expect(page.locator('[data-floor="3"]')).toBeVisible();
  await expect(page.locator('[data-floor="g"]')).toBeVisible();
  await settled(page);
  await expectPainted(page);
  // The page itself is still there: an error in the view would have taken it away.
  await expect(page.getByRole('heading', { name: 'Juniper House' })).toBeVisible();
});

test('3D stays open when the window becomes as narrow as a phone and wide again', async ({ page }) => {
  // More pixels than the narrow view draws, so that it has to change how many.
  const browser = await page.context().newCDPSession(page);
  const wide = (width: number) => browser.send('Emulation.setDeviceMetricsOverride', { width, height: 800, deviceScaleFactor: 2, mobile: false });
  await wide(1100);
  await open(page, '', 'full');
  await page.evaluate(() => document.querySelector('[data-testid=stack] canvas')!.addEventListener('webglcontextlost', () => Object.assign(window, { lost: true })));
  for (const width of [700, 1100]) {
    await wide(width);
    await settled(page);
    await page.waitForTimeout(300);
    await expect(page.getByTestId('stack')).toBeVisible();
    await expect(page.getByRole('alert')).toHaveCount(0);
    await expectPainted(page);
    const { across, drawn: pixels } = await page.locator('[data-testid=stack] canvas').evaluate((canvas: HTMLCanvasElement) => ({ across: canvas.clientWidth, drawn: canvas.width }));
    expect(pixels / across).toBeCloseTo(width < 768 ? 1.5 : 2, 1);
  }
  expect(await page.evaluate(() => 'lost' in window)).toBe(false);
});

// Giving a canvas another size empties it, and a scene at rest is drawn only when it is told to.
test('the building stays in the picture in every frame while its size changes', async ({ page }) => {
  await open(page);
  await settled(page);
  const begun = (await painted(page)).frames;
  // A side bar slides, or a window is dragged.
  await page.getByTestId('stack').evaluate(async (element) => {
    for (let i = 0; i < 20; i++) { element.style.width = `${600 - i * 5}px`; await new Promise(requestAnimationFrame); }
    element.style.width = '';
  });
  await expectPainted(page);
  // The page is zoomed: fewer and larger pixels.
  const browser = await page.context().newCDPSession(page);
  for (const zoom of [1.25, 1.5, 1]) {
    await browser.send('Emulation.setDeviceMetricsOverride', { width: Math.round(1280 / zoom), height: Math.round(720 / zoom), deviceScaleFactor: zoom, mobile: false });
    await settled(page);
    await expectPainted(page);
  }
  // The window changes while the page is hidden, then while the building is scrolled away.
  const hide = (hidden: boolean) => page.evaluate((value) => { Object.defineProperty(document, 'hidden', { value, configurable: true }); document.dispatchEvent(new Event('visibilitychange')); }, hidden);
  await hide(true);
  await page.setViewportSize({ width: 1200, height: 600 });
  await page.waitForTimeout(200);
  await hide(false);
  await settled(page);
  await expectPainted(page);
  await page.evaluate(() => { document.body.style.minHeight = '4000px'; scrollTo(0, 3500); });
  await page.waitForTimeout(200);
  await page.setViewportSize({ width: 1300, height: 700 });
  await page.waitForTimeout(200);
  await page.evaluate(() => scrollTo(0, 0));
  await expectPainted(page);
  await page.evaluate(() => document.documentElement.classList.add('dark'));
  await expect.poll(async () => (await painted(page)).light).toBeLessThan(0.5);
  await expectPainted(page, 'dark');
  expect((await painted(page)).frames).toBeGreaterThan(begun + 40);
});

test('the full view takes off the floors above the chosen one and stands the others at their real height', async ({ page }) => {
  await open(page, '', 'full');
  await expect(page.locator('[data-floor="b"]')).toBeVisible();
  await expect(page.locator('[data-floor="1"]')).toBeHidden();
  const { triangles } = await settled(page);
  await toFloor(page, '2');
  expect((await settled(page)).triangles).toBeGreaterThan(triangles);
  await expect(page.locator('[data-pin="cold-1"]')).toBeVisible();
  await expect(page.getByText('The walls are schematic.')).toBeVisible();
  // The basement is twice as high as the ground floor, and looks it here but not in the stack.
  const storeys = async () => {
    await settled(page);
    const [b, g, first] = await Promise.all(['b', 'g', '1'].map(async (key) => (await page.locator(`[data-floor="${key}"]`).boundingBox())!.y));
    return (b - g) / (g - first);
  };
  expect(await storeys()).toBeCloseTo(2, 0);
  await show(page, 'stack');
  await expect(page.locator('[data-floor="b"]')).toBeVisible();
  expect(await storeys()).toBeCloseTo(1, 0);
});

async function openPlant(page: Page) {
  await open(page, `size=limit&equipment=${MAX_EQUIPMENT}&pipes=${MAX_PIPES}`, 'plan');
  // Select in 2D so the first 3D frame already includes the plant on a phone.
  await toFloor(page, '30');
  await expect(page.getByTestId('floors').getByRole('radio')).toHaveCount(60);
  await expect(page.locator('main')).toHaveAttribute('data-rooms', '2000');
  await expect(page.locator('main')).toHaveAttribute('data-devices', '2000');
  const plan = page.getByTestId('plan');
  await expect(plan.locator('[data-footprint]')).toHaveCount(MAX_EQUIPMENT);
  const pipes = plan.locator('[data-pipe]');
  await expect(pipes).toHaveCount(MAX_PIPES);
  // Count pieces on the actual port-to-port paths, once per pipe.
  const segments = await pipes.evaluateAll((runs) => runs.reduce((sum, run) =>
    sum + run.querySelector('polyline')!.points.numberOfItems - 1, 0));
  expect(segments).toBe(MAX_PIECES);
  return segments;
}

function expectPlant(batches: Gl['batches'], segments: number) {
  // The bare tower can fill its budget by itself. Count the two kinds of
  // instanced mesh separately so a missing plant cannot buy more walls.
  const housings = new Set(KINDS.map((kind) => trianglesOf(housingOf(kind))));
  const tube = trianglesOf(partOf('tube'));
  const bodies = batches.filter((b) => housings.has(b.triangles)).reduce((sum, b) => sum + b.instances, 0);
  const tubes = batches.filter((b) => b.triangles === tube).reduce((sum, b) => sum + b.instances, 0);
  expect(bodies, 'equipment housings drawn').toBe(MAX_EQUIPMENT);
  // A dashed segment can take several tubes.
  expect(tubes, 'straight pieces drawn').toBeGreaterThanOrEqual(segments);
  return { bodies, tubes };
}

for (const screen of screens) for (const view of ['stack', 'full'] as const) for (const plant of [false, true]) {
  const { width, height, limits } = screen;
  const title = `a building at the limits${plant ? ' with equipment and pipes' : ''}, ${view}, ${width}x${height}`;
  test(title, async ({ page }) => {
    test.setTimeout(120_000);
    await page.setViewportSize({ width, height });
    let segments = 0;
    if (plant) {
      segments = await openPlant(page);
      await show(page, view);
    } else {
      // Keep the original case, including a change of floor in the open view.
      await open(page, 'size=limit', view);
      await toFloor(page, '30');
    }
    await expect(page.locator('[data-floor="f30"]')).toBeVisible({ timeout: 20_000 });
    const stack = page.getByTestId('stack');
    await expect(stack.locator('[data-floor]')).toHaveCount(60);
    const { calls, triangles, batches, dots, mostCalls, mostTriangles } = await settled(page);
    const equipment = plant ? expectPlant(batches, segments) : undefined;
    expect(triangles).toBeGreaterThan(0);
    expect(calls).toBeGreaterThan(0);
    // Cap the busiest frame from opening through rest. Raising the renderer's
    // own allowance must not raise the published ceiling with it.
    expect(mostTriangles).toBeLessThanOrEqual(Math.min(limits.triangles, screen.triangles));
    expect(mostCalls).toBeLessThanOrEqual(screen.calls);
    const pins = await stack.locator('[data-pin]').count();
    expect(pins).toBeGreaterThan(0);
    expect(pins).toBeLessThanOrEqual(limits.pins);
    if (view === 'stack' && limits.everywhere) expect(pins + dots).toBe(2000);
    if (!process.env.STACK_MEASURE) await expectPainted(page);
    // Not the whole page: the list of 2,000 devices is longer than a picture can be.
    if (shots) await page.screenshot({ path: `${shots}/limit-${view}-${width}${plant ? '-plant' : ''}.png` });
    if (!process.env.STACK_MEASURE) return;
    console.log(JSON.stringify({ view, width, height, calls, triangles, mostCalls, mostTriangles, equipment, pins, dots, ...await turning(page) }));
  });
}
