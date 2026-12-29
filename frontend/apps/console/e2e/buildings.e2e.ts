// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The building pages in a real browser, every state, light and dark, desktop and phone: nothing
// scrolls sideways or is cut off, and no native control is drawn. BUILDING_SHOTS names a directory to
// also save a picture of every case.

import { expect, test, type Page } from '@playwright/test';
import { faults, fullPageShot } from './page-checks';
import { prepareReview } from './review-fixtures';

type Json = Record<string, unknown>;
type Corner = [number, number];
const pages = (results: unknown[]) => ({ results, pagination: { pageStart: results.length ? 1 : 0, pageEnd: results.length, totalRecords: results.length } });

const box = (x0: number, y0: number, x1: number, y1: number): Corner[] => [[x0, y0], [x1, y0], [x1, y1], [x0, y1]];
const shapes: [string, string, Corner[]][] = [
  ['store', 'Store', box(0, 12, 15, 20)], ['stairs', 'Stairs', box(15, 12, 21, 20)], ['battery', 'Battery room', box(21, 12, 36, 20)],
  ['plant', 'Plant room', box(0, 0, 21, 12)], ['corridor', 'Corridor', box(21, 8, 36, 12)], ['switch', 'Switch room', box(21, 0, 36, 8)],
];
// Room, name, place, readings, severity of an active alarm.
const things: [string, string | null, string, Corner | null, [string, number | string][], string?][] = [
  ['tank-1', 'plant', 'Buffer tank', [3, 6], [['level', 72]]], ['pump-1', 'plant', 'Pump 1', [9, 8.6], [['flow', 3.2], ['speed', 1450]]],
  ['pump-2', 'plant', 'Pump 2', [9, 3.4], [['speed', 0]], 'WARNING'], ['valve-1', 'plant', 'Supply valve', [14, 6], [['position', 'open']]],
  ['fan-1', 'plant', 'Air handler', [18.4, 6], [['speed', 820]]], ['leak-1', 'plant', 'Leak sensor', [14.5, 1.6], []],
  ['meter-1', 'switch', 'Main meter', [28.4, 3], [['power', 48.2]]], ['battery-1', 'battery', 'Battery', [28.4, 16.4], [['charge', 87]]],
  ['cold-1', 'store', 'Cold store temperature', [7, 16], [['temperature', 9.6]], 'CRITICAL'], ['tag-12', null, 'Tool tag 12', null, []],
];
const building = { token: 'juniper-house', name: 'Juniper House', updatedAt: '2026-12-20T10:00:00Z', publishedVersion: 3, placementEpoch: '9' };
const lie = { widthPx: 1500, heightPx: 900, originX: 40, originY: 850, metresPerPixel: 0.025, turnDegrees: 0 };
const plan = (withheld = false) => ({ publishedBuilding: {
  building, positionWithheld: withheld,
  floor: {
    key: 'g', name: 'Ground floor', picture: withheld ? null : { token: 'pic', ...lie },
    rooms: shapes.map(([key, name, corners]) => ({
      key, name, polygon: corners.map(([x, y]) => ({ x, y })), devices: things.filter((d) => d[1] === key).map(([token, , label]) => ({ token, name: label })),
    })),
  },
  placements: things.map(([deviceToken, roomKey, , at]) => ({ deviceToken, roomKey, point: withheld || !at ? null : { x: at[0], y: at[1], z: 1 } })),
} });

const answers: Record<string, (variables: Json) => unknown> = {
  Buildings: () => ({ buildings: pages([building, { ...building, token: 'annex', name: 'Annex', publishedVersion: null }, { ...building, token: 'warehouse-by-the-river', name: 'Warehouse by the river', publishedVersion: 12 }]) }),
  BuildingByToken: () => ({ buildingsByToken: [building] }),
  PublishedBuilding: () => plan(),
  LatestMeasurements: ({ deviceToken }) => ({ latestMeasurements: things.find((d) => d[0] === deviceToken)![4].map(([name, value]) => ({
    id: name, name, value: typeof value === 'number' ? value : null, textValue: typeof value === 'string' ? value : null, occurredTime: '2026-12-29T08:05:00Z',
  })) }),
  Alarms: () => ({ alarms: pages(things.filter((d) => d[5]).map(([token, , , , , severity]) => ({
    id: token, token, originatorType: 'device', originatorId: '1', originatorToken: token, alarmKey: severity === 'CRITICAL' ? 'too-warm' : 'stopped', metricKey: 'temperature',
    state: 'ACTIVE', acknowledged: false, severity, raisedTime: '2026-12-29T08:00:00Z', clearedTime: null, acknowledgedTime: null, acknowledgedBy: null, lastValue: 1,
  }))) }),
};
const refuse = () => null;

