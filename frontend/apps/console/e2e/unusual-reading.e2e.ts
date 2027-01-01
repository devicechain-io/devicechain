// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// "Unlike its own past" (Preview) in a real browser, with a mocked server: from the New detection rule
// drawer to the calculated metric and then the rule, including a rule save that fails once. Desktop and
// phone, light and dark: nothing scrolls sideways or is cut off, and no native control is drawn.
// UNUSUAL_SHOTS names a directory to also save a picture of every step.

import { expect, test, type Page } from '@playwright/test';
import { faults, fullPageShot } from './page-checks';
import { prepareReview } from './review-fixtures';

const FORMULA = 'math.abs(double(m["room-temperature"]) - window.avg(m["room-temperature"], "1h"))';
const measured = (metricKey: string, dataType = 'DOUBLE') => ({ id: metricKey, token: metricKey, name: null, description: null, metricKey, dataType,
  unit: '°C', minValue: null, maxValue: null, enum: null, descriptor: null, metadata: null, expression: null as string | null, calculated: false, historyOnly: null as boolean | null });

const PRESET = 'Unlike its own past (Preview)';

async function visit(page: Page, baseURL: string, theme: string, width: number, language: string, averages: boolean) {
  await page.setViewportSize({ width, height: 900 });
  await prepareReview(page, '/device-profiles', 'populated', language, theme, baseURL);
  const metrics = [measured('room-temperature'), measured('door', 'STRING')];
  const sent: { operation: string; request: Record<string, unknown> }[] = [];
  let failures = 1;
  await page.route('**/api/**/graphql', async route => {
    const { query, variables } = route.request().postDataJSON();
    const operation = /(?:query|mutation)\s+(\w+)/.exec(query)?.[1] ?? '';
    const answer = (data: unknown) => route.fulfill({ json: { data } });
    if (operation === 'LiveAveragesEnabled') return answer({ liveAveragesEnabled: averages });
    if (operation === 'MetricDefinitions') return answer({ metricDefinitions: { results: metrics, pagination: { pageStart: 1, pageEnd: metrics.length, totalRecords: metrics.length } } });
    if (operation === 'TestMetricFormula') return answer({ testMetricFormula: { compileError: null, estimatedCost: 12, value: null, skippedReason: 'history_only',
      inputs: ['room-temperature'], measuredInputs: ['room-temperature'], chain: [], constants: [], warnings: [] } });
    if (operation === 'LiveAverageUsage') return answer({ liveAverageUsage: null });
    if (operation === 'ValidateDetectionRules') return answer({ validateDetectionRules: [] });
    if (operation === 'CreateMetricDefinition') {
      sent.push({ operation, request: variables.request });
      metrics.push({ ...measured(variables.request.metricKey), calculated: true, expression: variables.request.expression, historyOnly: false });
      return answer({ createMetricDefinition: { ...metrics[metrics.length - 1], id: 'new' } });
    }
    if (operation === 'CreateDetectionRule') {
      sent.push({ operation, request: variables.request });
      if (failures-- > 0) return route.fulfill({ json: { errors: [{ message: 'The rule could not be stored.' }] } });
      return answer({ createDetectionRule: { id: 'r', token: variables.request.token, name: variables.request.name, description: null, definition: variables.request.definition, enabled: true, authoringGraph: null } });
    }
    return route.fallback();
  });
  await page.goto('/device-profiles/air-handler?tab=detection-rules');
  await page.locator('[data-shot="definition-add"]').click();
  await expect(page.locator('[data-shot="rule-presets"]')).toBeVisible({ timeout: 15_000 });
  return sent;
}

/** Preset and step buttons whose text runs out of them; the page check looks only behind the drawer. */
const clipped = (page: Page) => page.evaluate(() => [...document.querySelectorAll<HTMLElement>('[data-shot="rule-preset"], [data-testid="unusual-setup"] button, [data-testid="unusual-metric-step"] > button')]
  .filter(button => button.scrollWidth > button.clientWidth + 1 || button.getBoundingClientRect().right > innerWidth + 1)
  .map(button => button.textContent));

