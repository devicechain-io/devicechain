// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/// <reference types="node" />

// The console layout gate: dashboard-editor controls must be fully on screen and must not sit
// on top of what they edit, at the widths the console runs at and in every shipped locale
// (Spanish and German labels run longer than English ones).
//
//   Version history  every Make live and Roll back button lies wholly inside every box that
//                    clips it (the drawer, the table's rounded frame) and inside the viewport,
//                    and shows its whole label; the live badge sits on one line, never broken
//                    inside its word as the address beside it may be.
//   Canvas toolbar   the selected widget's toolbar (Grid, Relative, Duplicate, Copy, Delete)
//                    lies wholly OUTSIDE the widget it edits (so it can never cover its title
//                    or its content), and inside what the canvas can show: not cut off above
//                    or to the left, where a scroll area cannot scroll, and not past its right
//                    edge, where it would need a sideways scroll.
//   Page header      filters, actions and titles stay readable at 1024 px on both affected routes.
//   Decoder tab      the device-profile Decoder tab draws without the page scrolling sideways, and
//                    every control of its first section lies inside the viewport, at phone, tablet
//                    and desktop widths in English and Spanish.
//
// Each run also saves a screenshot of every case under test-results/layout/ as an ADVISORY
// artifact for a reviewer; nothing compares it with a baseline.

