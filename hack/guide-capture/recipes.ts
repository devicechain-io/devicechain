// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { Page } from '@playwright/test';

// A recipe is data plus, at most, a short `setup`. Selectors are data-shot* anchors
// (or the few data-testid already on the right element), never CSS classes or visible
// text: text is translated, so a text selector would break the `es` run. The static
// anchor check (check-anchors.mjs) IMPORTS this module (so it must stay free of runtime
// imports: `import type` only) and verifies every anchor a recipe names still exists in
// the console source. Convention: frontend/apps/console/CONVENTIONS.md.

export interface Recipe {
  /** Stable kebab-case id: the image name (`{id}.{locale}.webp`) and the manifest key. */
  id: string;
  /** Which signed-in identity shoots it: `tenant` (hero tenant admin), `widgets` (the widgetlab tenant's admin, dashboards chapter), `hq` (a second buildingpulse tenant that holds what the switched-off features need, seed-features.ts), `campus` and `site` (the campuspulse and sitepulse tenants' admins, for the boards only they publish), `superuser` (skipped, loudly, without $DC_ADMIN_PASSWORD), `none` (the sign-in screens: the real form, no storage state), or `dash` (the /dash viewer, signed in as the widgetlab admin through its own form). */
  session: 'tenant' | 'superuser' | 'widgets' | 'campus' | 'site' | 'hq' | 'none' | 'dash';
  /** Which app's source carries the anchors: the console (default) or the /dash viewer (frontend/apps/dashboard/src). */
  app?: 'console' | 'dash';
  /** A taller (or wider) frame than the default 1440x900, for a screen that does not fit it. Same for every locale. */
  viewport?: { width: number; height: number };
  route: string;
  /** Drives the page into the state to shoot (open a drawer, pick a tab). Throwing fails the recipe. */
  setup?: (page: Page) => Promise<void>;
  /** The page-specific half of `setup` for tab recipes (kept so the anchor check can read it). */
  then?: (page: Page) => Promise<void>;
  /** Must be visible once setup has run, or the recipe fails (fail closed). */
  anchor: string;
  /** Crop to this element instead of the whole viewport. */
  clip?: string;
  /** The screen shows the operator's address: it must be marked data-shot-pii in `sources`. */
  pii?: boolean;
  /** Paint over every [data-shot-mask] region (live times, live values, status). */
  mask?: boolean;
  /** Freeze `Date` at this instant, for pages where "now" shows. Not for pages with live data. */
  clock?: string;
  /** Serve map tiles from the committed HAR (see tiles.har / GUIDE_HAR_RECORD). */
  tiles?: boolean;
  /** Rows the screen must show; fewer fails the recipe. */
  minRows?: { selector: string; count: number };
  /** The screen legitimately shows an EMPTY state (the default is to fail on one). An error state always fails. */
  allowEmpty?: boolean;
  /**
   * Console source files (relative to frontend/apps/console/src) that must carry this
   * recipe's page-specific anchors: tab keys, drawer ids, page buttons, test ids. Pins an
   * anchor to the screen that owns it, so another file's identical value cannot satisfy it.
   * Anchors of the shared primitives (page, drawer, confirm, sheet, empty/error/loading) are
   * checked globally and by the primitives' own unit tests.
   */
  sources?: string[];
}

const PAGE = '[data-shot="page"]';
const ROWS = `${PAGE} table tbody tr`;
const DRAWER = '[data-shot="drawer"]';

// Where the console's own client-side router can go but a fresh page load cannot: the
// instance serves the console behind a static `/assets/` mount, so `/assets/<token>` (an
// asset's detail page) is a 404 on a direct load while the same URL works from inside the
// app. Recipes reach such pages by navigating the way a user does, through the router.
async function spa(page: Page, path: string) {
  await page.evaluate((p) => {
    window.history.pushState({}, '', p);
    window.dispatchEvent(new PopStateEvent('popstate'));
  }, path);
}

/** Open a combobox inside `scope` (a selector) and pick the option whose value is `value`. */
async function pick(page: Page, scope: string, value: string) {
  await page.locator(`${scope} [data-shot="combobox"]`).first().click();
  await page.locator(`[data-shot="combobox-option"][data-shot-value="${value}"]`).first().click();
}

const DEVICE_DETAIL = 'routes/devices/DeviceDetailPage.tsx';
const DEVICES_PAGE = 'routes/devices/DevicesPage.tsx';
// Owned by the seed, never driven by the simulator (seed.ts, SPARE).
const SPARE_DEVICE = 'bp-therm-boiler';

/** A tab, or a section of a tab, of a device's detail page, opened by its address. */
function deviceTab(
  id: string,
  token: string,
  tab: string,
  opts: Partial<Recipe> = {},
): Recipe {
  const { then = async () => {}, ...rest } = opts;
  return {
    id,
    session: 'tenant',
    route: `/devices/${token}?tab=${tab}`,
    setup: async (page) => {
      await page.locator(`[data-shot-tab="${tab}"][data-state="active"]`).waitFor({ timeout: 30_000 });
      await then?.(page);
    },
    anchor: `[data-shot-tab="${tab}"][data-state="active"]`,
    sources: [DEVICE_DETAIL],
    then,
    ...rest,
  };
}

/** A tab of a registry detail page (device type, profile, asset, area...). */
function resourceTab(
  id: string,
  route: string,
  tab: string,
  source: string,
  opts: Partial<Recipe> & { spa?: boolean } = {},
): Recipe {
  const { then = async () => {}, spa: viaRouter, ...rest } = opts;
  return {
    id,
    session: 'tenant',
    route: viaRouter ? '/' : route,
    setup: async (page) => {
      if (viaRouter) {
        await spa(page, route);
        await page.locator(`[data-shot-tab]`).first().waitFor({ timeout: 30_000 });
      }
      await page.locator(`[data-shot-tab="${tab}"]`).click();
      await then?.(page);
    },
    anchor: `[data-shot-tab="${tab}"][data-state="active"]`,
    sources: [source],
    then,
    ...rest,
  };
}

/** A list page that opens its New drawer from the page's New button. */
function newDrawer(id: string, route: string, source: string, session: Recipe['session'] = 'tenant'): Recipe {
  return {
    id,
    session,
    route,
    setup: async (page) => {
      await page.locator('[data-shot="new-button"]').click();
    },
    anchor: DRAWER,
    sources: [source],
  };
}

/** A list page whose New button opens the FormDrawer with this `shot` id. */
function newDrawerShot(id: string, route: string, drawer: string, source: string, session: Recipe['session'] = 'tenant'): Recipe {
  return { ...newDrawer(id, route, source, session), anchor: `${DRAWER}[data-shot-drawer="${drawer}"]` };
}

/** A tab of a superuser (/admin) detail page, opened by its tab key. */
function adminTab(id: string, route: string, tab: string, source: string, opts: Partial<Recipe> = {}): Recipe {
  return {
    id,
    session: 'superuser',
    route,
    setup: async (page) => {
      await page.locator(`[data-shot-tab="${tab}"]`).click();
    },
    anchor: `[data-shot-tab="${tab}"][data-state="active"]`,
    sources: [source],
    ...opts,
  };
}

// Chapter 15's subjects (seed.ts, seedAdmin).
const HERO_TENANT = 'sim-acme';
const THROWAWAY_TENANT = 'harbor-view-pilot';
const IDP = 'acme-google';
const TENANT_FORM = 'routes/admin/tenants/TenantForm.tsx';
const TENANT_DETAIL = 'routes/admin/tenants/TenantDetailPage.tsx';
const TIER_FORM = 'routes/admin/tiers/TierForm.tsx';
const IDP_DETAIL = 'routes/admin/identity-providers/IdentityProviderDetailPage.tsx';
// Chapter 17's board: the widgetlab gallery, as published by its simulator.
const DASH_BOARD = 'wl-gallery';

// The gallery's first screen in EDIT mode: the two Temperature cards each draw a
// freshness footer once their first reading lands. Right after the switch to edit
// mode they can still be waiting, and the shot shows dashes and "No data yet": wait for the
// footers instead of sleeping. Counted over the widgets that START inside the viewport (a
// footer itself can sit below the fold), since only those are in the shot.
const EDIT_LIVE_WIDGETS = 2;
async function waitForEditReadings(page: Page) {
  await page.waitForFunction(
    (want) =>
      [...document.querySelectorAll('[data-shot="dashboard-widget"]')].filter((w) => {
        const r = w.getBoundingClientRect();
        return r.height > 0 && r.top >= 0 && r.top < window.innerHeight && w.querySelector('[data-widget-freshness]');
      }).length >= want,
    EDIT_LIVE_WIDGETS,
    { timeout: 20_000 },
  );
  await page.waitForTimeout(5000); // the chart draws its history after the cards, with no settled signal
}

