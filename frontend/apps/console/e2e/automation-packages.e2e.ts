// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Exporting and importing alarm rules in a real browser, every state of both, light and dark, desktop
// and phone: nothing scrolls sideways or is cut off, and no native control is drawn. PACKAGE_SHOTS
// names a directory to also save a picture of every case.

import { expect, test, type Page } from '@playwright/test';
import { faults, fullPageShot, openPage } from './page-checks';
import { prepareReview } from './review-fixtures';

type Json = Record<string, unknown>;
const pages = (results: unknown[]) => ({ results, pagination: { pageStart: results.length ? 1 : 0, pageEnd: results.length, totalRecords: results.length } });
const metric = (metricKey: string, name: string, dataType: string, unit: string | null) => ({
  id: metricKey, token: metricKey, metricKey, name, dataType, unit, calculated: false, description: null, minValue: null, maxValue: null, enum: null, descriptor: null, metadata: null, expression: null,
});
const alarm = (alarmKey: string, more: Json = {}) => ({
  alarmKey, metric: 'temperature', op: 'gt', threshold: 8, forSeconds: 600, severity: 'major', boundMetric: 'temperature', missing: [], refusals: [], existingRuleTokens: [], alreadyPresent: false,
  checks: [
    { expect: 'STAYS_QUIET', value: 8, seconds: 0, passed: true }, { expect: 'WAITS', value: 8.1, seconds: 599, passed: true },
    { expect: 'RAISES', value: 8.1, seconds: 600, passed: true }, { expect: 'CLEARS', value: 8, seconds: 0, passed: true },
  ],
  proposedDefinition: JSON.stringify({ type: 'duration', id: `cold-${alarmKey}`, name: alarmKey, severity: 'major', when: { metric: 'temperature', op: 'gt', threshold: 8 }, hold: '10m', actions: [{ type: 'raiseAlarm', alarmKey }] }),
  reviewedDigest: `reviewed-${alarmKey}`, ...more,
});
const blocked = { reviewedDigest: null, proposedDefinition: null, checks: [] };
const low = { metric: 'battery', boundMetric: 'battery-level', op: 'lt', threshold: 20, forSeconds: 0, severity: 'warning' };
const alarms = [
  alarm('too-warm'), alarm('battery-low', { ...low, ...blocked, alreadyPresent: true, existingRuleTokens: ['cold-battery-low'] }),
  alarm('far-too-warm', { ...blocked, threshold: 12, severity: 'critical', refusals: ['ALARM_KEY_IN_USE'], existingRuleTokens: ['room-hot'] }),
  alarm('door-open-too-long-while-the-compressor-runs', { ...blocked, metric: 'door-open', boundMetric: null, op: 'eq', threshold: 1, missing: ['MEASUREMENT', 'RULE_TOKEN'] }),
];
const plan = (of: unknown[], more: Json = {}) => ({ planAutomationPackage: {
  label: 'Cold rooms', revision: 2, refusal: null, alarms: of, ...more,
  metrics: [{ key: 'temperature', dataType: 'DOUBLE', unit: '°C' }, { key: 'battery', dataType: 'INT', unit: '%' }, { key: 'door-open', dataType: 'BOOLEAN', unit: '' }],
} });
const fileJson = `${JSON.stringify({ schema: 'devicechain.automation-package/v1', label: 'Cold rooms', revision: 1, metrics: [{ key: 'temperature', dataType: 'DOUBLE', unit: '°C' }],
  alarms: [{ key: 'too-warm', metric: 'temperature', op: 'gt', threshold: 8, forSeconds: 600, severity: 'major' }] }, null, 2)}\n`;
const verdicts = [
  { ruleToken: 'cold-too-warm', name: 'Too warm', exportable: true, reason: null }, { ruleToken: 'cold-battery-low', name: 'Battery low', exportable: true, reason: null },
  { ruleToken: 'dock-only', name: 'Dock doors only', exportable: false, reason: 'GROUP_SCOPED' }, { ruleToken: 'restart', name: 'Restart the unit when it is too warm', exportable: false, reason: 'UNSUPPORTED_ACTION' },
];

const answers: Record<string, (variables: Json) => unknown> = {
  ExportAutomationPackage: ({ ruleTokens, version }) => ({ exportAutomationPackage: version === 0
    ? { rules: [], fileJson: null, refusal: 'INVALID_FILE' } : { rules: verdicts, refusal: null, fileJson: (ruleTokens as string[]).length ? fileJson : null } }),
  PlanAutomationPackage: () => plan(alarms),
  ApplyAutomationPackageRule: () => ({ applyAutomationPackageRule: { profileToken: 'cold-store', ruleToken: 'cold-store-too-warm', replayed: false, drifted: false } }),
  DeviceProfiles: () => ({ deviceProfiles: pages([{ id: '1', token: 'cold-store', name: 'Cold store', description: null, activeVersion: 4, deviceTypeCount: 1 }]) }),
  MetricDefinitions: () => ({ metricDefinitions: pages([
    metric('temperature', 'Room temperature', 'DOUBLE', '°C'), metric('battery-level', 'Battery', 'INT', '%'), metric('door', 'Door contact', 'INT', null),
  ]) }),
  DetectionRules: () => ({ detectionRules: pages([{
    id: '1', token: 'room-hot', name: 'Room far too warm', description: null, enabled: true, authoringGraph: null, metadata: null, entityGroupToken: null, entityGroupVersion: null,
    definition: JSON.stringify({ type: 'duration', id: 'room-hot', severity: 'critical', when: { metric: 'temperature', op: 'gt', threshold: 15 }, hold: '5m', actions: [{ type: 'raiseAlarm', alarmKey: 'far-too-warm' }] }),
  }]) }),
};

