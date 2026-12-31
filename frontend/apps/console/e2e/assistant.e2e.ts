// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The assistant in a real browser against a faked server: its button, its panel with every kind of
// answer, and the tenant's switch, light and dark, desktop and phone. It checks that nothing is cut
// off or scrolls sideways, that no native control is drawn, that the button and the navigation entry
// stay on one line and that nothing is kept in the browser. ASSISTANT_SHOTS names a directory for pictures.

import { expect, test, type Page } from '@playwright/test';
import { join } from 'node:path';
import { alarm, answered, device, fromDevice, fromPerson, part, readings, rule, state } from '../src/routes/assistant/fixtures';
import { faults } from './page-checks';
import { prepareReview } from './review-fixtures';

const NOW = '2026-12-30T14:02:00Z';
const long = 'the-north-discharge-manifold-behind-valve-seven-'.repeat(5);
const hostile = `Pump house 2 <b>offline</b> [open](https://harbor.example.test/x)\u202E ${long}`;
const status = { device: device('pump-1', 'Pump house 1', 'North pier, main feed'), stateKnown: true, state, readings, alarms: { total: 1, rows: [alarm('a1')] } };

const answers = {
  status: { asked: 'How is pump-1?', answer: answered(part('DEVICE_STATUS', { device: 'pump-1', status })) },
  lists: { asked: 'Which alarms are active, and which pumps are there?', answer: answered(
    part('ACTIVE_ALARMS', { alarms: { total: 41, rows: [alarm('a1'), alarm('a2', { severity: 'CRITICAL', acknowledged: true, heldUntil: '2026-12-30T18:00:00Z' }), alarm('a3', { holdKnown: false })] } }),
    part('DEVICES', { nameContains: 'pump', devices: { total: 2, rows: [device('pump-1', 'Pump house 1'), device('pump-2', null)] } })) },
  rules: { asked: 'What does the high pressure rule do?', answer: answered(part('DRAFT_RULE', { rule: 'high-pressure', rules: { total: 1, rows: [rule('high-pressure')] } })) },
  three: { asked: 'How is pump-9, are there valves, and which alarms are active?', answer: answered(
    part('DEVICE_STATUS', { device: 'pump-9', absent: true }), part('DEVICES', { nameContains: 'valve', devices: { total: 0, rows: [] } }), part('ACTIVE_ALARMS', { known: false })) },
  partial: { asked: 'How is pump-1?', answer: answered(part('DEVICE_STATUS', { device: 'pump-1', status: { ...status, stateKnown: false, state: null, readings: null, alarms: { total: 0, rows: [] } } })) },
  hostile: { asked: long, answer: answered(part('DEVICES', { nameContains: long, devices: { total: 2, rows: [device('pump-2', hostile, hostile), { ...device('x', 'Odd'), token: '../admin?x=<b>' }] } }),
    part('DRAFT_RULE', { rules: { total: 1, rows: [rule('r1', { name: fromPerson(hostile), description: fromPerson(hostile), definition: fromPerson(`{"when":"${long}"}`) })] } }),
    part('DEVICE_STATUS', { device: 'pump-1', status: { ...status, readings: { total: 1, rows: [{ ...readings.rows[0], name: fromDevice(long), textValue: fromDevice(hostile) }] } } })) },
  oddAlarm: { asked: 'Which alarms are active?', answer: answered(part('ACTIVE_ALARMS', { alarms: { total: 1, rows: [alarm(long.slice(0, 120), { key: fromDevice(hostile), device: long })] } })) },
  cannot: { asked: 'Which devices are offline?', answer: { outcome: 'CANNOT_ANSWER', parts: [] } },
};
type Reply = keyof typeof answers | 'limit' | 'waiting';

// What the server says to a proposal: the check, then the submission. A string is a refusal's code, null no answer.
type Said = object | string | null;
interface Options { proposal?: Said[]; reply?: Reply; language?: string; theme?: string; width?: number; authorities?: string[]; tenantEnabled?: boolean; path?: string }

