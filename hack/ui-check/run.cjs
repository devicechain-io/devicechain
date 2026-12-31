// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Three console checks in a real browser: phone, assistant, solution. Run through hack/ui-check.sh.
//   node run.cjs CONFIG OUT [PLANT]     PLANT breaks one thing on purpose; that check must then fail
const crypto = require('crypto');
const fs = require('fs');
const { chromium } = require('playwright');
const { check, cutOff, enterCode, flat, forward, gql, results, save, shows, signIn, standIn, text, views } = require('./lib.cjs');

const [, , configPath, out, plant = ''] = process.argv;
const cfg = JSON.parse(fs.readFileSync(configPath, 'utf8'));
const stamp = crypto.randomBytes(3).toString('hex');
const DESKTOP = { width: 1440, height: 1000 };
let browser;

const context = (viewport, extra = {}) => browser.newContext({ ignoreHTTPSErrors: true, locale: 'en-US', timezoneId: 'UTC', viewport, ...extra });
// The console scrolls inside its own frame, so a full picture needs a screen as tall as the content.
async function shot(page, name, full = false) {
  const size = page.viewportSize();
  if (full) {
    const more = await page.evaluate(() => Math.max(0, ...[...document.querySelectorAll('main, main *, html')].map((e) => (/auto|scroll/.test(getComputedStyle(e).overflowY) || e.matches('html,main') ? e.scrollHeight - e.clientHeight : 0))));
    await page.setViewportSize({ width: size.width, height: Math.min(size.height + more, 6000) });
    await page.waitForTimeout(700);
  }
  await page.screenshot({ path: `${out}/${name}.png` });
  if (full) await page.setViewportSize(size);
}
const link = (page, name) => page.getByRole('link', { name: new RegExp(`^${name}`) }).first();

async function phone() {
  const ctx = await context({ width: 390, height: 844 }, { isMobile: true, hasTouch: true, deviceScaleFactor: 2 });
  const page = await signIn(ctx, cfg, cfg.admin);
  const d = cfg.dashboard;
  const pages = [
    ['home', '/', /Welcome/], ['dashboard', `/dashboards/${d.token}`, new RegExp(`${d.shows}[^]*\\d`)],
    ['alarms', '/alarms', new RegExp(cfg.alarmName)], ['approvals', '/approvals', /Approvals/],
    ['solution', '/solution-setup', /Or describe it/],
  ];
  for (const [width, height] of [[390, 844], [360, 740]]) {
    await page.setViewportSize({ width, height });
    const look = async (name) => {
      if (plant === 'phone-wide') await page.evaluate(() => { const e = document.createElement('p'); e.style.width = '600px'; e.textContent = 'planted'; document.body.append(e); });
      if (plant === 'phone-cut') await page.evaluate(() => { const e = document.createElement('div'); e.innerHTML = '<button style="margin-left:320px;width:160px">planted</button>'; e.style.cssText = 'overflow:hidden;width:100%'; document.querySelector('main').prepend(e); });
      const at = `phone ${width} ${name}`;
      const scroll = await page.evaluate(() => { window.scrollTo(200, 0); const x = window.scrollX; window.scrollTo(0, 0); return [x, document.documentElement.scrollWidth]; });
      check(`${at}: does not scroll sideways`, scroll[0] === 0 && scroll[1] <= width, `moved ${scroll[0]}, content ${scroll[1]} wide`);
      const bad = await page.evaluate(cutOff);
      check(`${at}: nothing is cut off`, bad.length === 0, bad.slice(0, 6).join('; '));
      await shot(page, `phone-${width}-${name}`);
      await shot(page, `phone-${width}-${name}-full`, true);
    };
    for (const [name, path, shows] of pages) {
      page.faults.length = 0;
      await page.goto(cfg.base + path);
      const loaded = await page.locator('main').filter({ hasText: shows }).first().waitFor().then(() => true, () => false);
      await page.waitForTimeout(3000);
      check(`phone ${width} ${name}: shows its content`, loaded, await text(page));
      const alerts = (await page.locator('[role=alert]:visible').allInnerTexts()).map(flat).filter(Boolean);
      check(`phone ${width} ${name}: no error`, !page.faults.length && !alerts.length, [...page.faults, ...alerts].join('; '));
      await look(name);
    }
    const inMenu = page.getByRole('dialog').getByRole('link', { name: 'Dashboards' });
    const before = await inMenu.isVisible();
    await page.getByRole('button', { name: 'Toggle Sidebar' }).first().click();
    await page.waitForTimeout(900);
    check(`phone ${width} menu: its button opens it`, !before && await inMenu.isVisible());
    await look('menu');
    await inMenu.click();
    await page.waitForURL(/\/dashboards$/);
  }
  await ctx.close();
}