async function serve(page: Page, baseURL: string, theme: string, width: number, language: string, over: typeof answers = {}) {
  await page.setViewportSize({ width, height: 900 });
  await prepareReview(page, '/solution-setup', 'populated', language, theme, baseURL);
  await page.route('**/api/**/graphql', (route) => {
    const { query, variables } = route.request().postDataJSON();
    const answer = { ...answers, ...over }[/(?:query|mutation)\s+(\w+)/.exec(query)?.[1] ?? ''];
    if (!answer) return route.fallback();
    const data = answer(variables);
    return data === null ? route.fulfill({ status: 503, body: 'no healthy upstream' }) : route.fulfill({ json: { data } });
  });
}

const importPath = '/solution-setup/import';
const pickFile = (page: Page) => page.locator('main input[type=file]').setInputFiles({ name: 'cold-rooms-r2.json', mimeType: 'application/json', buffer: Buffer.from(fileJson) });
const button = (page: Page, name: string | RegExp) => page.getByRole('button', { name });
async function mapped(page: Page) {
  await openPage(page, importPath);
  await expect(button(page, 'Choose a file')).toBeVisible();
  await pickFile(page);
  await button(page, /Device profile/).click();
  await page.locator('[data-shot="combobox-option"][data-shot-value="cold-store"]').click();
  await expect(page.getByText('Same type and unit.', { exact: false })).toBeVisible();
  await button(page, /Reading of this profile for door-open/).click();
  await page.locator('[data-shot="combobox-option"][data-shot-value="door"]').click();
  await expect(page.getByText('The type is different.')).toBeVisible();
}
async function compared(page: Page) {
  await mapped(page);
  await button(page, 'Check against this profile').click();
  await expect(page.getByText('3. See what each rule would do')).toBeVisible();
}
async function sent(page: Page) {
  await compared(page);
  await button(page, 'Add too-warm to the draft').click();
  await page.getByRole('button', { name: 'Add to the draft', exact: true }).last().click();
}

const cases: { name: string; over?: typeof answers; go: (page: Page) => Promise<void>; says: RegExp }[] = [
  { name: 'solution-setup', go: async (page) => { await openPage(page, '/solution-setup'); }, says: /Or import alarm rules/ },
  { name: 'import-file', go: async (page) => { await openPage(page, importPath); }, says: /1. Choose the file/ },
  { name: 'import-refused', over: { PlanAutomationPackage: () => plan([], { refusal: 'UNKNOWN_FORMAT' }) },
    go: async (page) => { await openPage(page, importPath); await expect(button(page, 'Choose a file')).toBeVisible(); await pickFile(page); }, says: /made by a newer version/ },
  { name: 'import-readings', go: mapped, says: /The type is different/ },
  { name: 'import-compared', go: compared, says: /never changes an existing rule/ },
  { name: 'import-unprotected', over: { PlanAutomationPackage: () => plan(alarms.slice(0, 1).map((a) => ({ ...a, ...blocked, refusals: ['NOT_PROTECTED'] }))) }, go: compared, says: /without an approved review/ },
  { name: 'import-confirm', go: async (page) => { await compared(page); await button(page, 'Add too-warm to the draft').click(); }, says: /Add too-warm to the draft\?/ },
  { name: 'import-lost-answer', over: { ApplyAutomationPackageRule: () => null }, go: sent, says: /No confirmation for too-warm yet/ },
  { name: 'import-added', go: sent, says: /cold-store-too-warm is in the draft/ },
  { name: 'export', says: /This is exactly what leaves/, go: async (page) => {
    await page.goto('/device-profiles/cold-store?tab=versions');
    await button(page, /Export alarm rules of version/).first().click();
    await page.getByRole('checkbox', { name: /^Too warm/ }).click();
    await page.getByLabel('Name of the file').fill('Cold rooms');
    await button(page, 'Show the file').click();
  } },
];

const shots = process.env.PACKAGE_SHOTS;
for (const width of [1440, 400]) for (const theme of ['light', 'dark']) for (const item of cases) {
  // The dark theme's look is for the pictures: its layout is the light one's.
  if (theme === 'dark' && !shots) continue;
  test(`${item.name} ${width} ${theme}`, async ({ page, baseURL }) => {
    await serve(page, baseURL!, theme, width, 'en', item.over);
    await item.go(page);
    await expect(page.getByText(item.says).first()).toBeVisible();
    await page.evaluate(() => document.fonts.ready);
    await fullPageShot(page, shots, `${item.name}-${width}-${theme}`);
    expect(await faults(page)).toEqual([]);
  });
}

// The other languages where they are longest, reached without reading the words.
for (const language of ['de', 'es', 'zh-CN']) for (const width of [1440, 400]) test(`compared in ${language}, ${width}`, async ({ page, baseURL }) => {
  await serve(page, baseURL!, 'light', width, language);
  await page.goto(importPath);
  await pickFile(page);
  await page.locator('main [data-shot="combobox"]').first().click();
  await page.locator('[data-shot="combobox-option"][data-shot-value="cold-store"]').click();
  await expect(page.locator('main [data-shot="combobox"]')).toHaveCount(4);
  await page.getByRole('main').getByRole('button', { disabled: false }).last().click();
  await expect(page.getByTestId('alarm-too-warm')).toBeVisible();
  await fullPageShot(page, shots, `import-compared-${language}-${width}`);
  expect(await faults(page)).toEqual([]);
});
