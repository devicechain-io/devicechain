// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The share viewer gate: the BUILT page, served with the headers nginx sends for it (see
// e2e/serve.mjs), the share API answered by page.route. Each security criterion of the viewer has a
// test here, and each test is written to fail on the regression it names: the credential moved into
// a URL or left in the address bar, a Referer sent, author text rendered as markup, the page
// framable, or the page needing something its CSP forbids.

import { expect, test, type Page, type Request } from '@playwright/test';

const viewer = '/dash/share.html';
const api = '/api/dashboard-management/public/graphql';
const credential = `dcsl1_${'a'.repeat(42)}Q`;
const seriesId = 'e7aea321-b686-4e29-86ab-ee969ad6b82f';
const layout = (row: number) => ({ base: { col: 0, row, cols: 4, rows: 1 } });
const markup = (field: string) => `<em data-author-markup>${field}</em>`;
const board = {
  expiresAt: '2099-01-01T00:00:00Z',
  series: [{ id: seriesId, available: true }],
  payload: {
    schemaVersion: 1,
    title: markup('Dashboard title'),
    columns: 4,
    breakpoints: { base: { minWidth: 0, columns: 4 } },
    widgets: [
      { id: 'label', type: 'label', layout: layout(0), series: [], options: { text: markup('Label text') } },
      { id: 'card', type: 'latest-card', layout: layout(1), series: [seriesId], options: {
        title: markup('Card title'), subtitle: markup('Subtitle'), label: markup('Label'), unit: markup('Unit'),
      } },
      { id: 'gauge', type: 'gauge', layout: layout(2), series: [seriesId], options: { min: 0, max: 10 } },
      { id: 'chart', type: 'timeseries-chart', layout: layout(3), series: [seriesId], options: {
        showLegend: true, unit: markup('Chart unit'),
      } },
    ],
  },
};
const point = { time: '2026-12-08T13:00:00Z', value: 7 };

type Spy = { __csp: string[] };

// Every test records CSP violations from before the first script runs and fails on any, so the
// whole suite also proves the page runs under its policy with nothing inline.
test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    (window as unknown as Spy).__csp = [];
    document.addEventListener('securitypolicyviolation', (e) => {
      (window as unknown as Spy).__csp.push(`${e.violatedDirective} blocked ${e.blockedURI || 'inline'}`);
    });
  });
});

const violations = (page: Page) => page.evaluate(() => (window as unknown as Spy).__csp);

test.afterEach(async ({ page }, info) => {
  if (info.title.startsWith('negative control') || !page.url().includes('/dash/share.html')) return;
  expect(await violations(page)).toEqual([]);
});

async function mockShare(page: Page) {
  const reads: Request[] = [];
  let revoked = false;
  let available = true;
  await page.route(`**${api}*`, async (route) => {
    const request = route.request();
    reads.push(request);
    if (revoked) {
      await route.fulfill({ status: 404, json: { errors: [{ message: 'share link unavailable' }] } });
      return;
    }
    const { id } = request.postDataJSON();
    const data = {
      sharedDashboard: { ...board, series: [{ id: seriesId, available }] },
      sharedLatest: [{ seriesId, sample: point }],
      sharedHistory: [{ seriesId, buckets: [{ time: '2026-12-08T12:55:00Z', value: 6 }, point] }],
    };
    await route.fulfill({ json: { data: { [id]: data[id as keyof typeof data] } } });
  });
  return { reads, revoke: () => { revoked = true; }, removeReadAccess: () => { available = false; } };
}

test('sends the fragment credential only in the public API Authorization header', async ({ page, context, baseURL }) => {
  await context.addCookies([{ name: 'session', value: 'signed-in', url: baseURL! }]);
  const { reads } = await mockShare(page);
  const requests: Request[] = [];
  page.on('request', (request) => requests.push(request));

  await page.goto(`${viewer}#${credential}`);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(board.payload.title);
  expect(reads.map((request) => request.postDataJSON())).toEqual([
    { id: 'sharedDashboard' },
    { id: 'sharedLatest', variables: { seriesIds: [seriesId] } },
    { id: 'sharedHistory', variables: { seriesIds: [seriesId], preset: 'HOUR' } },
  ]);
  expect(requests.length).toBeGreaterThan(reads.length); // the document and its assets were seen too
  for (const request of requests) {
    const headers = await request.allHeaders();
    expect(request.url()).not.toContain(credential);
    // No Referer at all, not merely none carrying the credential: the page sends no-referrer.
    expect(headers.referer).toBeUndefined();
    if (reads.includes(request)) {
      expect(new URL(request.url()).pathname).toBe(api);
      expect(request.method()).toBe('POST');
      expect(headers.authorization).toBe(`Bearer ${credential}`);
      expect(headers.cookie).toBeUndefined();
      expect(request.postData()).not.toContain(credential);
    }
  }
});