async function visit(page: Page, baseURL: string, { proposal = [], reply = 'status', language = 'en', theme = 'light', width = 1440, tenantEnabled = true, path = '/devices',
  authorities = ['ai:assistant', 'device:read', 'alarm:read', 'state:read', 'event:read'] }: Options) {
  const asked: { variables: unknown }[] = [];
  const said = [...proposal];
  let enabled = tenantEnabled;
  await page.setViewportSize({ width, height: 900 });
  await page.clock.setFixedTime(NOW);
  await prepareReview(page, path, 'populated', language, theme, baseURL, authorities);
  await page.route('**/api/**/graphql', async (route) => {
    const { query, variables } = route.request().postDataJSON();
    if (/\bfunctionalAreas\b/.test(query)) return route.fulfill({ json: { data: { functionalAreas:
      ['device-management', 'command-delivery', 'user-management', 'event-management', 'device-state', 'ai-inference'] } } });
    const operation = /(?:query|mutation)\s+(\w+)/.exec(query)?.[1];
    if (operation === 'AssistantStatus') return route.fulfill({ json: { data: { assistantStatus: { instanceEnabled: true, tenantEnabled: enabled } } } });
    if (operation === 'SetAssistantEnabled') {
      enabled = variables.enabled;
      return route.fulfill({ json: { data: { setAssistantEnabled: { instanceEnabled: true, tenantEnabled: enabled } } } });
    }
    if (operation === 'ProposeAssistantAlarmAck') {
      asked.push({ variables });
      const now = said.shift();
      if (now === undefined) return;
      if (now === null) return route.abort();
      return route.fulfill({ json: typeof now === 'string' ? { data: null, errors: [{ message: 'server words', extensions: { code: now } }] } : { data: { proposeAssistantAlarmAck: now } } });
    }
    if (operation !== 'AskAssistant') return route.fallback();
    asked.push({ variables });
    if (reply === 'waiting') return;
    if (reply === 'limit') return route.fulfill({ json: { data: null, errors: [{ message: 'server words', extensions: { code: 'INFERENCE_RATE_LIMITED' } }] } });
    return route.fulfill({ json: { data: { askAssistant: answers[reply].answer } } });
  });
  await page.goto(path);
  await expect(page.locator('[data-shot="loading"]')).toHaveCount(0);
  await page.evaluate(() => document.fonts.ready);
  return asked;
}
const button = (page: Page) => page.locator('header button[aria-haspopup="dialog"]').filter({ has: page.locator('.lucide-message-circle-question-mark, .lucide-message-circle-question') });
const panel = (page: Page) => page.getByRole('dialog');

async function ask(page: Page, question: string) {
  await button(page).click();
  await panel(page).getByRole('textbox').fill(question);
  await panel(page).getByRole('textbox').press('Enter');
}

async function shot(page: Page, name: string) {
  if (!process.env.ASSISTANT_SHOTS) return;
  await page.screenshot({ path: join(process.env.ASSISTANT_SHOTS, `${name}.png`), animations: 'disabled' });
}