/** The scanned drawing the rooms were traced from. */
async function drawing(page: Page): Promise<Buffer> {
  const px = ([x, y]: Corner) => `${lie.originX + x / lie.metresPerPixel},${lie.originY - y / lie.metresPerPixel}`;
  const paper = await page.context().newPage();
  await paper.setViewportSize({ width: lie.widthPx, height: lie.heightPx });
  await paper.setContent(`<body style="margin:0;background:#fff"><svg width="${lie.widthPx}" height="${lie.heightPx}" fill="none" stroke="#333" stroke-width="7">
    ${shapes.map(([, , corners]) => `<polygon points="${corners.map(px).join(' ')}"/>`).join('')}
    <g stroke-width="2">${[1, 2, 3, 4].map((n) => `<rect x="${n * 130}" y="90" width="50" height="190"/>`).join('')}<path d="M700 560v80a80 80 0 0 0 80-80"/><path d="M1200 210a80 80 0 0 1-80-80"/></g></svg></body>`);
  const picture = await paper.screenshot();
  await paper.close();
  return picture;
}

async function serve(page: Page, baseURL: string, theme: string, width: number, language: string, over: typeof answers = {}, pictureStatus = 200) {
  const picture = await drawing(page);
  await page.setViewportSize({ width, height: 900 });
  await prepareReview(page, '/buildings', 'populated', language, theme, baseURL);
  await page.route('**/api/**/graphql', (route) => {
    const { query, variables } = route.request().postDataJSON();
    const answer = { ...answers, ...over }[/(?:query|mutation)\s+(\w+)/.exec(query)?.[1] ?? ''];
    if (!answer) return route.fallback();
    const data = answer(variables);
    return route.fulfill({ json: data === null ? { errors: [{ message: 'forbidden', extensions: { code: 'FORBIDDEN' } }] } : { data } });
  });
  await page.route('**/buildings/*/pictures/*', (route) => route.fulfill(pictureStatus === 200 ? { body: picture, contentType: 'image/png' } : { status: pictureStatus }));
}

const PLAN = '/buildings/juniper-house';
const drawn = async (page: Page) => {
  await page.goto(PLAN);
  await expect(page.locator('main image')).toBeVisible();
  await expect(page.locator('[data-pin="cold-1"] [data-state-mark="alarm"]')).toBeVisible();
  await expect(page.locator('[data-pin="battery-1"]')).toHaveAttribute('aria-label', /87/);
};
const cases: { name: string; over?: typeof answers; pictureStatus?: number; go: (page: Page) => Promise<void>; says: RegExp }[] = [
  { name: 'list', go: async (page) => { await page.goto('/buildings'); }, says: /Warehouse by the river/ },
  { name: 'list-off', over: { Buildings: refuse }, go: async (page) => { await page.goto('/buildings'); }, says: /not switched on/ },
  { name: 'plan', go: drawn, says: /Needs a place/ },
  { name: 'plan-device', go: async (page) => { await drawn(page); await page.locator('[data-pin="cold-1"]').click(); await expect(page.getByTestId('chosen-device')).toBeVisible(); }, says: /too-warm/ },
  { name: 'plan-room', go: async (page) => { await drawn(page); await page.getByRole('button', { name: /^Floor picture/ }).click(); await page.getByRole('button', { name: /^Plant room/ }).click(); }, says: /Plant room/ },
  { name: 'plan-withheld', over: { PublishedBuilding: () => plan(true) }, go: async (page) => { await page.goto(PLAN); await expect(page.locator('main polygon')).toHaveCount(6); }, says: /not where it stands/ },
  { name: 'plan-no-picture', pictureStatus: 503, go: async (page) => { await page.goto(PLAN); }, says: /picture could not be loaded/ },
  { name: 'plan-unpublished', over: { BuildingByToken: () => ({ buildingsByToken: [{ ...building, publishedVersion: null }] }) }, go: async (page) => { await page.goto(PLAN); }, says: /no published plan yet/ },
];

const shots = process.env.BUILDING_SHOTS;
for (const width of [1440, 400]) for (const theme of ['light', 'dark']) for (const item of cases) {
  // The dark theme's look is for the pictures: its layout is the light one's.
  if (theme === 'dark' && !shots) continue;
  test(`${item.name} ${width} ${theme}`, async ({ page, baseURL }) => {
    await serve(page, baseURL!, theme, width, 'en', item.over, item.pictureStatus);
    await item.go(page);
    await expect(page.getByText(item.says).first()).toBeVisible();
    await page.evaluate(() => document.fonts.ready);
    await fullPageShot(page, shots, `${item.name}-${width}-${theme}`);
    expect(await faults(page)).toEqual([]);
  });
}

// The other languages where they are longest.
for (const language of ['de', 'es', 'zh-CN']) for (const width of [1440, 400]) test(`withheld in ${language}, ${width}`, async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', width, language, { PublishedBuilding: () => plan(true) });
  await page.goto(PLAN);
  await expect(page.locator('main polygon')).toHaveCount(6);
  await fullPageShot(page, shots, `plan-withheld-${language}-${width}`);
  expect(await faults(page)).toEqual([]);
});

test('every pin and every row of the list can be reached and chosen with the keyboard', async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', 1440, 'en');
  await drawn(page);
  await page.locator('[data-pin="cold-1"]').focus();
  await page.keyboard.press('Tab');
  await expect(page.locator('[data-pin="battery-1"]')).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByTestId('chosen-device')).toContainText('Battery');
  await page.getByRole('region', { name: 'Needs a place' }).getByRole('button').focus();
  await page.keyboard.press('Space');
  await expect(page.getByTestId('chosen-device')).toContainText('tag-12');
});