// A band of the widgetlab gallery in view mode, scrolled so the widget titled `title` sits at
// the top of the frame. The one text selector in this file, and deliberately so: a widget
// title is text the dashboard's AUTHOR wrote (the simulator's gallery spec), which the console
// never translates, so it reads the same in every locale. The widgets carry no data-shot
// anchor of their own in view mode. A board may use a title twice; the first in
// document order is the band's.
//
// `ready`, when given, is a selector the band must show before the shot: the content a reader
// is meant to see, waited for rather than slept for, so a card still waiting on its first
// reading fails the recipe instead of being published as "No data".
function galleryBand(id: string, title: string, ready?: string): Recipe {
  return {
    id,
    session: 'widgets',
    route: '/dashboards/wl-gallery',
    viewport: { width: 1440, height: 1100 },
    setup: async (page) => {
      const heading = page.getByText(title, { exact: true }).first();
      await heading.waitFor({ timeout: 30_000 });
      if (ready) await page.locator(ready).waitFor({ state: 'visible', timeout: 20_000 });
      const scroll = () =>
        heading.evaluate((el) => {
          el.scrollIntoView({ block: 'start' });
          // Leave a little room above the widget's frame: walk up to the scrolling ancestor.
          let p: HTMLElement | null = el.parentElement;
          while (p && p.scrollHeight <= p.clientHeight) p = p.parentElement;
          (p ?? document.scrollingElement)?.scrollBy(0, -12);
        });
      await scroll();
      await page.waitForTimeout(4000); // chart layout: ECharts gives no settled signal
      // Widgets that filled in meanwhile may have moved the band: place it again, and check it.
      await scroll();
      await page.waitForTimeout(1000);
      const box = await heading.boundingBox();
      if (!box || box.y > 450) throw new Error(`${id}: "${title}" is not at the top of the board (y=${box?.y})`);
    },
    anchor: '[data-shot="dashboard-edit"]',
    sources: ['routes/dashboards/editor/DashboardWorkspace.tsx'],
  };
}

// One widget of a demo board in view mode, cropped to its own frame. The widget is named by the id
// the board's author gave it (the renderer's data-widget box), so no translated text is selected on.
function boardWidget(
  id: string,
  session: 'campus' | 'site',
  board: string,
  widget: string,
  viewport: { width: number; height: number },
  // What the widget must show before the shot, inside its own box, and how many of them.
  ready: { selector: string; count: number },
  then: (page: Page) => Promise<void> = async () => {},
): Recipe {
  const box = `[data-widget="${widget}"]`;
  return {
    id,
    session,
    route: `/dashboards/${board}`,
    viewport,
    setup: async (page) => {
      await page.locator(box).scrollIntoViewIfNeeded({ timeout: 30_000 });
      await page.locator(`${box} ${ready.selector}`).nth(ready.count - 1).waitFor({ state: 'attached', timeout: 60_000 });
      await then?.(page);
      await page.waitForTimeout(5000); // the drawing settles with no signal of its own
    },
    then,
    anchor: '[data-shot="dashboard-edit"]',
    clip: box,
    minRows: { selector: `${box} ${ready.selector}`, count: ready.count },
    sources: ['routes/dashboards/editor/DashboardWorkspace.tsx'],
  };
}

const CAMPUS_FRAME = { width: 1440, height: 1600 };

const PROFILE = 'routes/device-profiles/resource.tsx';
const PROFILE_ROUTE = '/device-profiles/bp-thermostat-profile';

