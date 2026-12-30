// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The building widget on a dashboard in the console: seen live, and chosen from the list by its author.
// BUILDING_WIDGET_SHOTS names a directory for pictures.
import { expect, test } from '@playwright/test';
import { join } from 'node:path';
import { BUILDING_BOARD, buildingAnswer } from '../../../testdata/building-board';
import { faults } from './page-checks';
import { prepareReview } from './review-fixtures';

const shots = process.env.BUILDING_WIDGET_SHOTS;
const route = '/dashboards/cold-chain-overview';

for (const width of [1440, 390]) for (const theme of ['light', 'dark']) test(`building widget ${width} ${theme}`, async ({ page, baseURL }) => {
  await page.setViewportSize({ width, height: 900 });
  await prepareReview(page, route, 'populated', 'en', theme, baseURL!);
  await page.route('**/api/*/graphql', async (request) => {
    const { query, variables } = request.request().postDataJSON();
    if (/query Dashboard\b/.test(query)) return request.fulfill({ json: { data: { dashboard: { token: 'cold-chain-overview', name: 'Building overview', definition: BUILDING_BOARD, updatedAt: '2026-12-29T08:00:00Z' } } } });
    if (/query Buildings\b/.test(query)) return request.fulfill({ json: { data: { buildings: { results: [{ token: 'juniper-house', name: 'Juniper House', publishedVersion: 3, updatedAt: '2026-12-29T08:00:00Z' }], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } } } } });
    const data = buildingAnswer(query, variables, 'harbor');
    return data ? request.fulfill({ json: { data } }) : request.fallback();
  });
  const picture = async (name: string) => {
    if (!shots) return;
    await page.evaluate(() => document.fonts.ready);
    await page.screenshot({ path: join(shots, `${name}-${width}-${theme}.png`), animations: 'disabled' });
  };
  await page.goto(route);
  await expect(page.locator('[data-room-drawing]')).toHaveCount(2);
  await expect(page.locator('[data-pin="cold-1"]')).toHaveAttribute('aria-label', /Alarm, 9\.6 temperature/);
  expect(await faults(page)).toEqual([]);
  await picture('console');
  if (width === 390) return;

  await page.getByRole('button', { name: 'Edit', exact: true }).click();
  await page.getByRole('group', { name: /^Building, 12×7/ }).click({ position: { x: 60, y: 14 } });
  const field = page.getByTestId('widget-option-field-buildingToken');
  await expect(field).toContainText('Juniper House');
  await picture('console-settings');
});