async function assistant() {
  const ctx = await context(DESKTOP);
  const page = await ctx.newPage();
  page.setDefaultTimeout(20000);
  await page.goto(`http://127.0.0.1:6274/?MCP_INSPECTOR_API_TOKEN=${process.env.MCP_INSPECTOR_API_TOKEN}`);
  await page.getByRole('switch').first().click({ force: true });
  await page.locator('input[name=email]').first().fill(cfg.member.email);
  await page.locator('input[name=password]').fill(cfg.member.password);
  await page.keyboard.press('Enter');
  const allow = page.getByRole('button', { name: 'Allow', exact: true });
  await allow.waitFor();
  await shot(page, 'assistant-1-consent');
  await allow.click();
  const joined = await page.locator('[data-testid=connection-status][data-status=connected]').first().waitFor().then(() => true, () => false);
  if (!check('assistant: Allow returns to the assistant, connected', joined, page.url().split('?')[0])) return ctx.close();
  await page.getByText('Apps', { exact: true }).first().click();

  const inView = async (wanted) => {
    let seen = '';
    for (let i = 0; i < 20; i++) {
      for (const f of page.frames().slice(1)) {
        const t = flat(await f.locator('body').innerText({ timeout: 1000 }).catch(() => ''));
        if (t) seen = t;
        if (t && shows(t, wanted)) return [true, t, f];
      }
      await page.waitForTimeout(500);
    }
    return [false, seen];
  };
  const open = async (tool, fields) => {
    await page.getByRole('button', { name: new RegExp(`^${tool}`) }).first().click();
    for (const [name, value] of Object.entries(fields)) await page.getByLabel(new RegExp(`^${name}\\b`)).first().fill(String(value));
    await page.click('[data-testid=open-app]');
  };
  const { status, command } = cfg;
  const why = `Console check ${stamp}`;
  const wanted = views(cfg, why);
  if (plant === 'assistant-alarm') wanted.status.push(/no-such-alarm/);
  await open('get_device_status', { deviceToken: status.device });
  let [ok, seen] = await inView(wanted.status);
  check('assistant: device status names the device, its alarm and its readings', ok, seen);
  await shot(page, 'assistant-2-status');

  const metric = status.readings.at(-1);
  await open('aggregate_measurements', { deviceToken: status.device, name: metric, intervalSeconds: 3600, startTime: `${new Date(Date.now() - 6 * 36e5).toISOString().slice(0, 19)}Z` });
  let frame;
  [ok, seen, frame] = await inView(wanted.chart);
  const lines = ok ? await frame.locator('svg path').count() : 0;
  check('assistant: the chart draws the reading with its unit', ok && lines > 0, `${lines} lines; ${seen}`);
  await shot(page, 'assistant-3-chart');

  await open('propose_command', { deviceToken: command.device, name: command.name, payload: JSON.stringify(command.payload), rationale: why, requestId: `ui-check-${stamp}` });
  [ok, seen, frame] = await inView(wanted.proposal);
  check('assistant: the proposal waits and shows only its own values', ok, seen);
  await shot(page, 'assistant-4-proposal');
  if (!ok) return ctx.close();

  if (plant !== 'assistant-unapproved') {
    const boss = await signIn(await context(DESKTOP), cfg, cfg.approver);
    await link(boss, 'Approvals').click();
    const waiting = boss.getByRole('button', { name: 'Review', exact: true });
    await waiting.first().waitFor();
    // Others may be waiting too: open each until this run's own reason shows.
    for (let i = await waiting.count() - 1; i >= 0; i--) {
      await waiting.nth(i).click();
      if (await boss.getByText(why).first().waitFor({ timeout: 4000 }).then(() => true, () => false)) break;
    }
    await boss.getByText(why).first().waitFor();
    await shot(boss, 'assistant-5-review', true);
    await boss.getByRole('button', { name: 'Approve', exact: true }).last().click();
    const ask = boss.locator('[role=alertdialog],[role=dialog]').last();
    await ask.getByRole('button', { name: 'Approve', exact: true }).click();
    const code = boss.getByLabel('Authenticator code').first();
    if (await code.waitFor({ timeout: 3000 }).then(() => true, () => false)) {
      await enterCode(boss, cfg.approver, () => boss.getByRole('button', { name: 'Verify code' }).click());
      await boss.getByRole('button', { name: 'Approve', exact: true }).last().click();
      await ask.getByRole('button', { name: 'Approve', exact: true }).click();
    }
    const done = await boss.getByText(/^Executed$/).first().waitFor().then(() => true, () => false);
    check('assistant: the approver approves it in the console', done, await text(boss));
    await shot(boss, 'assistant-6-approved', true);
    await boss.context().close();
  }
  await frame.getByRole('button', { name: 'Check status' }).click();
  [ok, seen] = await inView(wanted.approved);
  check('assistant: Check status says Approved', ok, seen);
  await shot(page, 'assistant-7-status-after');
  await ctx.close();
}

