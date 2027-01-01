// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { test } from '@playwright/test';
import sharp from 'sharp';
import { recipes, type Recipe } from './recipes';
import { readSimHandshake, type Session } from './session';

const OUT = process.env.GUIDE_OUT ?? 'out';
const MASK_COLOR = '#e2e8f0';
// What every [data-shot-pii] element reads in a screenshot (see the frame preparation below).
const PERSONA_EMAIL = 'dana.okafor@acme-properties.example';
// The addresses `dcctl sim create` gives the hero and widgets sim identities, each with the
// persona it reads as. A persona of its own for each, not one: the instance's identity list shows both sim
// identities, and two rows with the same address would read as a duplicate account.
const WIDGETS_PERSONA_EMAIL = 'sam.rivera@widgetlab.example';
// The tenant of the features that are off by default (seed-features.ts).
const HQ_PERSONA_EMAIL = 'priya.natarajan@northwind-offices.example';
const SIM_ADDRESSES: [string, string][] = [
  [`${process.env.GUIDE_SIM ?? 'acme'}@sim.devicechain.local`, PERSONA_EMAIL],
  [`${process.env.GUIDE_WIDGETS_SIM ?? 'widgets'}@sim.devicechain.local`, WIDGETS_PERSONA_EMAIL],
  [`${process.env.GUIDE_FEATURES_SIM ?? 'hq'}@sim.devicechain.local`, HQ_PERSONA_EMAIL],
];

// Map tiles come from a HAR recorded once at the guide's fixed map views, so captures
// are deterministic, offline, and put no load on public tile servers. Record with
// GUIDE_HAR_RECORD=1 (needs network); replay is the default and aborts any tile
// request the HAR does not hold, so a moved view fails loudly instead of fetching.
const TILE_HAR = 'tiles.har';
const TILE_URL = /tile\.openstreetmap\.org|\/\d+\/\d+\/\d+\.(png|pbf|mvt|webp|jpg)(\?|$)/;
const RECORD_TILES = process.env.GUIDE_HAR_RECORD === '1';

// A HAR recorded here held only aborted requests (MapLibre fetches tiles from a worker the
// recorder did not see), so a HAR with no 200 entry is treated as absent rather than replayed
// into a map that would never finish loading.
function hasUsableHar(): boolean {
  if (!existsSync(TILE_HAR)) return false;
  try {
    const har = JSON.parse(readFileSync(TILE_HAR, 'utf8')) as { log: { entries: { response: { status: number } }[] } };
    return har.log.entries.some((e) => e.response.status === 200);
  } catch {
    return false;
  }
}

function loadSession(name: Exclude<Recipe['session'], 'none' | 'dash'>): Session | null {
  const file = `.auth/${name}.json`;
  return existsSync(file) ? (JSON.parse(readFileSync(file, 'utf8')) as Session) : null;
}