for (const width of [1440, 400]) for (const theme of ['light', 'dark']) for (const reply of [...Object.keys(answers), 'limit', 'waiting'] as Reply[]) {
  // The look of the dark theme is for the pictures: its layout is the light one's.
  if (theme === 'dark' && !process.env.ASSISTANT_SHOTS) continue;
  test(`answer ${reply} ${width} ${theme}`, async ({ page, baseURL }) => {
    const question = reply in answers ? answers[reply as keyof typeof answers].asked : 'How is pump-1?';
    const nesting: string[] = [];
    page.on('console', (message) => { if (/cannot (be a descendant|contain)/.test(message.text())) nesting.push(message.text()); });
    const asked = await visit(page, baseURL!, { reply, theme, width });
    await ask(page, question);
    await expect(panel(page).getByText({ limit: /100 assistant questions a day/, waiting: 'Stop', cannot: /cannot answer/ }[reply as string] ?? /^Read \w/).first()).toBeVisible();
    // Everything the panel holds, not only what is in view.
    await page.setViewportSize({ width, height: 2400 });
    expect(await faults(page, '[role="dialog"]')).toEqual([]);
    await shot(page, `answer-${reply}-${width}-${theme}`);
    // The waiting panel is drawn before the request leaves.
    await expect.poll(() => asked).toEqual([{ variables: { question, locale: 'en' } }]);
    await expect(panel(page).getByText(/read_/)).toHaveCount(0);
    // Nobody's text becomes an element or an address.
    expect(await panel(page).locator('b').count()).toBe(0);
    for (const link of await panel(page).locator('a').all()) expect(await link.getAttribute('href')).toMatch(/^\/(devices|device-profiles)\/[A-Za-z0-9_-]+$/);
    // And nothing of it stays in the browser.
    const kept = await page.evaluate(() => JSON.stringify([{ ...localStorage }, { ...sessionStorage }, location.href, history.state]));
    expect(kept).not.toContain(question);
    expect(kept).not.toContain('Pump house 1');
    expect(nesting).toEqual([]);
  });
}

for (const language of ['en', 'de', 'es', 'zh-CN']) for (const width of [1440, 768, 400]) test(`the button and the empty panel, ${language} ${width}`, async ({ page, baseURL }) => {
  await visit(page, baseURL!, { language, width });
  const box = (await button(page).boundingBox())!;
  expect(box.height).toBeLessThan(45);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await shot(page, `button-${language}-${width}`);
  await button(page).click();
  await expect(panel(page).getByRole('textbox')).toBeVisible();
  expect(await faults(page, '[role="dialog"]')).toEqual([]);
  await shot(page, `panel-${language}-${width}`);
});

const check = { status: 'DRY_RUN', verdict: 'APPROVE', reasons: [], digest: 'sha256:9f2c', requiredApprovals: 1, expiresAt: '2026-12-31T14:02:00Z', proposalToken: null, proposalState: null,
  preview: { alarmToken: 'a1', deviceToken: 'pump-1', deviceName: 'Pump house 1', raisedTime: '2026-12-30T09:12:00Z', severity: 'MAJOR' } };