import { expect, test, type Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { prepareReview, reviewPath } from './review-fixtures';

const LANGS = ['en', 'es', 'de'] as const;

// The live badge's label in each locale, read from the shipped catalogue so the gate follows a
// rewording. Spanish's ("Activa") is the longer one, and the one that broke.
const liveLabel = (lang: (typeof LANGS)[number]): string =>
  JSON.parse(readFileSync(new URL(`../src/i18n/locales/${lang}/dashboards.json`, import.meta.url), 'utf8')).versionLive;

interface Box {
  x: number;
  y: number;
  w: number;
  h: number;
}

// Runs IN the page (page.evaluate serialises it): every way `el` is cut off. An ancestor that
// clips (overflow hidden or clip) must contain it; a scroll container must contain it except
// below, which is how a canvas grows; the viewport must contain it sideways.
function clippingOf(el: Element): string[] {
  const r = el.getBoundingClientRect();
  const out: string[] = [];
  const slack = 0.5;
  const name = (a: Element) => a.tagName.toLowerCase() + (a.getAttribute('data-testid') ? `[${a.getAttribute('data-testid')}]` : '');
  for (let a = el.parentElement; a; a = a.parentElement) {
    const cs = getComputedStyle(a);
    const clipX = cs.overflowX !== 'visible';
    const clipY = cs.overflowY !== 'visible';
    if (!clipX && !clipY) {
      if (cs.position === 'fixed') break;
      continue;
    }
    const b = a.getBoundingClientRect();
    const scrollsY = cs.overflowY === 'auto' || cs.overflowY === 'scroll';
    // A scroll container's visible box starts where its content starts once scrolled home.
    const left = b.left + a.clientLeft - a.scrollLeft;
    const top = b.top + a.clientTop - a.scrollTop;
    const right = b.left + a.clientLeft + a.clientWidth;
    const bottom = top + (scrollsY ? a.scrollHeight : a.clientHeight);
    if (clipX && r.left < left - slack) out.push(`cut off at the left by ${name(a)} (${(left - r.left).toFixed(1)} px)`);
    if (clipX && r.right > right + slack) out.push(`cut off at the right by ${name(a)} (${(r.right - right).toFixed(1)} px)`);
    if (clipY && r.top < top - slack) out.push(`cut off at the top by ${name(a)} (${(top - r.top).toFixed(1)} px)`);
    if (clipY && r.bottom > bottom + slack) out.push(`cut off at the bottom by ${name(a)} (${(r.bottom - bottom).toFixed(1)} px)`);
    // A fixed box (the drawer, the canvas host) is laid out against the viewport, so nothing
    // above it clips what is inside it.
    if (cs.position === 'fixed') break;
  }
  if (r.left < -slack || r.right > window.innerWidth + slack) out.push('outside the viewport sideways');
  const own = el as HTMLElement;
  if (own.scrollWidth > own.clientWidth + 1) out.push(`its label is truncated (${own.scrollWidth} > ${own.clientWidth})`);
  return out;
}

const boxOf = (r: DOMRect | { x: number; y: number; width: number; height: number }): Box => ({
  x: r.x,
  y: r.y,
  w: r.width,
  h: r.height,
});

const intersects = (a: Box, b: Box) => a.x < b.x + b.w - 0.5 && b.x < a.x + a.w - 0.5 && a.y < b.y + b.h - 0.5 && b.y < a.y + a.h - 0.5;

async function open(page: Page, query: string, width: number, height: number) {
  await page.setViewportSize({ width, height });
  await page.goto(`/e2e/page/layout.html?${query}`);
  await page.waitForFunction(() => document.documentElement.dataset.gate !== undefined);
  const state = await page.evaluate(() => ({ ...document.documentElement.dataset }));
  expect(state.gate, `the layout page could not draw ${query}: ${state.gateError}`).toBe('ready');
  await page.evaluate(() => document.fonts.ready.then(() => undefined));
}

async function shot(page: Page, name: string, polish = false) {
  // The headless browser now and then never answers one capture of a page that is already drawn.
  // Ask once more, then go on without it: the picture is for a reviewer, the measurements decide,
  // and a page that hangs itself stops those too.
  const picture = { path: path.join(test.info().project.outputDir, 'layout', `${name}.png`), timeout: 10_000 };
  for (const attempt of ['first', 'second']) {
    try {
      await page.screenshot(picture);
      break;
    } catch (err) {
      if ((err as Error).name !== 'TimeoutError') throw err;
      console.warn(`${name}: the ${attempt} capture did not finish`);
    }
  }
  const evidence = process.env.CONSOLE_POLISH_SHOTS;
  if (evidence && polish) await page.screenshot({ path: path.join(evidence, `${name}.png`) });
}

// Nothing the page needs is off its own origin.
test.beforeEach(async ({ page, baseURL }) => {
  const origin = new URL(baseURL!).origin;
  await page.route(
    (url) => url.origin !== origin && url.protocol !== 'data:' && url.protocol !== 'blob:',
    (route) => route.abort(),
  );
});

// Phones and a small tablet (the drawer is the full width; 560 puts the history right at the
// width where it turns from lines back into a table), just past the drawer's max width, desktop.
const VERSION_WIDTHS = [320, 390, 560, 600, 700, 1440] as const;

for (const lang of LANGS) {
  // Labelled (the widest rows) and unlabelled (the narrowest first column, where the live badge
  // is the widest thing in it, so a table short of room squeezes it hardest).
  for (const labels of ['some', 'none'] as const) {
  for (const width of VERSION_WIDTHS) {
    test(`version history actions are whole at ${width} px (${lang}, labels: ${labels})`, async ({ page }) => {
      await open(page, `surface=versions&lang=${lang}&labels=${labels}`, width, 900);
      const rows = page.getByRole('dialog').locator('tbody tr');
      await expect(rows).toHaveCount(4);
      const buttons = rows.getByRole('button');
      // Three rows offer both actions, the live one only Roll back: the gate measured the
      // pairs it exists for, not an empty table.
      await expect(buttons).toHaveCount(7);
      const findings: string[] = [];
      for (const b of await buttons.all()) {
        const label = (await b.textContent())?.trim();
        for (const f of await b.evaluate(clippingOf)) findings.push(`${label}: ${f}`);
      }
      // On a phone the history is lines, not a table, so a row's actions get the drawer's whole
      // width and sit side by side under it: squeezed into a fourth column they would stack, one above
      // the other.
      if (width < 560) {
        for (const row of await rows.all()) {
          const tops = await row.getByRole('button').evaluateAll((bs) => bs.map((b) => b.getBoundingClientRect().top));
          if (tops.some((t) => Math.abs(t - tops[0]) > 1)) findings.push(`a row's actions are not on one line: tops ${tops.join(', ')}`);
        }
      }
      // The cells holding an address or a label may break anywhere, so that a long one cannot
      // hold the row wider than the drawer; a short label must never break inside its word.
      // The live badge once rendered as "Activ" over "a". Each line its text occupies is one
      // client rect of that text, so a whole badge has exactly one.
      const live = liveLabel(lang);
      const badge = rows.getByText(live, { exact: true });
      await expect(badge).toHaveCount(1);
      const lines = await badge.evaluate((el) => {
        const tops = new Set<number>();
        for (const node of Array.from(el.childNodes)) {
          if (node.nodeType !== Node.TEXT_NODE || !node.textContent?.trim()) continue;
          const range = document.createRange();
          range.selectNodeContents(node);
          for (const r of Array.from(range.getClientRects())) if (r.width > 0) tops.add(Math.round(r.top));
        }
        return tops.size;
      });
      if (lines !== 1) findings.push(`the live badge "${live}" is laid out on ${lines} lines`);
      // The drawer scrolls inside itself; bring the history into the picture.
      await buttons.last().scrollIntoViewIfNeeded();
      await shot(page, `versions-${width}-${lang}-labels-${labels}`);
      expect(findings).toEqual([]);
    });
  }
  }
}

// A small phone (where the toolbar wraps to two lines), a phone, a laptop with the config
// panel open beside the canvas, a desktop.
const CANVAS_WIDTHS = [320, 390, 960, 1440] as const;
const WIDGETS = ['top-left', 'top-right', 'below', 'narrow'] as const;

for (const lang of LANGS) {
  for (const width of CANVAS_WIDTHS) {
    for (const id of WIDGETS) {
      test(`the toolbar on ${id} clears the widget at ${width} px (${lang})`, async ({ page }) => {
        await open(page, `surface=canvas&selected=${id}&lang=${lang}`, width, 800);
        const widget = page.getByTestId(`canvas-widget-${id}`);
        await expect(widget).toHaveAttribute('data-selected', 'true');
        const toolbar = page.getByTestId('widget-toolbar');
        const buttons = toolbar.getByRole('button');
        // Grid, Relative, Duplicate, Copy, Delete.
        await expect(buttons).toHaveCount(5);
        await expect(page.getByTestId('placement-grid')).toBeVisible();
        const wbox = boxOf((await widget.boundingBox())!);
        // The resize handles straddle the widget's edges, so they reach past its box: a toolbar
        // that clears the box can still sit on a handle.
        const handles = await Promise.all(
          (await widget.locator('[data-testid^="handle-"]').all()).map(async (h) => ({
            name: await h.getAttribute('data-testid'),
            box: boxOf((await h.boundingBox())!),
          })),
        );
        expect(handles.length, 'a selected grid widget shows its resize handles').toBeGreaterThan(0);
        const findings: string[] = [];
        let lowest = -Infinity;
        for (const b of await buttons.all()) {
          const label = (await b.textContent())?.trim();
          const bbox = boxOf((await b.boundingBox())!);
          lowest = Math.max(lowest, bbox.y + bbox.h);
          if (intersects(bbox, wbox)) findings.push(`${label}: covers the widget it edits ${JSON.stringify(wbox)}`);
          for (const h of handles) if (intersects(bbox, h.box)) findings.push(`${label}: covers the ${h.name} resize handle`);
          for (const f of await b.evaluate(clippingOf)) findings.push(`${label}: ${f}`);
        }
        // Above is where the toolbar belongs whenever it fits there: always for a widget with a
        // row above it, and for a first-row widget wherever the toolbar is one line (the editor
        // keeps a line's room above the first row). Below is only for a first row whose toolbar
        // has wrapped, on a phone.
        if (!id.startsWith('top-') || width >= 960) {
          if (lowest > wbox.y + 0.5) findings.push(`the toolbar is not above the widget (its bottom ${lowest} > the widget's top ${wbox.y})`);
        }
        await shot(page, `canvas-${id}-${width}-${lang}`);
        expect(findings).toEqual([]);
      });
    }
  }
}

// While a widget picks its host, a banner sticks to the top of the canvas saying so. Scrolled,
// the selected widget's toolbar passes under it, and the banner must stay on top: it is the
// one thing telling the author what the next click does.
test('the pick-a-host banner stays over the toolbar when the canvas scrolls', async ({ page }) => {
  await open(page, 'surface=canvas&selected=below&lang=en', 390, 160);
  await page.getByTestId('placement-relative').click();
  const banner = page.getByTestId('pick-host-hint');
  await expect(banner).toBeVisible();
  const covered = await page.evaluate(() => {
    const hint = document.querySelector('[data-testid="pick-host-hint"]')!;
    const scroller = hint.parentElement!;
    const toolbar = document.querySelector('[data-testid="widget-toolbar"]')!;
    // Scroll until the toolbar's middle sits on the banner's middle.
    const h = hint.getBoundingClientRect();
    const t = toolbar.getBoundingClientRect();
    scroller.scrollTop += t.top + t.height / 2 - (h.top + h.height / 2);
    const h2 = hint.getBoundingClientRect();
    const t2 = toolbar.getBoundingClientRect();
    if (Math.abs(t2.top + t2.height / 2 - (h2.top + h2.height / 2)) > 2) return `could not scroll the toolbar under the banner (${t2.top} vs ${h2.top})`;
    const hit = document.elementFromPoint(t2.left + t2.width / 2, h2.top + h2.height / 2);
    return hit && hint.contains(hit) ? null : `the toolbar is drawn over the banner (hit ${hit?.outerHTML.slice(0, 80)})`;
  });
  await shot(page, 'canvas-pick-host-banner');
  expect(covered).toBeNull();
});

test('a menu of the page opens over the bars of the canvas', async ({ page }) => {
  await open(page, 'surface=canvas&menu=1&lang=en', 1280, 700);
  await page.getByTestId('add-widget').getByRole('button').click();
  const menu = page.getByRole('menu').or(page.getByRole('dialog')).first();
  await expect(menu).toBeVisible();
  await expect(page.locator('label.sticky')).toBeInViewport();
  const covered = await menu.evaluate((el) => {
    const m = el.getBoundingClientRect();
    const sticky = document.querySelector<HTMLElement>('label.sticky')!;
    // An open menu takes the pointer from the rest of the page, and elementFromPoint skips what has none.
    sticky.style.pointerEvents = 'auto';
    const bar = sticky.getBoundingClientRect();
    const x = Math.max(m.left, bar.left) + 20;
    const y = Math.max(m.top, bar.top) + 4;
    if (y > Math.min(m.bottom, bar.bottom)) return `the menu does not reach the bar (${m.top} and ${bar.bottom})`;
    return el.contains(document.elementFromPoint(x, y)) ? null : 'the bar is drawn over the menu';
  });
  await shot(page, 'canvas-add-widget-menu');
  expect(covered).toBeNull();
});

for (const lang of [...LANGS, 'zh-CN']) {
  test(`navigation, languages and form rows fit their narrow places (${lang})`, async ({ page }) => {
    await open(page, `surface=chrome&lang=${lang}`, 1280, 1800);
    const wrapped = await page.getByTestId('nav').locator('a').evaluateAll((links) => links.flatMap((a) => {
      const label = a.querySelector('span')!;
      const lines = label.getBoundingClientRect().height / parseFloat(getComputedStyle(label).lineHeight);
      const badge = a.querySelector('div');
      // Only the label of an entry with a badge may be cut short, never the badge.
      const cut = badge ? a.scrollWidth - a.clientWidth : label.scrollWidth - label.clientWidth;
      const tall = badge ? badge.getBoundingClientRect().height : 0;
      return lines > 1.5 || cut > 1 || tall > 24 ? [`${label.textContent}: ${lines.toFixed(1)} lines, ${cut} px cut off, badge ${tall} px high`] : [];
    }));
    await shot(page, `chrome-${lang}`);
    expect(wrapped).toEqual([]);

    const languages = page.getByTestId('languages').getByRole('radio');
    await expect(languages).toHaveCount(4);
    for (const language of await languages.all()) {
      expect(await language.evaluate(clippingOf)).toEqual([]);
      expect(await language.locator('span').last().evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    }

    const type = (await page.locator('#row-type').boundingBox())!;
    const id = (await page.locator('#row-id').boundingBox())!;
    expect(type.x + type.width).toBeLessThanOrEqual(id.x);
  });
}

// A pinned device type the catalogue no longer holds is named in full ("unknown type <token>"):
// in a narrow list row the picker wraps it rather than cutting it off with an ellipsis.
for (const width of [320, 390, 960] as const) {
  test(`an unknown device type in the settings list is readable at ${width} px`, async ({ page }) => {
    await open(page, 'surface=settings&lang=en', width, 1100);
    const cell = page.getByTestId('list-cell-deviceTypes-1-token');
    const label = cell.locator('[data-shot="combobox"] > span').first();
    await expect(label).toContainText('unknown type retired-boiler-controller-v2-legacy');
    const findings = await label.evaluate((el) => {
      const own = el as HTMLElement;
      const out: string[] = [];
      if (own.scrollWidth > own.clientWidth + 1) out.push(`its label is truncated (${own.scrollWidth} > ${own.clientWidth})`);
      if (own.getBoundingClientRect().right > window.innerWidth) out.push('outside the viewport sideways');
      return out;
    });
    await shot(page, `settings-unknown-type-${width}`);
    expect(findings).toEqual([]);
    // The resolved row beside it keeps its single line.
    await expect(page.getByTestId('list-cell-deviceTypes-0-token')).toContainText('Thermostat');
  });
}

// The Decoder tab is a dense form (a row is a grid of labelled fields). On a phone it must wrap
// rather than push the page sideways, and Spanish labels run longer than English ones.
for (const lang of LANGS) {
  for (const width of [320, 390, 768, 1280] as const) {
    test(`the decoder tab fits at ${width} px (${lang})`, async ({ page }) => {
      await open(page, `surface=decoder&lang=${lang}`, width, 1400);
      const section = page.getByRole('region', { name: /1/ }).first();
      await expect(section.getByTestId('cel-preview').first()).toContainText('double(i16be(frame, 1)) / 10.0 - 40.0');
      // The draft was changed from the active version, and the tab says so.
      await expect(page.locator('[data-status="differs"]')).toBeVisible();
      // The health strip and the kept failures are drawn too, with a long device token in the list.
      await expect(page.getByTestId('decoder-health')).toBeVisible();
      await expect(page.getByTestId('decoder-failures')).toBeVisible();
      const findings = await page.evaluate(() => {
        const out: string[] = [];
        const doc = document.documentElement;
        if (doc.scrollWidth > window.innerWidth + 1) out.push(`the page scrolls sideways (${doc.scrollWidth} > ${window.innerWidth})`);
        for (const el of Array.from(document.querySelectorAll('[data-testid="decoder-host"] input, [data-testid="decoder-host"] textarea, [data-testid="decoder-host"] button'))) {
          const r = el.getBoundingClientRect();
          if (r.width === 0 && r.height === 0) continue;
          if (r.left < -0.5 || r.right > window.innerWidth + 0.5) {
            out.push(`${el.tagName.toLowerCase()} ${(el.getAttribute('aria-label') || el.textContent || el.id).trim().slice(0, 30)} is outside the viewport sideways`);
          }
        }
        return out;
      });
      await shot(page, `decoder-${lang}-${width}`);
      expect(findings).toEqual([]);
    });
  }
}

test('a read-only caller sees the decoder with nothing to edit', async ({ page }) => {
  await open(page, 'surface=decoder&lang=en&readonly=1', 1280, 1400);
  await expect(page.getByRole('button', { name: 'Save decoder' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Add field' })).toBeDisabled();
  await shot(page, 'decoder-readonly');
});

// When there is room, a header with filters stays on one line and a filter with no explicit width
// does not stretch across the row (the history filter once did, leaving Export below).
for (const width of [1440] as const) {
  test(`a header with filters stays one row at ${width} px`, async ({ page }) => {
    await open(page, 'surface=header&lang=en', width, 800);
    const findings = await page.evaluate(() => {
      const bar = document.querySelector('h1')!.closest('div.border-b') as HTMLElement;
      const controls = [...bar.querySelectorAll<HTMLElement>('button')]
        .map((el) => el.getBoundingClientRect()).filter((r) => r.width && r.height);
      const out: string[] = [];
      const tops = new Set(controls.map((r) => Math.round((r.top + r.height / 2) / 12)));
      if (tops.size !== 1) out.push(`the controls sit on ${tops.size} rows`);
      if (Math.round(bar.getBoundingClientRect().height) !== 112) out.push(`the header is ${bar.getBoundingClientRect().height} px tall, not 112`);
      const widest = Math.max(...controls.map((r) => r.width));
      if (widest > 300) out.push(`a control is ${Math.round(widest)} px wide`);
      return out;
    });
    await shot(page, `header-filters-${width}`);
    expect(findings).toEqual([]);
  });
}

for (const [route, slug] of [['/alarms', 'alarms'], ['/dashboards/:token', 'dashboard-detail']] as const) {
  for (const [lang, theme] of [['en', 'light'], ['en', 'dark'], ['es', 'light'], ['de', 'light'], ['zh-CN', 'light']] as const) {
    test(`${slug} header stays reachable at 1024 px (${lang}, ${theme})`, async ({ page, baseURL }) => {
      await page.setViewportSize({ width: 1024, height: 900 });
      const session = await prepareReview(page, route, 'populated', lang, theme, baseURL!);
      await page.goto(reviewPath(route, 'populated'));
      const heading = page.locator('main h1').first();
      const header = heading.locator('xpath=ancestor::div[contains(@class, "border-b")][1]');
      // The four filters stand under the header, above the list.
      const filters = page.locator('main [data-shot="combobox"]');
      // This wait covers the whole first load. The default of five seconds is too short for the
      // dashboard editor on a slow CI runner, and running out says nothing about the layout.
      const firstLoad = { timeout: 20_000 };
      if (slug === 'alarms') await expect(filters).toHaveCount(4, firstLoad);
      else await expect(header.locator('[data-shot="dashboard-edit"]')).toBeVisible(firstLoad);
      await expect.poll(session.quiet).toBe(true);
      await page.evaluate(() => document.fonts.ready);
      await shot(page, `${slug}-1024-${lang}-${theme}`, true);
      const controls = header.locator('h1, button:visible, a[href]:visible, [role="combobox"]:visible').or(filters);
      await expect(controls).toHaveCount(slug === 'alarms' ? 7 : 18);
      for (const control of await controls.all()) {
        expect.soft(await control.evaluate(clippingOf), await control.textContent() ?? '').toEqual([]);
      }
      expect(session.errors).toEqual([]);
    });
  }
}

for (const theme of ['light', 'dark'] as const) {
  test(`whole-board broadcast fits a 1920×1080 wall (${theme})`, async ({ page }) => {
    await open(page, `surface=broadcast&theme=${theme}`, 1920, 1080);
    const frame = page.locator('.broadcast-frame[data-on-air]');
    await expect(frame).toHaveAttribute('data-fitted', '');
    await expect(page.locator('.broadcast')).toHaveAttribute('data-effects', 'calm');
    await shot(page, `broadcast-1920-${theme}`, true);
    const measure = () => frame.evaluate((el) => {
      const board = el.querySelector<HTMLElement>('.broadcast-board')!;
      const footer = document.querySelector('.broadcast-footer')!.getBoundingClientRect();
      const title = document.querySelector('.broadcast-summary h1')!;
      const range = document.createRange();
      range.selectNodeContents(title);
      return {
        scale: board.getBoundingClientRect().height / board.offsetHeight,
        boardBottom: board.getBoundingClientRect().bottom,
        footerTop: footer.top,
        titleFits: [...range.getClientRects()].every((r) =>
          r.top >= footer.top && r.bottom <= footer.bottom && r.left >= 0 && r.right <= innerWidth),
      };
    });
    const normal = await measure();
    if (process.env.CONSOLE_POLISH_SHOTS) console.log(`Broadcast scale (${theme}) ${normal.scale.toFixed(4)}`);
    expect.soft(normal.scale).toBeGreaterThanOrEqual(0.8);
    expect(normal.boardBottom).toBeLessThanOrEqual(normal.footerTop + 1);
    expect(normal.titleFits).toBe(true);
    await open(page, `surface=broadcast&theme=${theme}&longTitle`, 1920, 1080);
    await expect(frame).toHaveAttribute('data-fitted', '');
    const long = await measure();
    expect(long.boardBottom).toBeLessThanOrEqual(long.footerTop + 1);
    expect(long.titleFits).toBe(true);
  });

  test(`label clipping is called out only for the selected editor widget (${theme})`, async ({ page }) => {
    await open(page, `surface=label&theme=${theme}`, 1024, 800);
    const widget = page.getByTestId('canvas-widget-shift-label');
    const warning = widget.getByTestId('label-text-overflow');
    await expect(widget).toHaveAttribute('data-selected', 'true');
    await shot(page, `label-1024-${theme}`, true);
    await expect(warning).toContainText('Make the widget taller');
    await page.getByTestId('canvas-widget-top-right').click();
    await expect(warning).toHaveCount(0);
    await widget.click();
    await expect(warning).toBeVisible();
    await widget.press('Shift+ArrowDown');
    await expect(warning).toHaveCount(0);
    await open(page, `surface=label-viewer&theme=${theme}`, 1024, 800);
    await expect(page.locator('[data-widget="shift-label"]')).toBeVisible();
    await expect(page.getByTestId('label-text-overflow')).toHaveCount(0);
  });
}