export const recipes: Recipe[] = [
  // ---- Chapter 1: Signing in ---------------------------------------------------------
  // The REAL form, with no storage state. Tenant chooser and the SSO screens need a
  // second membership and an identity provider (slice S3).
  {
    id: 'signin-identify',
    session: 'none',
    route: '/login',
    anchor: '[data-shot="login-step-identify"]',
    sources: ['routes/Login.tsx'],
  },
  {
    id: 'signin-password',
    session: 'none',
    route: '/login',
    setup: async (page) => {
      await page.locator('[data-shot="login-email"]').fill('dana.okafor@acme-properties.example');
      await page.locator('[data-shot="login-continue"]').click();
    },
    anchor: '[data-shot="login-step-password"]',
    sources: ['routes/Login.tsx'],
  },
  {
    id: 'signin-session-expired',
    session: 'none',
    route: '/login',
    setup: async (page) => {
      // The console flags a lapsed session in sessionStorage and the login screen reads it once.
      await page.evaluate(() => window.sessionStorage.setItem('dc-session-expired', '1'));
      await page.reload();
    },
    anchor: '[data-shot="login-session-expired"]',
    sources: ['routes/Login.tsx'],
  },
  {
    id: 'user-menu',
    session: 'tenant',
    route: '/',
    setup: async (page) => {
      await page.locator('[data-shot="user-menu"]').click();
    },
    anchor: '[data-shot="user-menu-content"]',
    pii: true,
    sources: ['routes/NavUser.tsx'],
  },
  {
    id: 'user-profile-drawer',
    session: 'tenant',
    route: '/',
    setup: async (page) => {
      await page.locator('[data-shot="user-menu"]').click();
      await page.locator('[data-shot="user-menu-profile"]').click();
    },
    anchor: `${DRAWER}[data-shot-drawer="edit-profile"]`,
    pii: true,
    sources: ['routes/NavUser.tsx'],
  },

  // ---- Chapter 2: the console at a glance --------------------------------------------
  {
    id: 'console-home',
    session: 'tenant',
    route: '/',
    anchor: `${PAGE} a[href="/devices"]`,
  },
  {
    id: 'console-sidebar',
    viewport: { width: 1440, height: 1240 }, // every section, down to Settings
    session: 'tenant',
    route: '/',
    anchor: '[data-shot="sidebar"]',
    clip: '[data-shot="sidebar"]',
    sources: ['routes/AppSidebar.tsx'],
  },
  {
    id: 'console-tenant-chip',
    session: 'tenant',
    route: '/',
    anchor: '[data-shot="tenant-chip"]',
    clip: '[data-shot="tenant-chip"]',
    sources: ['routes/TenantChip.tsx'],
  },
  {
    // The seed pinned a page, a device and a dashboard for this member.
    id: 'favourites-list',
    session: 'tenant',
    route: '/',
    setup: async (page) => {
      await page.locator('[data-shot="favourites"]').click();
      await page.locator('[data-shot="favourites-list"] li').nth(2).waitFor({ timeout: 30_000 });
    },
    anchor: '[data-shot="favourites-list"]',
    sources: ['routes/AppSidebar.tsx'],
  },
  {
    // An area this instance does not run. The Connectors page used to be the example, but
    // the guide's Connectors chapter needs outbound-connectors DEPLOYED, so the shot moved to
    // the AI providers page, whose area (ai-inference) the guide instance never deploys. That
    // page is an instance-administration screen, so it is a superuser recipe.
    id: 'console-area-unavailable',
    session: 'superuser',
    route: '/admin/ai-providers',
    anchor: '[data-testid="area-unavailable"]',
    sources: ['components/AreaUnavailable.tsx'],
  },

  // ---- Chapter 3: Devices -------------------------------------------------------------
  {
    id: 'devices-list',
    session: 'tenant',
    route: '/devices',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 12 },
  },
  {
    id: 'devices-new',
    session: 'tenant',
    route: '/devices',
    setup: async (page) => {
      await page.locator('[data-shot="device-new-button"]').click();
    },
    anchor: `${DRAWER}[data-shot-drawer="device-new"]`,
    sources: [DEVICES_PAGE],
  },
  {
    id: 'devices-bulk',
    session: 'tenant',
    route: '/devices',
    setup: async (page) => {
      await page.locator('[data-shot="device-bulk-button"]').click();
    },
    anchor: `${DRAWER}[data-shot-drawer="device-bulk"]`,
    sources: [DEVICES_PAGE],
  },
  {
    id: 'devices-import',
    session: 'tenant',
    route: '/devices',
    setup: async (page) => {
      await page.locator('[data-shot="device-import-button"]').click();
    },
    anchor: `${DRAWER}[data-shot-drawer="device-import"]`,
    sources: [DEVICES_PAGE, 'routes/devices/DeviceImportForm.tsx'],
  },
  // The lobby thermostat reports and holds a live reading of each metric: wait for them.
  deviceTab('device-detail-overview', 'bp-therm-001', 'overview', {
    then: async (page) => {
      await page.waitForTimeout(3000); // the summary's parts load one by one, with no settled signal
    },
  }),
  // The spare boiler never reported, so its overview starts with the checks that say why.
  deviceTab('device-silence', SPARE_DEVICE, 'overview', {
    anchor: '[data-shot="device-silence"]',
    allowEmpty: true,
    sources: [DEVICE_DETAIL, 'routes/devices/DeviceSilence.tsx'],
  }),
  deviceTab('device-detail-basic', 'bp-therm-001', 'basic'),
  deviceTab('device-detail-assignment', 'bp-therm-001', 'assignment'),
  deviceTab('device-detail-facets', 'bp-therm-001', 'facets', { viewport: { width: 1440, height: 1240 } }),
  // Its presence is inferred from activity, so it has no connection history: that part says so.
  deviceTab('device-detail-connectivity', 'bp-therm-001', 'connectivity', {
    mask: true,
    allowEmpty: true,
    viewport: { width: 1440, height: 1200 }, // the readings sit under the connection history
    then: async (page) => {
      await page.locator('td[data-shot-mask]').first().waitFor({ timeout: 30_000 });
    },
  }),
  deviceTab('device-detail-events', 'bp-therm-001', 'events', { mask: true }),
  // The typed command vocabulary and the history of the command issued during seeding.
  deviceTab('device-detail-commands', 'bp-therm-001', 'commands', { mask: true }),
  deviceTab('device-commands-parameter-form', 'bp-therm-001', 'commands', {
    mask: true,
    then: async (page) => {
      await pick(page, '[data-shot="command-picker"]', 'set-setpoint');
      await page.locator('[data-shot="command-parameters"]').waitFor({ timeout: 30_000 });
    },
    sources: [DEVICE_DETAIL, 'routes/devices/DeviceCommandsPanel.tsx', 'routes/devices/CommandParameterForm.tsx'],
  }),
  deviceTab('device-detail-configuration', 'bp-therm-001', 'configuration', { viewport: { width: 1440, height: 1400 } }),
  // Restoring an earlier revision shows its diff against the current one before anything is applied.
  deviceTab('device-configuration-restore', 'bp-therm-001', 'configuration', {
    then: async (page) => {
      await page.locator('[data-shot="config-restore"]').first().click();
      await page.locator('[data-shot="config-preview"]').waitFor({ timeout: 30_000 });
      await page.locator('[data-shot="config-preview"]').evaluate((el) => el.scrollIntoView({ block: 'center' }));
    },
    pii: true,
    sources: [DEVICE_DETAIL, 'routes/devices/DeviceConfigurationPanel.tsx'],
  }),
  deviceTab('device-configuration-copy', 'bp-therm-001', 'configuration', {
    then: async (page) => {
      await pick(page, '[data-shot="config-copy-source"]', 'bp-therm-002');
      await page.locator('[data-shot="config-copy-preview"]').click();
      await page.locator('[data-shot="config-preview"]').waitFor({ timeout: 30_000 });
      await page.locator('[data-shot="config-preview"]').evaluate((el) => el.scrollIntoView({ block: 'center' }));
    },
    sources: [DEVICE_DETAIL, 'routes/devices/DeviceConfigurationPanel.tsx'],
  }),
  // The list never shows a token or a password. The MQTT credential's password is shown once, here
  // by setting a new one (the same banner a create produces).
  deviceTab('device-detail-credentials', 'bp-therm-003', 'credentials', {
    then: async (page) => {
      await page.locator('[data-shot="credential-rotate"]').waitFor({ timeout: 30_000 });
      await page.locator('[data-shot="credential-rotate"]').evaluate((el) => el.scrollIntoView({ block: 'center' }));
    },
    sources: [DEVICE_DETAIL, 'routes/devices/DeviceCredentialsPanel.tsx'],
  }),
  deviceTab('device-credentials-shown-once', 'bp-therm-003', 'credentials', {
    mask: true,
    then: async (page) => {
      await page.locator('[data-shot="credential-rotate"]').click();
      await page.locator('[data-shot="credential-new-password"]').click();
      await page.locator('[data-shot="credential-new-password"]').fill('Rooftop-AHU2-r0tated-Kx83');
      await page.locator('[data-shot="credential-rotate-save"]').click();
      const issued = page.locator('[data-testid="issued-password"]');
      await issued.waitFor({ timeout: 30_000 });
      await issued.evaluate((el) => el.scrollIntoView({ block: 'center' }));
    },
    sources: [DEVICE_DETAIL, 'routes/devices/DeviceCredentialsPanel.tsx'],
  }),
  // A device never replaced: the form, over a history that says so.
  deviceTab('device-detail-replacement', SPARE_DEVICE, 'replacement', {
    allowEmpty: true,
    then: async (page) => {
      await page.locator('[data-shot="replacement-reason"]').waitFor({ timeout: 30_000 });
      await page.locator('[data-shot="replacement-reason"]').evaluate((el) => el.scrollIntoView({ block: 'center' }));
    },
    sources: [DEVICE_DETAIL, 'routes/devices/DeviceReplacementPanel.tsx'],
  }),

  // ---- Chapter 4: Device types and profiles --------------------------------------------
  resourceTab('device-type-identity', '/device-types/bp-thermostat', 'identity', 'routes/device-types/resource.tsx'),
  resourceTab('device-type-appearance', '/device-types/bp-thermostat', 'appearance', 'routes/device-types/resource.tsx'),
  resourceTab('device-type-profile', '/device-types/bp-thermostat', 'profile', 'routes/device-types/resource.tsx'),
  resourceTab('profile-metrics', PROFILE_ROUTE, 'metrics', PROFILE),
  resourceTab('profile-commands', PROFILE_ROUTE, 'commands', PROFILE),
  resourceTab('profile-command-new', PROFILE_ROUTE, 'commands', PROFILE, {
    then: async (page) => {
      await page.locator('[data-shot="definition-add"]').click();
    },
    anchor: DRAWER,
    sources: [PROFILE, 'routes/device-profiles/DefinitionsPanel.tsx'],
  }),
  resourceTab('profile-configuration', PROFILE_ROUTE, 'configuration', PROFILE),
  resourceTab('profile-versions', PROFILE_ROUTE, 'versions', PROFILE, {
    pii: true,
    sources: [PROFILE, 'routes/device-profiles/ThingModelDownload.tsx', 'components/VersionsPanel.tsx'],
    then: async (page) => {
      await page.locator('[data-shot="thing-model-download"]').first().waitFor({ timeout: 30_000 });
    },
  }),
  resourceTab('profile-version-publish', PROFILE_ROUTE, 'versions', PROFILE, {
    then: async (page) => {
      await page.locator('[data-shot="version-publish-button"]').click();
    },
    anchor: `${DRAWER}[data-shot-drawer="version-publish"]`,
    sources: [PROFILE, 'components/VersionsPanel.tsx'],
  }),
  resourceTab('profile-version-rollback', PROFILE_ROUTE, 'versions', PROFILE, {
    then: async (page) => {
      // The active version's button is disabled; the first enabled one is an earlier version.
      await page.locator('[data-shot="version-rollback"]:not([disabled])').first().click();
    },
    anchor: '[data-shot="confirm"]',
    sources: [PROFILE, 'components/VersionsPanel.tsx'],
  }),

  // ---- Chapter 5: Detection rules --------------------------------------------------------
  resourceTab('rules-list', PROFILE_ROUTE, 'detection-rules', PROFILE),
  resourceTab('rule-form-new', PROFILE_ROUTE, 'detection-rules', PROFILE, {
    then: async (page) => {
      await page.locator('[data-shot="definition-add"]').click();
    },
    anchor: `${DRAWER} [data-shot-option="form"]`,
    sources: [PROFILE, 'routes/device-profiles/DefinitionsPanel.tsx', 'routes/device-profiles/DetectionRuleAuthoring.tsx'],
  }),
  resourceTab('rule-canvas', PROFILE_ROUTE, 'detection-rules', PROFILE, {
    then: async (page) => {
      await page.locator('[data-shot="definition-edit"][data-shot-for="bp-early-heat"]').click();
      await page.locator(`${DRAWER} [data-shot="preview-run"]`).waitFor({ timeout: 30_000 });
      // Let the canvas lay its nodes out and the compile badge settle.
      await page.waitForTimeout(1500);
    },
    anchor: `${DRAWER} [data-shot="preview-run"]`,
    sources: [PROFILE, 'routes/device-profiles/DefinitionsPanel.tsx', 'routes/device-profiles/canvas/PreviewPanel.tsx'],
  }),
  resourceTab('rule-replay-preview', PROFILE_ROUTE, 'detection-rules', PROFILE, {
    then: async (page) => {
      await page.locator('[data-shot="definition-edit"][data-shot-for="bp-early-heat"]').click();
      await page.locator(`${DRAWER} [data-shot="preview-run"]`).click();
      await page.waitForTimeout(4000);
      // The panel sits below the canvas in a tall drawer: bring the run (and its trace) into view.
      await page.locator(DRAWER).evaluate((el) => el.scrollTo(0, el.scrollHeight));
      await page.waitForTimeout(500);
    },
    anchor: `${DRAWER} [data-shot="preview-run"]`,
    allowEmpty: true,
    sources: [PROFILE, 'routes/device-profiles/DefinitionsPanel.tsx', 'routes/device-profiles/canvas/PreviewPanel.tsx'],
  }),
  resourceTab('rule-describe', PROFILE_ROUTE, 'detection-rules', PROFILE, {
    then: async (page) => {
      await page.locator('[data-shot="definition-add"]').click();
      await page.locator(`${DRAWER} [data-shot-option="nl"]`).click();
      await page.locator('[data-shot="nl-prompt"]').fill('Raise a warning when the lobby thermostat stays above 28 degrees for ten minutes');
      await page.locator('[data-shot="nl-draft"]').click();
    },
    // This instance does not run ai-inference, so the draft is answered "unavailable".
    anchor: '[data-shot="nl-unavailable"]',
    sources: [PROFILE, 'routes/device-profiles/DefinitionsPanel.tsx', 'routes/device-profiles/DetectionRuleAuthoring.tsx', 'routes/device-profiles/DetectionRuleNLDraft.tsx'],
  }),
  resourceTab('rule-health', PROFILE_ROUTE, 'rule-health', PROFILE, { allowEmpty: true }),

  // ---- Chapter 6: Alarms ---------------------------------------------------------------------
  {
    id: 'alarms-list',
    session: 'tenant',
    route: '/alarms',
    anchor: `${ROWS}`,
    minRows: { selector: ROWS, count: 5 },
  },
  {
    id: 'alarms-filter',
    session: 'tenant',
    route: '/alarms',
    setup: async (page) => {
      await page.locator(`${PAGE} [data-shot="combobox"]`).first().click();
    },
    anchor: '[data-shot="combobox-option"]',
  },
  {
    id: 'alarms-acknowledged',
    session: 'tenant',
    route: '/alarms',
    sources: ['routes/alarms/AlarmsPage.tsx'],
    setup: async (page) => {
      // Acknowledge a live alarm the way an operator does, then filter to the acknowledged ones.
      // (The seed cannot hold one: the engine re-opens an alarm, and clears its acknowledgement,
      // whenever its device crosses the threshold again.)
      await page.locator('[data-shot="alarm-acknowledge"]').first().click();
      await page.waitForTimeout(1500);
      // The third filter is acknowledgement; "true" is its Acknowledged option.
      await page.locator(`${PAGE} [data-shot="combobox"]`).nth(2).click();
      await page.locator('[data-shot="combobox-option"][data-shot-value="true"]').click();
    },
    anchor: ROWS,
    minRows: { selector: ROWS, count: 1 },
  },

  // ---- Approvals ----------------------------------------------------------------------------
  {
    // The bulk change the seed planned and did not start, open for review. Nothing is started.
    id: 'approvals-review',
    session: 'tenant',
    route: '/approvals',
    setup: async (page) => {
      await page.locator('[data-shot="approval-review"]').first().click();
      await page.locator('[data-shot="approval-review"][aria-expanded="true"]').waitFor({ timeout: 30_000 });
      await page.waitForTimeout(2000);
    },
    anchor: '[data-shot="approval-review"][aria-expanded="true"]',
    sources: ['routes/approvals/inbox/InboxPage.tsx'],
  },

  // ---- Chapter 7: Commanding a fleet -----------------------------------------------------------
  {
    id: 'batches-list',
    session: 'tenant',
    route: '/command-batches',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 3 },
  },
  newDrawer('batches-new', '/command-batches', 'routes/command-batches/CommandBatchesPage.tsx'),
  {
    id: 'batch-detail-completed',
    session: 'tenant',
    route: '/command-batches/batch-identify-rooftop',
    anchor: '[data-shot="batch-cancel"]',
    allowEmpty: true,
    sources: ['routes/command-batches/CancelBatchAction.tsx'],
  },
  {
    id: 'batch-detail-refusals',
    session: 'tenant',
    route: '/command-batches/batch-night-setback',
    anchor: '[data-shot="page"] h2',
    allowEmpty: true,
  },
  {
    id: 'batch-detail-cancelled',
    session: 'tenant',
    route: '/command-batches/batch-setpoint-cancelled',
    // Not the Cancel button: it shows only until the page has counted that nothing is left to stop.
    anchor: '[data-shot="batch-retry"]',
    allowEmpty: true,
    sources: ['routes/command-batches/RetryBatchAction.tsx'],
  },
  {
    id: 'batch-cancel-confirm',
    session: 'tenant',
    route: '/command-batches/batch-identify-rooftop',
    setup: async (page) => {
      // The page re-renders as its counts refresh; click through the DOM node, not the pointer.
      await page.locator('[data-shot="batch-cancel"]').first().evaluate((el) => (el as HTMLElement).click());
    },
    anchor: '[data-shot="confirm"]',
    allowEmpty: true,
    sources: ['routes/command-batches/CancelBatchAction.tsx'],
  },

  // ---- Chapter 8: Dashboards (the widgetlab tenant) ---------------------------------------------
  {
    id: 'dashboards-list',
    session: 'widgets',
    route: '/dashboards',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 2 },
  },
  newDrawer('dashboards-new', '/dashboards', 'routes/dashboards/import/DashboardTemplateGallery.tsx', 'widgets'),
  {
    id: 'dashboards-import',
    session: 'widgets',
    route: '/dashboards',
    setup: async (page) => {
      await page.locator('[data-shot="dashboard-import-button"]').click();
    },
    anchor: `${DRAWER}[data-shot-drawer="dashboard-import"]`,
    sources: ['routes/dashboards/DashboardsPage.tsx', 'routes/dashboards/import/DashboardImportDrawer.tsx'],
  },
  {
    id: 'dashboard-view',
    session: 'widgets',
    route: '/dashboards/wl-gallery',
    anchor: '[data-shot="dashboard-edit"]',
    sources: ['routes/dashboards/editor/DashboardWorkspace.tsx'],
  },
  // The gallery further down, one shot per band: the gauge and indicator widgets, the stat
  // cards over the board's time range, the bar and pie charts, and the fleet table.
  galleryBand('dashboard-gauges', 'Thermometer'),
  // The one card on the latest reading rather than an aggregate: it needs the live reading,
  // which can land after the aggregates do.
  galleryBand('dashboard-stat-cards', 'Average temperature', '[data-stat="last"]'),
  galleryBand('dashboard-bar-pie', 'Latest readings'),
  galleryBand('dashboard-fleet-table', 'Sensors in the zone'),
  // The widgets the widgetlab gallery does not carry, from the campuspulse and sitepulse demos.
  // The main, the eight buildings and the part no meter accounts for. The campus board opens full
  // page: the window is taller than the board, so its Exit full page button lies over no widget.
  boardWidget('dashboards-flow-diagram', 'campus', 'cp-water', 'water-balance', CAMPUS_FRAME, { selector: 'g[data-flow]', count: 10 }),
  boardWidget('dashboards-fleet-heat-map', 'campus', 'cp-water', 'water-heat', CAMPUS_FRAME, { selector: 'tbody tr', count: 8 }),
  // Needs the sim started with --play-devices (bringup.sh), and enough time for one round of the
  // haul road. The marker is moved part of the way along the path. Shot at the usual frame: the
  // board is laid out to show the play controls there.
  boardWidget('dashboards-trip-playback', 'site', 'sp-haul-truck', 'sp-trip', { width: 1440, height: 900 }, { selector: '[role="slider"]', count: 1 }, async (page) => {
    const slider = page.locator('[data-widget="sp-trip"] [role="slider"]');
    const size = await slider.boundingBox();
    if (!size) throw new Error('dashboards-trip-playback: the time slider has no size');
    await slider.click({ position: { x: size.width * 0.6, y: size.height / 2 } });
  }),
  {
    id: 'dashboard-edit',
    viewport: { width: 1440, height: 1200 }, // the settings bar and enough of the canvas
    session: 'widgets',
    route: '/dashboards/wl-gallery',
    setup: async (page) => {
      await page.locator('[data-shot="dashboard-edit"]').click();
      await page.locator('[data-shot="dashboard-widget"]').first().waitFor({ timeout: 30_000 });
      await waitForEditReadings(page);
    },
    anchor: '[data-shot="dashboard-add-widget"]',
    sources: ['routes/dashboards/editor/DashboardWorkspace.tsx', 'routes/dashboards/editor/AddWidgetMenu.tsx', 'routes/dashboards/editor/DashboardCanvas.tsx'],
  },
  {
    id: 'dashboard-add-widget',
    session: 'widgets',
    route: '/dashboards/wl-gallery',
    setup: async (page) => {
      await page.locator('[data-shot="dashboard-edit"]').click();
      await waitForEditReadings(page);
      await page.locator('[data-shot="dashboard-add-widget"]').click();
    },
    anchor: '[data-testid="add-widget-group"]',
    sources: ['routes/dashboards/editor/DashboardWorkspace.tsx', 'routes/dashboards/editor/AddWidgetMenu.tsx'],
  },
  {
    id: 'dashboard-widget-config',
    viewport: { width: 1440, height: 1200 }, // the settings bar and enough of the canvas
    session: 'widgets',
    route: '/dashboards/wl-gallery',
    setup: async (page) => {
      await page.locator('[data-shot="dashboard-edit"]').click();
      // The widget body is inert while editing (the frame beneath it owns the pointer), so the
      // click lands on the frame at the body's coordinates.
      await page.locator('[data-shot="dashboard-widget"]').nth(1).click({ force: true });
      await waitForEditReadings(page);
    },
    anchor: '[data-shot="widget-config"]',
    sources: ['routes/dashboards/editor/DashboardWorkspace.tsx', 'routes/dashboards/editor/DashboardCanvas.tsx', 'routes/dashboards/editor/WidgetConfigPanel.tsx'],
  },
  {
    id: 'dashboard-preview',
    session: 'widgets',
    route: '/dashboards/wl-gallery',
    setup: async (page) => {
      await page.locator('[data-shot="dashboard-preview"]').click();
    },
    anchor: '[data-shot="dashboard-preview"][aria-pressed="true"]',
    sources: ['routes/dashboards/editor/DashboardWorkspace.tsx'],
  },
  {
    id: 'dashboard-export',
    session: 'widgets',
    route: '/dashboards/wl-gallery',
    setup: async (page) => {
      await page.locator('[data-shot="dashboard-export"]').click();
    },
    anchor: '[data-shot="dashboard-export"][data-state="open"]',
    sources: ['routes/dashboards/editor/DashboardWorkspace.tsx'],
  },
  {
    id: 'dashboard-history',
    session: 'widgets',
    route: '/dashboards/wl-gallery',
    setup: async (page) => {
      await page.locator('[data-shot="dashboard-history"]').click();
    },
    anchor: '[data-shot="sheet"]',
    pii: true,
    sources: ['routes/dashboards/editor/DashboardWorkspace.tsx', 'routes/dashboards/editor/VersionHistorySheet.tsx'],
  },

  {
    // The hero tenant's own board: its chart marks notes, and the seed wrote two.
    id: 'dashboard-notes',
    session: 'tenant',
    route: '/dashboards/lobby-climate',
    setup: async (page) => {
      await page.waitForTimeout(6000); // chart layout and the notes' first read give no settled signal
    },
    anchor: '[data-shot="dashboard-edit"]',
    sources: ['routes/dashboards/editor/DashboardWorkspace.tsx'],
  },

  // ---- Board reports ------------------------------------------------------------------------
  {
    id: 'board-reports-list',
    session: 'tenant',
    route: '/board-reports',
    anchor: ROWS,
    pii: true,
    minRows: { selector: ROWS, count: 1 },
    sources: ['routes/board-reports/BoardReportsPage.tsx'],
  },
  {
    // Filled in, not saved. The drawer is longer than the default frame.
    ...newDrawer('board-report-new', '/board-reports', 'routes/board-reports/BoardReportsPage.tsx'),
    viewport: { width: 1440, height: 1240 },
    setup: async (page) => {
      await page.locator('[data-shot="new-button"]').click();
      await page.locator('#br-name').fill('Lobby climate, monthly');
      await page.locator('#br-dashboard').click();
      await page.locator('[data-shot="combobox-option"][data-shot-value="lobby-climate"]').click();
      await page.locator('#br-channel').click();
      await page.locator('[data-shot="combobox-option"][data-shot-value="facilities-mail"]').click();
      await page.locator(DRAWER).evaluate((el) => el.scrollTo(0, 0));
    },
  },

  // ---- Setting up a solution ----------------------------------------------------------------
  {
    id: 'solution-setup-choose',
    session: 'tenant',
    route: '/solution-setup',
    anchor: '[data-shot="solution-template"]',
    sources: ['routes/solution-setup/SolutionSetupPage.tsx'],
  },
  {
    // The cold room template, tested. Approve is not chosen, so nothing is created.
    id: 'solution-setup-review',
    session: 'tenant',
    route: '/solution-setup',
    setup: async (page) => {
      await page.locator('[data-shot="solution-template"]').first().click();
      await page.waitForTimeout(2000); // the ID is derived from the template's name and checked
      await page.locator('[data-shot="solution-review"]').click();
      await page.locator('[data-shot="solution-review"]').waitFor({ state: 'detached', timeout: 60_000 });
    },
    anchor: PAGE,
    sources: ['routes/solution-setup/SolutionSetupPage.tsx'],
  },

  // ---- Chapter 9: Assets, customers and areas ----------------------------------------------------
  {
    id: 'assets-list',
    session: 'tenant',
    route: '/assets',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 3 },
  },
  newDrawer('assets-new', '/assets', 'components/registry/ResourceListPage.tsx'),
  resourceTab('asset-detail-basic', '/assets/bp-hvac-01', 'basic', 'components/registry/ResourceDetailPage.tsx', { spa: true }),
  resourceTab('asset-detail-hierarchy', '/assets/bp-hvac-01', 'hierarchy', 'routes/assets/resource.tsx', { spa: true, allowEmpty: true }),
  resourceTab('asset-detail-devices', '/assets/bp-hvac-01', 'devices', 'routes/assets/resource.tsx', { spa: true, allowEmpty: true }),
  resourceTab('asset-type-properties', '/asset-types/bp-hvac', 'properties', 'routes/asset-types/resource.tsx', { allowEmpty: true }),
  resourceTab('asset-type-versions', '/asset-types/bp-hvac', 'versions', 'routes/asset-types/resource.tsx', { allowEmpty: true }),
  {
    id: 'customers-list',
    session: 'tenant',
    route: '/customers',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 1 },
  },
  resourceTab('customer-detail-facets', '/customers/bp-acme', 'facets', 'routes/customers/resource.tsx', { allowEmpty: true }),
  {
    id: 'areas-list',
    viewport: { width: 1440, height: 1240 }, // with the Areas menu, which the text points at
    session: 'tenant',
    route: '/areas',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 3 },
  },
  resourceTab('area-detail-facets', '/areas/bp-bldg-01', 'facets', 'routes/areas/resource.tsx', { allowEmpty: true }),
  {
    id: 'device-groups-list',
    session: 'tenant',
    route: '/device-groups',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 1 },
  },
  {
    id: 'area-types-list',
    session: 'tenant',
    route: '/area-types',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 1 },
  },

  // ---- Chapter 10: Geofences -----------------------------------------------------------------------
  {
    id: 'geofences-list',
    session: 'tenant',
    route: '/geofences',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 1 },
  },
  {
    id: 'geofence-detail',
    session: 'tenant',
    route: '/geofences/acme-campus',
    tiles: true,
    anchor: '[data-testid="fence-map"]',
    sources: ['routes/geofences/FenceMap.tsx'],
  },
  resourceTab('geofence-history', '/geofences/acme-campus', 'history', 'routes/geofences/resource.tsx', { allowEmpty: true, tiles: true }),
  // Taller than the default frame: the Spanish labels wrap the boundary editor's buttons, which
  // pushed the bottom of the drawer out of a 900-pixel frame.
  { ...newDrawer('geofences-new', '/geofences', 'components/registry/ResourceListPage.tsx'), viewport: { width: 1440, height: 1120 } },

  {
    // A box typed in metres of the seed's local frame; the outline appears on the map. Not saved.
    ...newDrawer('geofences-new-box', '/geofences', 'components/registry/ResourceListPage.tsx'),
    viewport: { width: 1440, height: 1240 },
    tiles: true,
    setup: async (page) => {
      await page.locator('[data-shot="new-button"]').click();
      await page.locator('#gf-name').fill('Loading bay 2');
      await page.locator(`${DRAWER} [data-shot-option]`).nth(1).click(); // in order: drawn on the map, a box, any zone kinds
      await page.locator('#gf-box-frame').click();
      await page.locator('[data-shot="combobox-option"][data-shot-value="loading-dock"]').click();
      for (const [key, value] of [['x', '12'], ['y', '20'], ['z', '2'], ['heading', '0'], ['depth', '18'], ['width', '10'], ['height', '4']]) {
        await page.locator(`#gf-box-${key}`).fill(value);
      }
      await page.locator('[data-testid="fence-map"]').waitFor({ timeout: 30_000 });
      await page.waitForTimeout(3000); // tiles
    },
    sources: ['components/registry/ResourceListPage.tsx', 'routes/geofences/GeoFenceForm.tsx', 'routes/geofences/FenceMap.tsx'],
  },
  resourceTab('local-frame-revisions', '/local-frames/loading-dock', 'revisions', 'routes/local-frames/resource.tsx'),

  // ---- Chapter 11: Groups, facets and Browse ---------------------------------------------------------
  {
    id: 'facets-list',
    session: 'tenant',
    route: '/facets',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 2 },
  },
  newDrawer('facets-new', '/facets', 'routes/facets/FacetKeysPage.tsx'),
  {
    id: 'browse-filter',
    session: 'tenant',
    route: '/browse',
    setup: async (page) => {
      // Zone is "any of": operator "is", then the rooftop value.
      await page.locator('[data-shot="facet-axis"][data-shot-for="zone"] [data-shot="facet-operator"] [data-shot="combobox"]').click();
      await page.locator('[data-shot="combobox-option"][data-shot-value="eq"]').click();
      await page.locator('[data-shot="facet-axis"][data-shot-for="zone"] [data-shot="facet-value"] [data-shot="combobox"]').click();
      await page.locator('[data-shot="combobox-option"][data-shot-value="rooftop"]').click();
      await page.keyboard.press('Escape');
      await page.locator('[data-shot="save-group-button"]').waitFor({ timeout: 30_000 });
    },
    anchor: '[data-shot="save-group-button"]',
    sources: ['routes/browse/BrowsePage.tsx'],
  },
  {
    id: 'browse-save-group',
    session: 'tenant',
    route: '/browse',
    setup: async (page) => {
      await page.locator('[data-shot="facet-axis"][data-shot-for="zone"] [data-shot="facet-operator"] [data-shot="combobox"]').click();
      await page.locator('[data-shot="combobox-option"][data-shot-value="eq"]').click();
      await page.locator('[data-shot="facet-axis"][data-shot-for="zone"] [data-shot="facet-value"] [data-shot="combobox"]').click();
      await page.locator('[data-shot="combobox-option"][data-shot-value="offices"]').click();
      await page.keyboard.press('Escape');
      await page.locator('[data-shot="save-group-button"]').click();
    },
    anchor: `${DRAWER}[data-shot-drawer="save-dynamic-group"]`,
    sources: ['routes/browse/BrowsePage.tsx'],
  },

  // ---- Connect: trust anchors and inbound integrations ------------------------------------------------
  {
    id: 'trust-anchors-list',
    session: 'tenant',
    route: '/trust-anchors',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 1 },
    sources: ['routes/trust-anchors/TrustAnchorsPage.tsx'],
  },
  {
    id: 'integration-detail',
    session: 'tenant',
    route: '/integrations/chirpstack-eu868',
    setup: async (page) => {
      // The endpoint's address follows the browser's. A capture on a kind cluster that publishes
      // another port than 80 must not put that port in the guide.
      await page.waitForFunction(() => [...document.querySelectorAll('input')].some((i) => i.value.includes('/api/integrations/')));
      await page.evaluate(() => {
        for (const i of document.querySelectorAll('input')) i.value = i.value.replace(/\/\/localhost:\d+\//, '//localhost/');
      });
    },
    anchor: PAGE,
    sources: ['routes/integrations/IntegrationDetailPage.tsx'],
  },
  // ---- Chapter 12: Connectors ------------------------------------------------------------------------
  {
    id: 'connectors-list',
    session: 'tenant',
    route: '/connectors',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 1 },
  },
  newDrawer('connectors-new', '/connectors', 'routes/connectors/ConnectorsPage.tsx'),
  {
    id: 'connector-config',
    session: 'tenant',
    route: '/connectors/facilities-broker',
    anchor: '[data-shot-tab="config"][data-state="active"]',
    sources: ['routes/connectors/ConnectorDetailPage.tsx'],
  },
  {
    id: 'connector-versions',
    session: 'tenant',
    route: '/connectors/facilities-broker',
    setup: async (page) => {
      await page.locator('[data-shot-tab="versions"]').click();
    },
    anchor: '[data-shot-tab="versions"][data-state="active"]',
    pii: true,
    sources: ['routes/connectors/ConnectorDetailPage.tsx', 'routes/connectors/ConnectorVersionsPanel.tsx'],
  },

  // ---- Chapter 13: Audit ----------------------------------------------------------------------------------
  {
    id: 'audit-journal',
    session: 'tenant',
    route: '/audit',
    setup: async (page) => {
      // The simulator's alarm churn would fill the journal, and the guide's own runs add UPDATE rows
      // (a rotated password, an acknowledged alarm). So show what the operator's identity CREATED:
      // the seed's own work, which no capture run changes. The address typed here is substituted
      // with the persona (data-shot-pii).
      await page.locator('[data-shot="audit-actor"]').fill(`${process.env.GUIDE_SIM ?? 'acme'}@sim.devicechain.local`);
      await pick(page, PAGE, 'create');
      await page.waitForTimeout(1500);
    },
    anchor: ROWS,
    pii: true,
    sources: ['routes/audit/AuditPage.tsx'],
    minRows: { selector: ROWS, count: 5 },
  },
  {
    id: 'audit-filter',
    session: 'tenant',
    route: '/audit',
    setup: async (page) => {
      await page.locator(`${PAGE} [data-shot="combobox"]`).first().click();
    },
    anchor: '[data-shot="combobox-option"]',
  },

  // ---- Chapter 14: Tenant settings ----------------------------------------------------------------------------
  { id: 'settings-branding', session: 'tenant', route: '/branding', anchor: PAGE },
  { id: 'settings-basemap', session: 'tenant', route: '/basemap', anchor: PAGE },
  { id: 'settings-locale', session: 'tenant', route: '/locale', anchor: PAGE },

  // ---- Chapter 16: Over-the-air updates ------------------------------------------------------------------------
  // The seed declares three thermostat firmware images (2.3.1 signed and retired, 2.4.0 signed,
  // 2.5.0-rc.1 unverified), registers an active Ed25519 release signer and a revoked P-256 one,
  // and assigns 2.4.0 to the lobby thermostat. The thermostats never report update progress,
  // so that assignment stays where the platform put it.
  {
    id: 'updates-artifacts-list',
    session: 'tenant',
    route: '/updates/artifacts',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 3 },
  },
  newDrawerShot('updates-artifact-new', '/updates/artifacts', 'artifact-new', 'routes/updates/ArtifactsPage.tsx'),
  {
    // A signed artifact: details, its trust, the registered signers and the add-signature form.
    id: 'updates-artifact-signed',
    session: 'tenant',
    route: '/updates/artifacts/thermostat-fw-2-4-0',
    anchor: `${PAGE} table tbody tr`,
    minRows: { selector: `${PAGE} table tbody tr`, count: 1 },
  },
  {
    id: 'updates-artifact-signatures',
    session: 'tenant',
    route: '/updates/artifacts/thermostat-fw-2-4-0',
    setup: async (page) => {
      // The signatures panel sits below the details: bring it into the middle of the frame.
      await page.locator(`${PAGE} table`).last().waitFor({ timeout: 30_000 });
      await page.locator(`${PAGE} table`).last().evaluate((el) => el.scrollIntoView({ block: 'center' }));
    },
    anchor: `${PAGE} table tbody tr`,
    minRows: { selector: `${PAGE} table tbody tr`, count: 1 },
  },
  {
    id: 'updates-artifact-unverified',
    session: 'tenant',
    route: '/updates/artifacts/thermostat-fw-2-5-0-rc1',
    anchor: '[data-testid="unverified-notice"]',
    sources: ['routes/updates/ArtifactDetailPage.tsx'],
  },
  {
    id: 'updates-signers-list',
    session: 'tenant',
    route: '/updates/signers',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 2 },
  },
  newDrawerShot('updates-signer-register', '/updates/signers', 'signer-register', 'routes/updates/SignersPage.tsx'),
  {
    id: 'updates-signer-revoke',
    session: 'tenant',
    route: '/updates/signers',
    setup: async (page) => {
      // Opens the confirmation and stops there: nothing is revoked.
      await page.locator('[data-shot="signer-revoke"]').first().click();
    },
    anchor: '[data-shot="confirm"]',
    sources: ['routes/updates/SignersPage.tsx'],
  },
  {
    // A canary group and a share of the rest. Filled in, not created.
    ...newDrawerShot('updates-rollout-new', '/updates/rollouts', 'rollout-new', 'routes/updates/RolloutsPage.tsx'),
    allowEmpty: true, // no rollout exists yet, so the list behind the drawer is empty
    viewport: { width: 1440, height: 1500 },
    setup: async (page) => {
      await page.locator('[data-shot="new-button"]').click();
      await page.locator('#rollout-token').fill('thermostats-2-4-0');
      await page.locator('#rollout-name').fill('Thermostat firmware 2.4.0');
      await page.locator('#rollout-artifact').click();
      await page.locator('[data-shot="combobox-option"][data-shot-value="thermostat-fw-2-4-0"]').click();
      await page.locator('#rollout-group').click();
      await page.locator('[data-shot="combobox-option"]').first().click();
      await page.locator('[data-shot="rollout-staged"]').click();
    },
    sources: ['routes/updates/RolloutsPage.tsx', 'routes/updates/NewRolloutForm.tsx'],
  },
  deviceTab('updates-device-tab', 'bp-therm-001', 'updates', {
    viewport: { width: 1440, height: 1240 },
    then: async (page) => {
      await page.locator(`${PAGE} table tbody tr`).first().waitFor({ timeout: 30_000 });
    },
    sources: [DEVICE_DETAIL, 'routes/devices/DeviceUpdatesPanel.tsx'],
  }),

  // ---- Chapter 15: Administering the instance (the superuser's /admin console) -----------------------------------
  // The seed (seedAdmin) adds a Pilot tier and a colour on every tier, three people with memberships
  // in the hero tenant (one disabled), a tenant role, a Google Workspace connection serving the hero
  // tenant, and a throwaway tenant (harbor-view-pilot) that it DELETES, so the deletion screens have a
  // subject. The hero tenant's own deletion stops at the confirmation. AI providers and AI packaging
  // are not here: the guide instance does not run ai-inference, which console-area-unavailable shows.
  {
    id: 'admin-tenants',
    session: 'superuser',
    route: '/admin/tenants',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 2 },
  },
  // A new tenant's form has no tabs until it exists.
  { id: 'admin-tenant-new', session: 'superuser', route: '/admin/tenants/new', anchor: `${PAGE} input` },
  adminTab('admin-tenant-basic', `/admin/tenants/${HERO_TENANT}`, 'basic', TENANT_FORM),
  adminTab('admin-tenant-settings', `/admin/tenants/${HERO_TENANT}`, 'settings', TENANT_FORM),
  adminTab('admin-tenant-effective', `/admin/tenants/${HERO_TENANT}`, 'effective', TENANT_FORM),
  {
    // Opens the confirmation and stops there: the hero tenant is never deleted.
    id: 'admin-tenant-delete-confirm',
    session: 'superuser',
    route: `/admin/tenants/${HERO_TENANT}`,
    setup: async (page) => {
      await page.locator('[data-shot="tenant-delete"]').click();
    },
    anchor: '[data-shot="confirm"]',
    sources: [TENANT_DETAIL],
  },
  // The throwaway tenant, mid-deletion: its page loses the live-tenant actions and gains a Deletion
  // tab. Empty is allowed: the purge coordinator writes its record up to a minute after the delete.
  adminTab('admin-tenant-deletion', `/admin/tenants/${THROWAWAY_TENANT}`, 'deletion', TENANT_FORM, { allowEmpty: true }),
  {
    id: 'admin-deletions',
    session: 'superuser',
    route: '/admin/deletions',
    anchor: PAGE,
    allowEmpty: true,
  },
  {
    id: 'admin-tiers',
    session: 'superuser',
    route: '/admin/tiers',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 4 },
  },
  adminTab('admin-tier-basic', '/admin/tiers/pilot', 'basic', TIER_FORM),
  adminTab('admin-tier-settings', '/admin/tiers/pilot', 'settings', TIER_FORM),
  {
    id: 'admin-identities',
    session: 'superuser',
    route: '/admin/identities',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 5 },
  },
  {
    id: 'admin-identity-detail',
    session: 'superuser',
    route: '/admin/identities/maria.chen%40acme-properties.example',
    anchor: `${PAGE} h2`,
  },
  { id: 'admin-identity-new', session: 'superuser', route: '/admin/identities/new', anchor: `${PAGE} input` },
  {
    id: 'admin-roles',
    session: 'superuser',
    route: '/admin/roles',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 4 },
  },
  { id: 'admin-role-detail', session: 'superuser', route: '/admin/roles/tenant/facilities-viewer', anchor: `${PAGE} input` },
  {
    id: 'admin-identity-providers',
    session: 'superuser',
    route: '/admin/identity-providers',
    anchor: ROWS,
    minRows: { selector: ROWS, count: 1 },
    // The page's second panel, link requests, is empty: nobody has been refused for want of a link.
    allowEmpty: true,
  },
  {
    ...newDrawerShot('admin-identity-provider-new', '/admin/identity-providers', 'identity-provider-new', 'routes/admin/identity-providers/IdentityProvidersPage.tsx', 'superuser'),
    allowEmpty: true,
  },
  adminTab('admin-identity-provider-discovery', `/admin/identity-providers/${IDP}`, 'discovery', IDP_DETAIL),
  adminTab('admin-identity-provider-settings', `/admin/identity-providers/${IDP}`, 'settings', IDP_DETAIL),
  adminTab('admin-identity-provider-tenants', `/admin/identity-providers/${IDP}`, 'tenants', IDP_DETAIL),
  adminTab('admin-identity-provider-domains', `/admin/identity-providers/${IDP}`, 'domains', IDP_DETAIL),
  {
    // The superuser's own administration: the seed's tier, role, people, connection and deletion.
    // Unfiltered, the journal is all sign-ins (every capture signs in) and the deletion sweep's rows.
    id: 'admin-audit',
    session: 'superuser',
    route: '/admin/audit',
    setup: async (page) => {
      await page.locator('[data-shot="admin-audit-actor"]').fill('superuser@devicechain.local');
      await page.locator(`${PAGE} [data-shot="combobox"]`).nth(1).click();
      await page.locator('[data-shot="combobox-option"][data-shot-value="mutation"]').click();
      await page.waitForTimeout(1500);
    },
    anchor: ROWS,
    minRows: { selector: ROWS, count: 5 },
    sources: ['routes/admin/AuditPage.tsx'],
  },
  // Settings tabs are keyed by the setting's key, which each editor declares (`key: '...'`).
  adminTab('admin-settings', '/admin/settings', 'branding.default', 'routes/admin/settings/BrandingDefaultEditor.tsx'),
  adminTab('admin-settings-token-masks', '/admin/settings', 'entity.token_masks', 'routes/admin/settings/TokenMasksEditor.tsx'),

  // ---- Chapter 17: Viewing dashboards in /dash ----------------------------------------------------------------------
  // The viewer the instance serves at /dash/, signed in as the widgetlab tenant's admin through its
  // own form (session `dash`). It holds its session in memory only, so every shot signs in again.
  // Its anchors live in frontend/apps/dashboard/src (app: 'dash').
  {
    // The real form, nothing signed in. Only the address is typed: the password field stays empty.
    id: 'dash-signin',
    session: 'none',
    app: 'dash',
    route: '/dash/',
    setup: async (page) => {
      await page.locator('[data-shot="dash-email"]').fill('sam.rivera@widgetlab.example');
    },
    anchor: '[data-shot="dash-signin"]',
    sources: ['App.tsx'],
  },
  {
    id: 'dash-load',
    session: 'dash',
    app: 'dash',
    route: '/dash/',
    setup: async (page) => {
      await page.locator('[data-shot="dash-token"]').fill(DASH_BOARD);
    },
    anchor: '[data-shot="dash-load-published"]:not([disabled])',
    sources: ['App.tsx'],
  },
  {
    // Loaded by token through the form, the way a viewer first meets a board.
    id: 'dash-view',
    session: 'dash',
    app: 'dash',
    route: '/dash/',
    setup: async (page) => {
      await page.locator('[data-shot="dash-token"]').fill(DASH_BOARD);
      await page.locator('[data-shot="dash-load-published"]').click();
      await page.locator('[data-shot="dash-view"]').waitFor({ timeout: 30_000 });
      await page.waitForTimeout(4000); // chart layout: ECharts gives no settled signal
    },
    anchor: '[data-shot="dash-theme-toggle"]',
    sources: ['App.tsx'],
  },
  {
    // A deep link opens the board straight after sign-in; kiosk=1 drops the header for a wall display.
    id: 'dash-kiosk',
    session: 'dash',
    app: 'dash',
    route: `/dash/?dashboard=${DASH_BOARD}&kiosk=1`,
    setup: async (page) => {
      await page.locator('[data-shot="dash-view"]').waitFor({ timeout: 30_000 });
      await page.waitForTimeout(4000);
    },
    anchor: '[data-shot="dash-view"]',
    sources: ['App.tsx'],
  },
  {
    // The viewer's own theme toggle, switched to dark: the one deliberately dark shot in the guide.
    id: 'dash-dark',
    session: 'dash',
    app: 'dash',
    route: `/dash/?dashboard=${DASH_BOARD}`,
    setup: async (page) => {
      await page.locator('[data-shot="dash-theme-toggle"]').click();
      await page.waitForTimeout(4000);
    },
    anchor: 'html.dark [data-shot="dash-view"]',
    sources: ['App.tsx'],
  },

  // The whole campus water board: the flow diagram, the heat map and the table together.
  {
    id: 'dashboards-campus-water',
    session: 'campus',
    route: '/dashboards/cp-water',
    viewport: { width: 1440, height: 1600 },
    setup: async (page) => {
      await page.locator('[data-widget="water-balance"] g[data-flow]').nth(9).waitFor({ state: 'attached', timeout: 60_000 });
      await page.locator('[data-widget="water-heat"] tbody tr').nth(7).waitFor({ state: 'attached', timeout: 60_000 });
      await page.waitForTimeout(6000); // the drawings settle with no signal of their own
    },
    // No clip: the board takes the whole window (its full-page layout), so the viewport is the board.
    anchor: '[data-shot="dashboard-edit"]',
    sources: ['routes/dashboards/editor/DashboardWorkspace.tsx'],
  },

  // ---- Features that are off by default: seed-features.ts, tenant `hq` ----------------------------
  {
    id: 'buildings-plan',
    session: 'hq',
    route: '/buildings/northwind-hq',
    viewport: { width: 1440, height: 1000 },
    setup: async (page) => {
      await page.locator('[data-shot-option="stack"]').waitFor({ timeout: 30_000 });
      await page.waitForTimeout(6000); // the floor picture and the readings
    },
    anchor: '[data-shot-option="stack"]',
    sources: ['routes/buildings/stack/PlanViews.tsx'],
  },
  {
    id: 'buildings-stacked',
    session: 'hq',
    route: '/buildings/northwind-hq',
    viewport: { width: 1440, height: 1000 },
    setup: async (page) => {
      await page.locator('[data-shot-option="stack"]').click();
      await page.waitForTimeout(8000); // the scene loads, then the readings
    },
    anchor: '[data-shot-option="stack"]',
    sources: ['routes/buildings/stack/PlanViews.tsx'],
  },
  {
    id: 'buildings-equipment',
    session: 'hq',
    route: '/buildings/northwind-hq/edit',
    viewport: { width: 1440, height: 1100 },
    setup: async (page) => {
      await page.locator('[data-shot-tab="equipment"]').click();
      await page.waitForTimeout(5000);
    },
    anchor: '[data-shot-tab="equipment"]',
    sources: ['routes/buildings/BuildingEditorPage.tsx', 'components/ui/tabs.tsx'],
  },
  {
    // The file is the one seed-features.ts exported from the thermostat profile. Nothing is added.
    id: 'solution-import-compare',
    session: 'hq',
    route: '/solution-setup/import',
    viewport: { width: 1440, height: 2300 },
    setup: async (page) => {
      await page.locator('[data-shot="page"] input[type="file"]').setInputFiles('.run/comfort-alarms.json');
      await page.locator('[data-shot="page"] [data-shot="combobox"]').first().click();
      await page.locator('[data-shot="combobox-option"][data-shot-value="rtu-profile"]').click();
      await page.waitForTimeout(3000); // the readings of the file are matched to the profile's
      await page.locator('[data-shot="page"] button').last().click();
      await page.locator('li[data-testid]').nth(1).waitFor({ timeout: 60_000 });
      await page.waitForTimeout(2000);
    },
    anchor: '[data-shot="page"]',
    clip: '[data-shot="page"]',
  },
  {
    // Typed and tried, never saved.
    ...resourceTab('profile-formula-average', PROFILE_ROUTE, 'metrics', PROFILE, {
      then: async (page) => {
        await page.locator('[data-shot="definition-add"]').click();
        await page.locator('[data-shot="drawer"] [data-shot-option="calculated"]').click();
        await page.locator('#m-key').fill('temperature_15m');
        await page.locator('#m-name').fill('Temperature, 15-minute average');
        await page.locator('#m-unit').fill('Cel');
        await page.locator('#m-expression').fill('window.avg(temperature, "15m")');
        await page.locator('#m-history-device').fill('bp-therm-001');
        await page.locator('[data-testid="formula-history"] button').last().click();
        await page.locator('[data-testid="formula-history-result"]').waitFor({ timeout: 60_000 });
        await page.locator('[data-testid="formula-history-result"]').scrollIntoViewIfNeeded();
      },
      anchor: '[data-testid="formula-history-result"]',
      sources: [PROFILE, 'routes/device-profiles/DefinitionsPanel.tsx', 'routes/device-profiles/DefinitionForms.tsx', 'routes/device-profiles/FormulaHistory.tsx'],
    }),
    session: 'hq',
    viewport: { width: 1440, height: 1500 },
  },
  {
    id: 'outcome-intent-trial',
    session: 'hq',
    route: '/outcome-intents/ahu-201-supply-air',
    viewport: { width: 1440, height: 1500 },
    setup: async (page) => {
      await page.waitForTimeout(3000);
    },
    anchor: '[data-shot="page"]',
    clip: '[data-shot="page"]',
  },
  {
    id: 'geofences-heat-map',
    session: 'hq',
    route: '/geofences/loading-yard',
    viewport: { width: 1440, height: 1700 },
    setup: async (page) => {
      await page.locator('[data-shot-tab="heat"]').click();
      for (const device of ['forklift-1', 'forklift-2', 'forklift-3']) {
        await page.locator('#heat-device').click();
        await page.locator(`[data-shot="combobox-option"][data-shot-value="${device}"]`).click();
      }
      await page.locator('xpath=//*[@id="heat-cell"]/following::button[1]').click();
      await page.locator('[data-testid="heat-result"]').waitFor({ timeout: 60_000 });
      await page.waitForTimeout(2000);
    },
    anchor: '[data-testid="heat-result"]',
    clip: '[data-shot="page"]',
    sources: ['routes/geofences/resource.tsx', 'routes/geofences/zones/HeatResult.tsx'],
  },
];