async function solution() {
  const providers = '{aiProviders(criteria:{pageNumber:1,pageSize:100}){results{token endpoint model hasSecret}}}';
  const root = await signIn(await context(DESKTOP), cfg, cfg.superuser, null);
  const provider = async () => (await gql(root, cfg, 'ai-inference', providers, {}, 'admin/graphql')).aiProviders.results.find((p) => p.token === cfg.provider);
  const first = await provider();
  // Never replace a key a person typed in, and never send it to another address.
  if (!first || first.hasSecret) throw new Error(`provider ${cfg.provider} ${first ? 'holds a key: clear it first' : 'does not exist'}`);
  const key = `stand-in-${crypto.randomBytes(12).toString('hex')}`;
  const ai = await standIn(key, first.model);
  const name = `Console check ${stamp}`;
  const token = `console-check-${stamp}`;
  const limit = { key: 'too-warm', name: 'Too warm', metric: 'temperature', op: 'gt', threshold: -15, forSeconds: 600, severity: 'critical' };
  if (plant === 'solution-no-limit') delete limit.threshold;
  ai.recipe = {
    version: 1, name, description: 'Freezers that report temperature and door state.', dashboard: 'overview',
    metrics: [{ key: 'temperature', name: 'Temperature', dataType: 'DOUBLE', unit: '°C' }, { key: 'door-open', name: 'Door open', dataType: 'BOOLEAN' }],
    alarms: [limit],
  };
  const connection = async (endpoint, secret) => {
    await root.goto(`${cfg.base}/admin/ai-providers/${cfg.provider}`);
    await root.getByRole('tab', { name: 'Connection' }).click();
    if (secret) await root.locator('input[type=password]').first().fill(secret);
    else if (await root.getByRole('button', { name: 'Clear', exact: true }).count()) await root.getByRole('button', { name: 'Clear', exact: true }).click();
    await root.getByLabel('Endpoint').first().fill(endpoint || '');
    await root.getByRole('button', { name: 'Save provider' }).click();
    await root.waitForTimeout(2000);
  };
  let page;
  try {
    await connection(`http://${process.env.STANDIN_HOST}:18099`, key);
    check('solution: the provider form takes a key and never shows it', (await provider()).hasSecret && /API key configured/.test(await text(root)) && !(await root.content()).includes(key), await text(root));
    await shot(root, 'solution-1-provider');
    page = await signIn(await context(DESKTOP), cfg, cfg.admin);
    const draft = async (mode) => {
      ai.mode = mode;
      const calls = ai.calls.length;
      await page.goto(`${cfg.base}/solution-setup`);
      await page.fill('#solution-text', 'Walk-in freezers that report temperature in °C and whether the door is open. Critical alarm when the temperature stays above -15 °C for 10 minutes.');
      await page.getByRole('button', { name: 'Draft with AI' }).click();
      const said = page.locator('main [role=status], main [role=alert]').filter({ hasText: /\w/ });
      await page.getByRole('button', { name: 'Test and review' }).or(said).first().waitFor({ timeout: 50000 });
      await page.waitForTimeout(1000);
      if (ai.calls.length === calls) throw new Error('the draft never reached the stand-in provider');
      return (await said.allInnerTexts()).map(flat).join(' / ');
    };
    for (const [mode, wanted] of [['refused', /The AI model declined this description/], ['cut-off', /answer was too long and was cut off/]]) {
      const said = await draft(mode);
      check(`solution: a ${mode} answer is explained`, wanted.test(said) && await page.getByRole('button', { name: 'Test and review' }).count() === 0, said);
      await shot(page, `solution-2-${mode}`);
    }
    const said = await draft('good');
    const values = await page.locator('main input').evaluateAll((all) => all.map((i) => i.value));
    const filled = [name, token, 'temperature', '°C', 'door-open', 'Too warm', '-15', '600'].filter((v) => !values.includes(v));
    const form = check('solution: the draft fills in the form', filled.length === 0, `missing ${filled}; ${said}`);
    await shot(page, 'solution-3-form', true);
    if (!form) return;
    await page.getByRole('button', { name: 'Test and review' }).click();
    const approve = page.getByRole('button', { name: 'Approve and create' });
    await approve.waitFor();
    await page.waitForTimeout(2000);
    const review = await text(page);
    const lines = ['-15 °C for 10 minutes: no alarm', '-14.9 °C for 10 minutes: alarm raised', 'Back to -15 °C: alarm cleared'].filter((l) => !review.includes(l));
    check('solution: the alarm was tested on both sides of its limit', !lines.length && await approve.isEnabled(), `missing ${lines}; ${review}`);
    check('solution: an on/off reading is previewed as 0 or 1', /Door open \/ Sample device \/ [01] \//.test(review), review.slice(-900));
    await shot(page, 'solution-4-review', true);
    await approve.click();
    const ready = await page.getByText(`${name} is ready as a draft`).waitFor().then(() => true, () => false);
    check('solution: Approve and create ends with a draft', ready, await text(page));
    await shot(page, 'solution-5-ready');
    const made = await gql(page, cfg, 'device-management', '{deviceProfiles(criteria:{pageNumber:1,pageSize:100}){results{token}}}');
    check('solution: the device profile exists', made.deviceProfiles.results.some((p) => p.token === token));
  } finally {
    // The page offers Save only when something differs.
    let last = await provider();
    if (last.hasSecret || last.endpoint !== first.endpoint) await connection(first.endpoint, null);
    last = await provider();
    check('solution: the provider is as it was, without a key', !last.hasSecret && (last.endpoint || '') === (first.endpoint || ''), JSON.stringify(last));
    if (page) {
      for (const [area, gone] of [['dashboard-management', 'deleteDashboard'], ['device-management', 'deleteDeviceType'], ['device-management', 'deleteDeviceProfile']]) {
        await gql(page, cfg, area, `mutation($t:String!){${gone}(token:$t)}`, { t: token }).catch(() => {});
      }
    }
  }
}

(async () => {
  fs.mkdirSync(out, { recursive: true });
  if (cfg.forward) await forward(Number(new URL(cfg.base).port || 443), cfg.forward);
  browser = await chromium.launch();
  for (const part of [phone, assistant, solution]) {
    if (plant && !plant.startsWith(part.name)) continue;
    // A step that could not finish is a failure of its part, and the other parts still run.
    await part().catch((e) => check(`${part.name}: ran to its end`, false, e.message.split('\n').slice(0, 3).join(' ')));
  }
  await browser.close();
  save(out);
  const failed = results.filter((r) => !r.ok);
  console.log(`${results.length - failed.length} of ${results.length} checks passed`);
  process.exit(failed.length || !results.length ? 1 : 0);
})();
