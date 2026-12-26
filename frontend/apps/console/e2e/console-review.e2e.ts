// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, test, type Page } from '@playwright/test';
import { createRequire } from 'node:module';
import { mkdir, writeFile } from 'node:fs/promises';
import path from 'node:path';
import { navigateReview, prepareReview, publicRoutes, reviewPath, reviewRoutes, type ReviewState } from './review-fixtures';
import type { AxeResults, RunOnly } from 'axe-core';

const axePath = createRequire(import.meta.url).resolve('axe-core/axe.min.js');
const axeRules: RunOnly = {
  type: 'rule', values: ['color-contrast', 'label', 'button-name', 'link-name', 'select-name',
    'aria-input-field-name', 'aria-toggle-field-name', 'aria-command-name', 'label-title-only'],
};

async function measure(page: Page) {
  const dom = await page.evaluate(() => {
    const fonts: Record<string, number> = {};
    const spacing: Record<string, number> = {};
    const targets: { element: string; width: number; height: number; region: string }[] = [];
    const textOverflow: { element: string; text: string; reason: string }[] = [];
    const horizontalScroll: { element: string; visible: number; content: number }[] = [];
    const tables: { element: string; firstColumnReachable: boolean; actionsReachable: boolean }[] = [];
    const selector = 'button,a[href],input:not([type="hidden"]),select,textarea,summary,[role="button"],[role="tab"],[role="checkbox"],[role="combobox"],[role="switch"]';
    const count = (tally: Record<string, number>, key: string) => { tally[key] = (tally[key] ?? 0) + 1; };
    const describe = (element: HTMLElement) => {
      const marker = element.getAttribute('data-testid') ?? element.getAttribute('data-shot') ?? element.id;
      const name = element.getAttribute('aria-label') ?? element.title ?? element.textContent?.trim();
      return `${element.localName}${marker ? `[${marker}]` : ''}${name ? ` ${name.replace(/\s+/g, ' ').slice(0, 90)}` : ''}`;
    };
    const styles = new Map<Element, CSSStyleDeclaration>();
    const styleOf = (element: HTMLElement) => {
      if (!styles.has(element)) styles.set(element, getComputedStyle(element));
      return styles.get(element)!;
    };
    for (const element of document.querySelectorAll<HTMLElement>('body *')) {
      if (!(element instanceof HTMLElement)) continue;
      const rect = element.getBoundingClientRect();
      const style = styleOf(element);
      if (!rect.width || !rect.height || style.visibility === 'hidden' || element.closest('[inert]')) continue;
      const region = element.closest('[data-shot="page"],main,[role="dialog"]') ? 'page' : 'shell';
      const directText = [...element.childNodes].filter((node) => node.nodeType === Node.TEXT_NODE && node.textContent?.trim());
      if (directText.length && !(rect.width <= 1 && rect.height <= 1)) {
        count(fonts, style.fontSize);
        const reasons = new Set<string>();
        for (const node of directText) {
          const range = document.createRange();
          range.selectNodeContents(node);
          for (const line of range.getClientRects()) {
            for (let box: HTMLElement | null = element; box && box !== document.body; box = box.parentElement) {
              const css = styleOf(box);
              const bounds = box.getBoundingClientRect();
              const left = bounds.left + box.clientLeft;
              const top = bounds.top + box.clientTop;
              if (/hidden|clip/.test(css.overflowX) && (line.right > left + box.clientWidth + 2 || line.left < left - 2)) reasons.add(`clipped horizontally by ${box.localName}`);
              if (/hidden|clip/.test(css.overflowY) && (line.bottom > top + box.clientHeight + 2 || line.top < top - 2)) reasons.add(`clipped vertically by ${box.localName}`);
              if (css.position === 'fixed') break;
            }
            if ((line.right > innerWidth + 2 || line.left < -2) && !element.closest('[class*="overflow-x-auto"]')) reasons.add('outside viewport');
          }
        }
        if (reasons.size) textOverflow.push({ element: describe(element), text: directText.map((node) => node.textContent?.trim()).join(' ').slice(0, 160), reason: [...reasons].join(', ') });
      }
      for (const property of ['paddingTop', 'paddingRight', 'paddingBottom', 'paddingLeft', 'marginTop', 'marginRight', 'marginBottom', 'marginLeft', 'rowGap', 'columnGap'] as const) {
        if (style[property] !== 'normal' && style[property] !== '0px') count(spacing, `${property} ${style[property]}`);
      }
      if (/auto|scroll/.test(style.overflowX) && element.scrollWidth > element.clientWidth + 2) {
        horizontalScroll.push({ element: describe(element), visible: element.clientWidth, content: element.scrollWidth });
      }
      if (element instanceof HTMLTableElement) {
        const first = element.querySelector('tbody tr > :first-child, thead tr > :first-child');
        const actions = [...element.querySelectorAll('tbody tr > :last-child :is(button,a[href])')];
        const frame = element.parentElement?.closest<HTMLElement>('[class*="overflow-x-auto"]');
        const bounds = frame?.getBoundingClientRect();
        const left = Math.max(0, bounds?.left ?? 0);
        const right = Math.min(innerWidth, bounds?.right ?? innerWidth);
        const reach = (control: Element) => {
          const target = control.getBoundingClientRect();
          const travel = frame ? frame.scrollWidth - frame.clientWidth : 0;
          return target.left >= left - 2 && target.right - travel <= right + 2 && target.width <= right - left + 2;
        };
        tables.push({ element: describe(element), firstColumnReachable: !first || reach(first), actionsReachable: actions.every(reach) });
      }
      if (element.matches(selector) && !element.matches(':disabled,[aria-disabled="true"]') &&
          !element.closest('[aria-hidden="true"]') && (rect.width < 40 || rect.height < 40)) {
        targets.push({ element: describe(element), width: Math.round(rect.width * 10) / 10,
          height: Math.round(rect.height * 10) / 10, region });
      }
    }
    const content = document.querySelector('[data-shot="page"]') ?? document.querySelector('main') ?? document.body;
    return {
      width: innerWidth, documentWidth: document.documentElement.scrollWidth, dark: document.documentElement.classList.contains('dark'),
      language: document.documentElement.lang, title: document.querySelector('h1')?.textContent?.trim() ?? null,
      visibleContent: (content as HTMLElement).innerText.slice(0, 1600),
      states: [...content.querySelectorAll('[data-shot="empty"],[data-shot="error"],[data-shot="loading"]')]
        .map((element) => ({ state: element.getAttribute('data-shot'), text: element.textContent })),
      fonts, spacing, horizontalScroll, textOverflow, targets, tables,
      dialogs: [...document.querySelectorAll<HTMLElement>('[role="dialog"],[role="alertdialog"]')].map((dialog) => {
        const { top, bottom, height } = dialog.getBoundingClientRect();
        return { height, top, bottom, viewportHeight: innerHeight, scrollHeight: dialog.scrollHeight,
          overflowY: getComputedStyle(dialog).overflowY };
      }),
    };
  });
  if (!(await page.evaluate(() => 'axe' in window))) await page.addScriptTag({ path: axePath });
  const axe = await page.evaluate(async (runOnly) => {
    const api = (window as unknown as { axe: { run: (options: { runOnly: RunOnly }) => Promise<AxeResults> } }).axe;
    const report = await api.run({ runOnly });
    const detail = (results: AxeResults['violations']) => results.map(({ id, impact, nodes }) => ({
      id, impact, nodes: nodes.map(({ target, failureSummary, any }) => ({ target, failureSummary,
        checks: any.map(({ id, data }) => ({ id, data })) })),
    }));
    return { violations: detail(report.violations), incomplete: detail(report.incomplete) };
  }, axeRules);
  return { ...dom, axe };
}