const settled = async (page: Page) => {
  await expect(page.locator('[data-shot="loading"]')).toHaveCount(0);
  await page.evaluate(() => document.fonts.ready);
};
/** A combobox, by the id of its button: its list opens in a dialog of its own. */
async function choose(page: Page, id: string, option: string) {
  await page.locator(`#${id}`).click();
  await page.getByRole('dialog').last().getByRole('button', { name: option }).click();
}

for (const width of [1440, 390]) for (const theme of ['light', 'dark']) {
  test(`the whole flow, ${width} ${theme}`, async ({ page, baseURL }) => {
    const shot = async (name: string) => { await settled(page); await fullPageShot(page, process.env.UNUSUAL_SHOTS, `${name}-${width}-${theme}`); expect(await faults(page)).toEqual([]); expect(await clipped(page)).toEqual([]); };
    const sent = await visit(page, baseURL!, theme, width, 'en', true);
    await page.getByRole('button', { name: PRESET }).click();
    await choose(page, 'unusual-source', 'room-temperature');
    await page.locator('#avg-length').fill('1');
    await page.locator('#avg-unit').click();
    await page.getByRole('option', { name: 'Hours' }).click();
    await page.locator('#unusual-distance').fill('5');
    await shot('1-setup');
    await page.getByRole('button', { name: 'Continue' }).click();

    await expect(page.locator('#m-expression')).toHaveValue(FORMULA);
    await expect(page.locator('#m-key')).toHaveValue('room-temperature_gap');
    await expect(page.getByTestId('formula-result')).toBeVisible();
    await shot('2-metric');
    expect(sent).toEqual([]);
    await page.getByRole('button', { name: 'Create metric' }).click();

    await expect(page.getByTestId('unusual-saved')).toContainText('room-temperature_gap is saved');
    await expect(page.locator('#dr-cond-metric')).toHaveValue('room-temperature_gap');
    await expect(page.locator('#dr-cond-threshold')).toHaveValue('5');
    await page.getByRole('button', { name: 'Create detection rule' }).click();
    await expect(page.getByText('The rule could not be stored.')).toBeVisible();
    await expect(page.getByText(/The rule was not saved\./)).toBeInViewport();
    await expect(page.getByTestId('unusual-saved')).toContainText('The rule is not saved until you create it');
    await shot('3-rule-refused');
    await page.getByRole('button', { name: 'Create detection rule' }).click();
    await expect(page.getByText(/Detection rule “.*” created/)).toBeVisible();
    await expect(page.getByTestId('unusual-saved')).toHaveCount(0);

    expect(sent.map(s => s.operation)).toEqual(['CreateMetricDefinition', 'CreateDetectionRule', 'CreateDetectionRule']);
    expect(sent[0].request.expression).toBe(FORMULA);
    expect(JSON.parse(sent[2].request.definition as string).when).toEqual({ metric: 'room-temperature_gap', op: 'gt', threshold: 5 });
  });

  test(`not offered with live averages off, ${width} ${theme}`, async ({ page, baseURL }) => {
    await visit(page, baseURL!, theme, width, 'en', false);
    await expect(page.getByTestId('unusual-off')).toBeVisible();
    await expect(page.getByRole('button', { name: PRESET })).toHaveCount(0);
    await settled(page);
    await fullPageShot(page, process.env.UNUSUAL_SHOTS, `0-off-${width}-${theme}`);
    expect(await faults(page)).toEqual([]);
  });
}

for (const [language, pick] of [['de', 'Abweichung vom bisherigen Verlauf (Vorschau)'], ['es', 'Fuera de lo habitual (Vista previa)'], ['zh-CN', '偏离自身近期水平（预览）']]) {
  test(`the first step fits a phone in ${language}`, async ({ page, baseURL }) => {
    await visit(page, baseURL!, 'light', 390, language, true);
    await page.getByRole('button', { name: pick }).click();
    await expect(page.getByTestId('unusual-setup')).toBeVisible();
    await settled(page);
    await fullPageShot(page, process.env.UNUSUAL_SHOTS, `1-setup-390-${language}`);
    expect(await faults(page)).toEqual([]);
    expect(await clipped(page)).toEqual([]);
  });
}