test('removes the credential from the address bar after reading it', async ({ page, baseURL }) => {
  await mockShare(page);
  await page.goto(`${viewer}#${credential}`);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(board.payload.title);
  expect(page.url()).toBe(`${baseURL}${viewer}`);
  expect(await page.evaluate(() => [location.hash, document.URL])).toEqual(['', `${baseURL}${viewer}`]);
  // ...and wrote it nowhere the browser keeps.
  expect(await page.evaluate(() => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage })))
    .not.toContain(credential);
  // A different link pasted into the same tab is read, and cleared, the same way.
  const other = `dcsl1_${'b'.repeat(42)}Q`;
  await page.evaluate((c) => { location.hash = c; }, other);
  await expect.poll(() => page.url()).toBe(`${baseURL}${viewer}`);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(board.payload.title);
});

test('rejects query-only credentials without reading the API', async ({ page }) => {
  const { reads } = await mockShare(page);
  await page.goto(`${viewer}?credential=${credential}`);
  await expect(page.getByRole('alert')).toHaveText('This share link is unavailable.');
  expect(reads).toHaveLength(0);
});

test('renders author-supplied markup as literal text', async ({ page }) => {
  await mockShare(page);
  await page.goto(`${viewer}#${credential}`);
  for (const value of ['Dashboard title', 'Label text', 'Card title', 'Subtitle', 'Label', 'Unit']) {
    await expect(page.getByText(markup(value), { exact: true })).toBeVisible();
  }
  // The chart's unit is rendered by its own path, in the figure caption beside the value range.
  await expect(page.locator('figcaption p').first()).toHaveText(`6 – 7 ${markup('Chart unit')}`);
  await expect(page.locator('[data-author-markup]')).toHaveCount(0);
  await expect(page.getByRole('meter')).toHaveAttribute('aria-valuenow', '7');
  await expect(page.locator('svg polyline')).toBeVisible();
});

test('clears the board when the next read sees revocation', async ({ page }) => {
  const share = await mockShare(page);
  await page.goto(`${viewer}#${credential}`);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(board.payload.title);
  share.revoke();
  await page.getByRole('button', { name: 'Refresh' }).click();
  await expect(page.getByRole('alert')).toHaveText('This share link is unavailable.');
  await expect(page.getByText(board.payload.title, { exact: true })).toHaveCount(0);
  expect(share.reads.at(-1)?.postDataJSON()).toEqual({ id: 'sharedDashboard' });
});

test('does not reuse readings when the live series becomes unavailable', async ({ page }) => {
  const share = await mockShare(page);
  await page.goto(`${viewer}#${credential}`);
  await expect(page.getByRole('meter')).toBeVisible();
  share.removeReadAccess();
  await page.getByRole('button', { name: 'Refresh' }).click();
  await expect(page.getByRole('meter')).toHaveCount(0);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(board.payload.title);
  expect(share.reads.at(-1)?.postDataJSON()).toEqual({ id: 'sharedDashboard' });
});

test('the share document is sent with the no-framing, no-referrer, same-origin-only policy', async ({ page }) => {
  const response = await page.goto(viewer);
  expect(response?.ok()).toBe(true);
  const csp = (await response?.headerValue('content-security-policy')) ?? '';
  expect(csp).toContain("frame-ancestors 'none'");
  expect(csp).toContain("script-src 'self'");
  expect(await response?.headerValue('x-frame-options')).toBe('DENY');
  expect(await response?.headerValue('referrer-policy')).toBe('no-referrer');
});

test('another page cannot frame the share document', async ({ page }) => {
  await mockShare(page);
  await page.goto('/e2e/framer.html');
  // Negative control: the same built page without the nginx headers frames and renders, so the
  // blocked frame below is the policy's doing, not a page that failed to load.
  await expect(page.frameLocator('#control').getByRole('alert')).toHaveText('This share link is unavailable.');
  await expect(page.frameLocator('#share').locator('#root')).toHaveCount(0);
});

test('negative control: the served policy reports an inline script', async ({ page }) => {
  await mockShare(page);
  await page.goto(`${viewer}#${credential}`);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(board.payload.title);
  await page.evaluate(() => {
    const script = document.createElement('script');
    script.textContent = 'window.__ran = true';
    document.head.appendChild(script);
  });
  await expect.poll(() => violations(page)).toHaveLength(1);
  expect((await violations(page))[0]).toContain('script-src');
  expect(await page.evaluate(() => (window as unknown as { __ran?: boolean }).__ran)).toBeUndefined();
});

test('changes the chart range by keyboard under the share content security policy', async ({ page }) => {
  const { reads } = await mockShare(page);
  await page.goto(`${viewer}#${credential}`);
  const picker = page.getByRole('combobox', { name: 'Time range' });
  await picker.press('ArrowDown');
  await expect(page.getByRole('listbox')).toBeVisible();
  await picker.press('End');
  await picker.press('Enter');
  await expect.poll(() => reads.at(-1)?.postDataJSON()).toMatchObject({
    id: 'sharedHistory', variables: { preset: 'DAY' },
  });
});