const states: ReviewState[] = ['populated', 'empty', 'refused'];
const widths = [1440, 390];
const languages = ['en', 'de', 'zh-CN'];
const themes = ['light', 'dark'];
const comparison = new Set([
  '/', '/devices', '/devices/:token', '/dashboards', '/approvals', '/alarms', '/events',
  '/members', '/roles', '/assets', '/admin/tenants', '/admin/tiers', '/admin/identities', '/admin/roles',
]);

const mode = process.env.CONSOLE_REVIEW;
// A tall window shows a whole page in one picture; pages scroll inside the shell, so fullPage would not.
const tall = Number(process.env.CONSOLE_REVIEW_HEIGHT) || null;

async function capture(page: Page, session: Awaited<ReturnType<typeof prepareReview>>, route: string,
  state: ReviewState, width: number, theme: string, language: string, navigateInApp = false,
  surface?: { name: string; trigger: string }) {
  session.begin(route);
  const requested = reviewPath(route, state);
  await navigateReview(page, requested, navigateInApp);
  await expect.poll(session.quiet, { intervals: [75, 150, 250] }).toBe(true);
  await page.waitForFunction(() => {
    const content = document.querySelector('[data-shot="page"]') ?? document.getElementById('root');
    return content?.textContent?.trim() && !content.querySelector('[data-shot="loading"]');
  }, undefined, { timeout: 8_000 }).catch(() => session.errors.push('The route did not leave its loading state.'));
  if (route === '/login' && state !== 'empty') {
    await page.locator('input[type="email"]').fill('mira@example.test');
    await page.locator('[data-shot="login-continue"]').click();
    await page.locator('input[type="password"]').waitFor();
    if (state === 'refused') {
      await page.locator('input[type="password"]').fill('review-password');
      await page.locator('form button[type="submit"]').click();
    }
  }
  if (route === '/invitation' && state === 'refused') {
    const password = page.locator('input[type="password"]');
    await password.nth(0).fill('review-password');
    await password.nth(1).fill('review-password');
    await page.locator('form button[type="submit"]').click();
  }
  if (surface) {
    await page.locator(surface.trigger).press('Enter');
    await expect(page.getByRole('dialog').or(page.getByRole('alertdialog'))).toBeVisible();
  }
  await expect.poll(session.quiet, { intervals: [75, 150, 250] }).toBe(true);
  await page.evaluate(() => document.fonts.ready);
  await expect(page.locator('vite-error-overlay')).toHaveCount(0);
  const measurement = await measure(page);
  const header = await page.evaluate(() => {
    const heading = document.querySelector('[data-shot="page"] h1') ?? document.querySelector('main h1');
    const bar = heading?.closest('div.border-b');
    if (!bar) return null;
    const controls = [...bar.querySelectorAll<HTMLElement>('button,a[href],input,select,[role="combobox"]')]
      .map((element) => element.getBoundingClientRect()).filter((rect) => rect.width && rect.height)
      .map((rect) => ({ top: Math.round(rect.top), width: Math.round(rect.width) }));
    const rows = new Set(controls.map(({ top }) => Math.round(top / 8))).size;
    return { height: Math.round(bar.getBoundingClientRect().height), rows, widest: Math.max(0, ...controls.map(({ width }) => width)), controls };
  });
  const slug = surface?.name ?? (route === '/' ? 'home' : route.slice(1).replace(/\//g, '--').replace(/:/g, ''));
  const sample = `${slug}.${state}.${width}.${theme}.${language}`;
  const out = process.env.CONSOLE_REVIEW_DIR ?? path.resolve('review-evidence');
  const directory = path.join(out, process.env.CONSOLE_REVIEW_PHASE ?? mode!);
  await mkdir(directory, { recursive: true });
  if (mode !== 'headers') await page.screenshot({ path: path.join(directory, `${sample}.png`), animations: 'disabled' });
  const landed = new URL(page.url()).pathname;
  await writeFile(path.join(directory, `${sample}.json`), JSON.stringify({ route, requested, landed, state,
    header, ...measurement, requests: session.api, pageErrors: session.errors }, null, 2));
  const expected = route === '/admin' ? '/admin/tenants' : route === '/unknown-review-route' ? '/' : new URL(requested, page.url()).pathname;
  expect.soft(landed, sample).toBe(expected);
  expect.soft(measurement.width, sample).toBe(width);
  expect.soft(measurement.dark, sample).toBe(theme === 'dark');
  expect.soft(measurement.language, sample).toBe(language);
  expect.soft(session.errors, sample).toEqual([]);
}

if (mode === 'checks') {
  test('shared chrome keeps the header and table keyboard-accessible on a phone', async ({ page, baseURL }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await prepareReview(page, '/devices', 'populated', 'de', 'light', baseURL!);
    await page.goto('/devices', { waitUntil: 'domcontentloaded' });
    const action = page.locator('[data-shot="device-new-button"]');
    await expect(action).toBeVisible();
    const controls = page.locator('[data-shot="page"] h1').locator('../..').locator('..').getByRole('button');
    expect(await controls.count()).toBeGreaterThanOrEqual(4);
    const clipped = await controls.evaluateAll((buttons) => buttons.filter((button) => {
      const rect = button.getBoundingClientRect();
      return rect.left < 0 || rect.right > innerWidth || rect.height < 39.5;
    }).map((button) => button.textContent));
    expect(clipped).toEqual([]);
    const table = page.getByRole('region', { name: 'Scrollbare Tabelle' });
    await expect(table.getByRole('table').locator('tbody tr')).toHaveCount(3);
    await expect(table).toHaveCSS('overflow-x', 'auto');
    await table.focus();
    await table.press('ArrowRight');
    await expect.poll(() => table.evaluate((element) => element.scrollLeft)).toBeGreaterThan(0);
    await expect(table).toHaveCSS('outline-width', '2px');
  });

  for (const theme of themes) {
    test(`shared primary actions clear 4.5:1 in ${theme}`, async ({ page, baseURL }) => {
      await prepareReview(page, '/dashboards', 'populated', 'en', theme, baseURL!);
      await page.goto('/dashboards', { waitUntil: 'domcontentloaded' });
      const button = page.locator('[data-shot="new-button"]');
      await expect(button).toBeVisible();
      const ratio = await button.evaluate((element) => {
        const context = document.createElement('canvas').getContext('2d')!;
        const luminance = (color: string) => {
          context.fillStyle = color;
          context.fillRect(0, 0, 1, 1);
          const channels = [...context.getImageData(0, 0, 1, 1).data].slice(0, 3).map((byte) => {
            const value = byte / 255;
            return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
          });
          return 0.2126 * channels[0] + 0.7152 * channels[1] + 0.0722 * channels[2];
        };
        const style = getComputedStyle(element);
        const colors = [luminance(style.color), luminance(style.backgroundColor)];
        return (Math.max(...colors) + 0.05) / (Math.min(...colors) + 0.05);
      });
      expect(ratio).toBeGreaterThanOrEqual(4.5);
    });
  }

  test('shared admin sidebar labels pass axe contrast', async ({ page, baseURL }) => {
    await page.setViewportSize({ width: 1440, height: 970 });
    await prepareReview(page, '/admin/tenants', 'populated', 'en', 'light', baseURL!);
    await page.goto('/admin/tenants', { waitUntil: 'domcontentloaded' });
    await expect(page.getByRole('table').locator('tbody tr')).toHaveCount(3);
    const audit = await measure(page);
    expect(audit.axe.violations.filter(({ id }) => id === 'color-contrast')).toEqual([]);
  });
}

// `surfaces` opens what the route matrix never shows: every tab of a detail page, the create
// drawer of a list and the confirmation behind each delete button.
if (mode === 'surfaces') {
  const width = Number(process.env.CONSOLE_REVIEW_WIDTH) || 1440;
  const directory = path.join(process.env.CONSOLE_REVIEW_DIR ?? path.resolve('review-evidence'),
    process.env.CONSOLE_REVIEW_PHASE ?? mode);
  for (const route of reviewRoutes.filter((candidate) => !publicRoutes.has(candidate))) {
    test(`surfaces ${route}`, async ({ page, baseURL }) => {
      test.setTimeout(120_000);
      await page.setViewportSize({ width, height: tall ?? 970 });
      const session = await prepareReview(page, route, 'populated', 'en', 'light', baseURL!);
      await mkdir(directory, { recursive: true });
      session.begin(route);
      const slug = route === '/' ? 'home' : route.slice(1).replace(/\//g, '--').replace(/:/g, '');
      const settle = async () => {
        await expect.poll(session.quiet, { intervals: [75, 150, 250] }).toBe(true);
        await page.waitForFunction(() => {
          const content = document.querySelector('[data-shot="page"]') ?? document.getElementById('root');
          return content?.textContent?.trim() && !document.querySelector('[data-shot="loading"]');
        }, undefined, { timeout: 8_000 }).catch(() => undefined);
        await expect.poll(session.quiet, { intervals: [75, 150, 250] }).toBe(true);
        await page.waitForTimeout(250);
      };
      const shoot = (name: string) => page.screenshot({ animations: 'disabled',
        path: path.join(directory, `${slug}.${name}.${width}.light.en.png`) });
      await navigateReview(page, reviewPath(route, 'populated'), false);
      await settle();
      const tabs = await page.locator('[data-shot-tab]').evaluateAll((items) => items.map((item) => item.getAttribute('data-shot-tab')!));
      for (const tab of tabs.slice(1)) {
        await page.locator(`[data-shot-tab="${tab}"]`).click();
        await settle();
        for (const closed of await page.locator('[data-shot="page"] h2 > [aria-expanded="false"]').all().then((all) => all.reverse())) await closed.click();
        await settle();
        await shoot(`tab-${tab.replace(/[^a-z0-9-]/gi, '_')}`);
      }
      for (const [name, icon] of [['create', 'plus'], ['confirm', 'trash-2']]) {
        const button = page.locator(`[data-shot="page"] button:not([disabled]):has(svg.lucide-${icon})`).first();
        if (!(await button.count())) continue;
        await button.click();
        await settle();
        if (!(await page.locator('[role="dialog"],[role="alertdialog"]').count())) continue;
        await shoot(name);
        await page.keyboard.press('Escape');
        await settle();
      }
    });
  }
}

if (mode && !['checks', 'surfaces'].includes(mode)) {
  const compare = mode === 'comparison';
  const phone = mode === 'phone';
  // `headers` measures every page header at the two desktop widths and writes JSON only.
  const headers = mode === 'headers';
  const statesToCapture = compare || headers || phone ? ['populated'] as const : states;
  const reviewWidths = headers ? [1024, 1440] : compare ? [390, 1024, 1440] : widths;
  const reviewLanguages = compare || headers || phone ? ['en'] : languages;
  const reviewThemes = headers ? ['dark'] : themes;
  const routeGroups = compare || process.env.CONSOLE_REVIEW_BATCH !== '1'
    ? reviewRoutes.filter((route) => !compare || comparison.has(route)).map((route) => [route])
    : [
      reviewRoutes.filter((route) => !route.startsWith('/admin') && !publicRoutes.has(route)),
      reviewRoutes.filter((route) => route.startsWith('/admin')),
      ...[...publicRoutes].map((route) => [route]),
    ];
  for (const routes of routeGroups) for (const state of statesToCapture) for (const width of reviewWidths) {
    for (const theme of reviewThemes) for (const language of reviewLanguages) {
      const first = routes[0];
      const label = routes.length === 1 ? first : first.startsWith('/admin') ? 'admin routes' : 'tenant routes';
      test(`${label} ${state} ${width} ${theme} ${language}`, async ({ page, baseURL }) => {
        test.setTimeout(Math.max(30_000, routes.length * 12_000));
        await page.setViewportSize({ width, height: tall ?? (width === 390 ? 844 : 970) });
        const session = await prepareReview(page, first, state, language, theme, baseURL!);
        for (const [index, route] of routes.entries()) {
          await test.step(route, () => capture(page, session, route, state, width, theme, language, index > 0));
        }
        if (compare && first === '/dashboards') {
          await capture(page, session, first, state, width, theme, language, false,
            { name: 'dashboard-create', trigger: '[data-shot="new-button"]' });
        }
      });
    }
  }
  if (phone) for (const { route, name, trigger, phoneOnly } of [
    { route: '/dashboards', name: 'dashboard-create', trigger: '[data-shot="new-button"]' },
    { route: '/admin/tenants/:token', name: 'tenant-delete-dialog', trigger: '[data-shot="tenant-delete"]' },
    { route: '/', name: 'phone-navigation', trigger: '[data-sidebar="trigger"]', phoneOnly: true },
  ]) for (const width of phoneOnly ? [390] : widths) for (const theme of themes) {
    test(`${name} ${width} ${theme}`, async ({ page, baseURL }) => {
      await page.setViewportSize({ width, height: width === 390 ? 844 : 970 });
      const session = await prepareReview(page, route, 'populated', 'en', theme, baseURL!);
      await capture(page, session, route, 'populated', width, theme, 'en', false, { name, trigger });
    });
  }
}