for (const recipe of recipes) {
  test(`${recipe.id}`, async ({ page, context }, info) => {
    const locale = info.project.name;
    // `none` is the sign-in screens: the real form, no storage state at all. `dash` is the /dash
    // viewer, which keeps its session in memory only, so it is signed in through its own form below.
    const session = recipe.session === 'none' || recipe.session === 'dash' ? null : loadSession(recipe.session);
    if (!session && recipe.session !== 'none' && recipe.session !== 'dash') {
      // Only the superuser session is optional (its password may be neither exported nor readable
      // from the cluster). A tenant session that is missing is a broken bring-up, not a skip.
      if (recipe.session !== 'superuser') throw new Error(`${recipe.id}: no ${recipe.session} session was minted; see global-setup`);
      if (process.env.GUIDE_REQUIRE_SUPERUSER === '1') {
        throw new Error(`${recipe.id}: no ${recipe.session} session and GUIDE_REQUIRE_SUPERUSER=1`);
      }
      const why = `${recipe.id}: SKIPPED, no ${recipe.session} session (see global-setup: $DC_ADMIN_PASSWORD, or the instance's Secret)`;
      console.warn(why);
      test.skip(true, why);
      return;
    }

    // Everything the console reads at boot is pinned before any page script runs.
    // The locale comes from localStorage (the detector ignores ?lng=).
    await context.addInitScript(
      ({ s, loc }) => {
        if (s) {
          if (s.auth) localStorage.setItem('dc-auth', JSON.stringify(s.auth));
          localStorage.setItem('dc-identity', JSON.stringify(s.identity));
        }
        localStorage.setItem('dc.locale', loc);
        localStorage.setItem('dc-theme', 'light');
        localStorage.setItem('dc-dash-theme', 'light'); // the /dash viewer's own theme key
      },
      { s: session, loc: locale },
    );
    await context.addCookies([{ name: 'sidebar_state', value: 'true', url: info.project.use.baseURL! }]);

    if (recipe.clock) await page.clock.setFixedTime(new Date(recipe.clock));
    if (recipe.tiles) {
      if (RECORD_TILES) await context.routeFromHAR(TILE_HAR, { url: TILE_URL, update: true, updateContent: 'embed' });
      else if (hasUsableHar()) await context.routeFromHAR(TILE_HAR, { url: TILE_URL, notFound: 'abort' });
      else if (process.env.GUIDE_REQUIRE_HAR === '1') throw new Error(`${recipe.id}: no usable ${TILE_HAR} and GUIDE_REQUIRE_HAR=1`);
      else console.warn(`${recipe.id}: no usable ${TILE_HAR}; map tiles load LIVE from the network (not offline-deterministic)`);
    }

    if (recipe.viewport) await page.setViewportSize(recipe.viewport);
    await page.goto(recipe.route);
    if (recipe.session === 'dash') {
      // The widgetlab tenant's admin, through the viewer's real sign-in form. The password is
      // typed into a password field the frame never shows (the form is gone once signed in).
      const w = readSimHandshake(process.env.GUIDE_WIDGETS_SIM ?? 'widgets');
      await page.locator('[data-shot="dash-email"]').fill(w.email);
      await page.locator('[data-shot="dash-password"]').fill(w.password);
      await page.locator('[data-shot="dash-signin-submit"]').click();
      await page.locator('[data-shot="dash-signin"]').waitFor({ state: 'detached', timeout: 30_000 });
    }
    // Signed-out screens and the /dash viewer have no console shell, so no page region to wait for.
    if (recipe.session !== 'none' && recipe.session !== 'dash') await page.locator('[data-shot="page"]').waitFor({ timeout: 30_000 });
    await recipe.setup?.(page);
    await page.locator(recipe.anchor).first().waitFor({ state: 'visible', timeout: 30_000 });

    if (recipe.minRows) {
      const n = await page.locator(recipe.minRows.selector).count();
      if (n < recipe.minRows.count) {
        throw new Error(`${recipe.id}: expected at least ${recipe.minRows.count} of ${recipe.minRows.selector}, saw ${n}`);
      }
    }
    // Nothing may still be loading: an empty state is only meaningful once the reads settled,
    // and a shot taken mid-load would document a spinner.
    try {
      await page.locator('[data-shot="loading"]').first().waitFor({ state: 'detached', timeout: 30_000 });
    } catch (err) {
      if (err instanceof Error && err.name === 'TimeoutError') {
        throw new Error(`${recipe.id}: the screen is still loading after 30s`);
      }
      throw err;
    }
    // Fail closed. An error state is never a screenshot; an empty state is one only where
    // the recipe says the screen is meant to be empty.
    const errors = await page.locator('[data-shot="error"]').count();
    if (errors > 0) throw new Error(`${recipe.id}: the screen shows an error state (${errors}); not shooting it`);
    if (!recipe.allowEmpty) {
      const empty = await page.locator('[data-shot="empty"]').count();
      if (empty > 0) throw new Error(`${recipe.id}: the screen shows an empty state (${empty}); not shooting it`);
    }
    // A mask that matches nothing is a recipe that thinks it is hiding live values and is not.
    if (recipe.mask && (await page.locator('[data-shot-mask]').count()) === 0) {
      throw new Error(`${recipe.id}: mask is set but the screen has no [data-shot-mask] region`);
    }

    await page.evaluate(() => document.fonts.ready);
    await page.waitForLoadState('networkidle');

    // Prepare the frame, in this order. (1) Toasts are transient and their text depends on what
    // the setup just did; hide the container rather than race its timer. (2) Focus rings on a
    // clicked tab or button are an artefact of the capture, not of the screen: blur. (3) Every
    // [data-shot-pii] element (the operator's address, in the sidebar, version and audit tables)
    // is SUBSTITUTED with a fixed persona instead of painted over, so a column that exists to say
    // who did something still says it. (4) The sim identities' own addresses also appear in text
    // the console renders from data it does not know is an address (an artifact's provenance, an
    // update's "assigned by"); every text occurrence of one is substituted the same way.
    await page.addStyleTag({ content: '[data-sonner-toaster], [data-sonner-toast] { display: none !important; }' });
    await page.evaluate(({ persona, simAddresses }) => {
      (document.activeElement as HTMLElement | null)?.blur?.();
      for (const el of document.querySelectorAll('[data-shot-pii]')) {
        if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) {
          // The audit actor filter: an address typed into it reads as the persona. An EMPTY one
          // stays empty, so its placeholder shows: writing the persona into it would show a
          // filter the screen does not have.
          if (el.value) el.value = persona;
        } else {
          el.textContent = persona;
        }
      }
      const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
      for (let n = walker.nextNode(); n; n = walker.nextNode()) {
        for (const [a, p] of simAddresses) if (n.nodeValue?.includes(a)) n.nodeValue = n.nodeValue.split(a).join(p);
      }
      for (const el of document.querySelectorAll('input, textarea')) {
        const f = el as HTMLInputElement | HTMLTextAreaElement;
        for (const [a, p] of simAddresses) if (f.value.includes(a)) f.value = f.value.split(a).join(p);
      }
    }, { persona: recipe.session === 'widgets' || recipe.session === 'dash' ? WIDGETS_PERSONA_EMAIL : recipe.session === 'hq' ? HQ_PERSONA_EMAIL : PERSONA_EMAIL, simAddresses: SIM_ADDRESSES });

    const opts = {
      animations: 'disabled' as const,
      caret: 'hide' as const,
      // [data-shot-mask] only where a recipe asks.
      ...(recipe.mask ? { mask: [page.locator('[data-shot-mask]')], maskColor: MASK_COLOR } : {}),
    };
    const png = recipe.clip
      ? await page.locator(recipe.clip).first().screenshot(opts)
      : await page.screenshot(opts);

    mkdirSync(OUT, { recursive: true });
    // GUIDE_PNG=1 keeps the lossless capture beside the WebP, for eyeballing a recipe run.
    if (process.env.GUIDE_PNG === '1') {
      mkdirSync(`${OUT}/png`, { recursive: true });
      writeFileSync(`${OUT}/png/${recipe.id}.${locale}.png`, png);
    }
    const webp = await sharp(png).webp({ quality: 80 }).toBuffer();
    const file = `${OUT}/${recipe.id}.${locale}.webp`;
    writeFileSync(file, webp);
    console.log(`${file}: ${webp.length} bytes (png ${png.length})`);
  });
}