const wordy = { ...check, preview: { ...check.preview, alarmToken: long.slice(0, 120), deviceName: hostile } };
const stored = { ...check, status: 'PENDING_APPROVAL', proposalToken: 'agp_01jgc3v8', proposalState: 'PROPOSED', preview: null };
const proposals: Record<string, { said: Said[]; confirm?: boolean; hostile?: boolean }> = {
  checking: { said: [] }, checked: { said: [check] }, hostile: { said: [wordy], hostile: true },
  refused: { said: [{ ...check, verdict: 'REFUSE', reasons: ['NO_PUBLISHED_POLICY'], preview: null }] }, off: { said: ['ASSISTANT_DISABLED'] },
  waiting: { said: [check, stored], confirm: true }, lost: { said: [check, null], confirm: true }, changed: { said: [check, 'DEPENDENCY_CHANGED'], confirm: true },
  expired: { said: [check, { ...stored, status: 'EXISTING', expiresAt: '2026-12-29T14:02:00Z' }], confirm: true },
};
// The offer is the last button of the panel's answer, and Propose the last of the dialog's row: both by place, for every language.
const offer = (page: Page) => page.getByRole('dialog').getByRole('listitem').getByRole('button').first();
const ackDialog = (page: Page) => page.locator('[role="dialog"]').last();
for (const language of ['en', 'de', 'es', 'zh-CN']) for (const width of [1440, 400]) for (const theme of ['light', 'dark']) for (const [name, { said, confirm, hostile: odd }] of Object.entries(proposals)) {
  if (theme === 'dark' && !process.env.ASSISTANT_SHOTS) continue;
  test(`proposal ${name} ${language} ${width} ${theme}`, async ({ page, baseURL }) => {
    const nesting: string[] = [];
    page.on('console', (message) => { if (/cannot (be a descendant|contain)/.test(message.text())) nesting.push(message.text()); });
    const sent = await visit(page, baseURL!, { proposal: said, reply: odd ? 'oddAlarm' : 'lists', language, theme, width, authorities: ['ai:assistant', 'device:read', 'alarm:read', 'alarm:write'] });
    await ask(page, 'Which alarms are active?');
    await expect(offer(page)).toBeVisible();
    expect(await faults(page, '[role="dialog"]')).toEqual([]);
    if (name === 'checked') await shot(page, `proposal-card-${language}-${width}-${theme}`);
    expect(sent).toHaveLength(1);
    await offer(page).click();
    await expect(page.locator('[role="dialog"]')).toHaveCount(2);
    if (name !== 'checking') await expect(ackDialog(page).locator('.animate-spin')).toHaveCount(0);
    if (confirm) {
      await ackDialog(page).locator('button:not(:has(.lucide-x))').last().click();
      await expect(ackDialog(page).locator('[role="alert"], [role="status"]')).toBeVisible();
      expect(sent[2].variables).toEqual({ ...(sent[1].variables as object), dryRun: false, expectedDigest: check.digest });
    }
    expect(await faults(page, '[role="dialog"]')).toEqual([]);
    expect(await ackDialog(page).locator('b, a').count()).toBe(0);
    await expect(ackDialog(page).getByText(/ack[A-Z]|server words/)).toHaveCount(0);
    expect(nesting).toEqual([]);
    await shot(page, `proposal-${name}-${language}-${width}-${theme}`);
  });
}

test('the page beside the panel stays usable, and the panel keeps its questions while it is closed', async ({ page, baseURL }) => {
  await visit(page, baseURL!, {});
  await ask(page, 'How is pump-1?');
  await panel(page).getByRole('link', { name: 'pump-1' }).click();
  await expect(page).toHaveURL(/\/devices\/pump-1$/);
  await expect(panel(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(panel(page)).toHaveCount(0);
  await button(page).click();
  await expect(panel(page).getByText('How is pump-1?')).toBeVisible();
  await page.reload();
  await button(page).click();
  await expect(panel(page).getByText('How is pump-1?')).toHaveCount(0);
});

for (const language of ['en', 'de', 'es', 'zh-CN']) for (const width of [1440, 400]) test(`the tenant's switch, ${language} ${width}`, async ({ page, baseURL }) => {
  await visit(page, baseURL!, { language, width, tenantEnabled: false, path: '/tenant-security', authorities: ['ai:assistant', 'ai:assistant-policy', 'member:read', 'member:write'] });
  const box = page.getByRole('main').getByRole('checkbox').last();
  await expect(page.getByRole('main').getByRole('checkbox')).toHaveCount(2);
  await expect(button(page)).toHaveCount(0);
  expect(await faults(page)).toEqual([]);
  await shot(page, `switch-off-${language}-${width}`);
  await box.click();
  await expect(panel(page)).toBeVisible();
  expect(await faults(page, '[role="dialog"]')).toEqual([]);
  await shot(page, `switch-confirm-${language}-${width}`);
  await panel(page).getByRole('button').filter({ hasText: /^(Turn on|Einschalten|Activar|开启|打开|启用)$/ }).click();
  await expect(button(page)).toBeVisible();
  await expect(box).toHaveAttribute('aria-checked', 'true');
});

test('there is no button without the right', async ({ page, baseURL }) => {
  await visit(page, baseURL!, { authorities: ['device:read', 'ai:assistant-policy'] });
  await expect(page.getByRole('main')).toBeVisible();
  await expect(button(page)).toHaveCount(0);
});
