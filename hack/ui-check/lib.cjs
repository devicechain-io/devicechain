// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Shared pieces of the console check: results, sign-in, and the small servers it needs.
const crypto = require('crypto');
const fs = require('fs');
const http = require('http');
const net = require('net');

const results = [];
function check(name, ok, detail = '') {
  results.push({ name, ok: !!ok, detail: String(detail).slice(0, 600) });
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${ok || !detail ? '' : `: ${String(detail).slice(0, 600)}`}`);
  return !!ok;
}

const flat = (s) => s.replace(/\s*\n\s*/g, ' / ').replace(/[\u00a0\u202f]/g, ' ').trim();
const text = async (where, sel = 'main') => flat(await where.locator(sel).first().innerText());

const step = () => Math.floor(Date.now() / 30000);
function totp(secret, at) {
  const bits = [...secret.replace(/[\s=]/g, '').toUpperCase()]
    .map((c) => 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0')).join('');
  const key = Buffer.from(bits.match(/.{8}/g).map((b) => parseInt(b, 2)));
  const msg = Buffer.alloc(8);
  msg.writeBigUInt64BE(BigInt(at));
  const mac = crypto.createHmac('sha1', key).update(msg).digest();
  const o = mac[19] & 15;
  return String((mac.readUInt32BE(o) & 0x7fffffff) % 1e6).padStart(6, '0');
}

// A code works once, so a second one for the same person waits for the next half minute.
const used = {};
async function enterCode(page, user, submit) {
  for (let i = 0; i < 3; i++) {
    while (step() <= (used[user.email] || 0)) await page.waitForTimeout(500);
    used[user.email] = step();
    const field = page.getByLabel('Authenticator code').first();
    await field.fill(totp(user.totp, used[user.email]));
    await submit(field);
    if (await field.waitFor({ state: 'hidden', timeout: 6000 }).then(() => true, () => false)) return;
  }
  throw new Error('the second factor was not accepted three times');
}

// The console asks whether an optional feature is on, and "switched off" is an answer it handles.
const ASKS_IF_ON = /\b(BuildingsOn|ExportAutomationPackage)\b/;
const expected = (e, r) => e.extensions?.code === 'MFA_CHALLENGE'
  || (e.extensions?.code === 'FEATURE_SWITCHED_OFF' && ASKS_IF_ON.test(r.request().postData() || ''));

// Opens a signed-in console page. page.faults collects what a person would call broken.
async function signIn(context, cfg, user, tenant = cfg.tenant) {
  const page = await context.newPage();
  page.setDefaultTimeout(20000);
  page.faults = [];
  page.on('pageerror', (e) => page.faults.push(`script error: ${e.message}`));
  page.on('request', (r) => { const a = r.headers().authorization; if (a) page.bearer = a; });
  page.on('response', async (r) => {
    if (r.status() >= 400) page.faults.push(`${r.status()} ${new URL(r.url()).pathname}`);
    else if (r.url().endsWith('graphql')) {
      const errors = (await r.json().catch(() => ({}))).errors || [];
      for (const e of errors) {
        if (!expected(e, r)) page.faults.push(`GraphQL: ${e.message}`);
      }
    }
  });
  await page.goto(`${cfg.base}/`);
  await page.fill('#email', user.email);
  await page.locator('button[type=submit]').first().click();
  await page.fill('#password', user.password);
  await page.keyboard.press('Enter');
  if (user.totp) {
    await page.getByLabel('Authenticator code').first().waitFor();
    await enterCode(page, user, () => page.keyboard.press('Enter'));
  }
  const pick = page.getByRole('button', { name: tenant || ' ', exact: true }).first();
  const main = page.locator('main').first();
  await pick.or(main).first().waitFor();
  if (tenant && await pick.isVisible() && !(await main.isVisible())) await pick.click();
  await main.waitFor();
  await page.waitForTimeout(1500);
  return page;
}

async function gql(page, cfg, area, query, variables = {}, path = 'graphql') {
  const r = await page.request.post(`${cfg.base}/api/${area}/${path}`, {
    headers: { authorization: page.bearer }, data: { query, variables },
  });
  const body = await r.json();
  if (body.errors) throw new Error(`${area}: ${body.errors[0].message}`);
  return body.data;
}

// The instance answers only to its own name, so this container listens on that name's port.
function forward(port, target) {
  const [host, to] = target.split(':');
  return new Promise((done, fail) => net.createServer((a) => {
    const b = net.connect(Number(to), host);
    a.pipe(b).pipe(a);
    for (const s of [a, b]) s.on('error', () => { a.destroy(); b.destroy(); });
  }).on('error', fail).listen(port, '127.0.0.1', done));
}

// A stand-in for the Anthropic Messages API. Its answers have the real shape: thinking first, then text.
function standIn(key, model) {
  const ai = { mode: 'good', calls: [] };
  const answers = {
    good: (t) => [t, 'end_turn'],
    'cut-off': (t) => [t.slice(0, t.length / 2), 'max_tokens'],
    refused: () => [null, 'refusal'],
  };
  return new Promise((done, fail) => {
    const server = http.createServer((req, res) => {
      let raw = '';
      req.on('data', (d) => { raw += d; }).on('end', () => {
        const reply = (code, body) => {
          res.writeHead(code, { 'content-type': 'application/json' });
          res.end(JSON.stringify(body));
        };
        const refuse = (code, type) => reply(code, { type: 'error', error: { type, message: type } });
        let body = {};
        try { body = JSON.parse(raw); } catch { /* refused below */ }
        ai.calls.push({ mode: ai.mode, fields: Object.keys(body).sort() });
        if (req.headers['x-api-key'] !== key) return refuse(401, 'authentication_error');
        // What the current models refuse: sampling settings, a prefilled answer, another version.
        const sent = ['temperature', 'top_p', 'top_k'].some((k) => k in body);
        const last = (body.messages || []).at(-1);
        if (req.url !== '/v1/messages' || req.headers['anthropic-version'] !== '2023-06-01' || body.model !== model
          || sent || !(body.max_tokens > 0) || last?.role !== 'user') return refuse(400, 'invalid_request_error');
        const probe = String(last.content).includes('single word');
        const [answer, stop] = probe ? ['ok', 'end_turn'] : answers[ai.mode](JSON.stringify(ai.recipe));
        const content = answer === null ? [] : [{ type: 'thinking', thinking: '', signature: 'c2ln' }, { type: 'text', text: answer }];
        reply(200, {
          id: 'msg_standin', type: 'message', role: 'assistant', model, content, stop_reason: stop,
          stop_sequence: null, usage: { input_tokens: 900, output_tokens: 400 },
        });
      });
    });
    server.on('error', fail).listen(18099, '0.0.0.0', () => done(ai));
  });
}

// Runs in the page: text and controls that a person cannot reach, because they lie past the edge of the
// screen, or past a box that hides what does not fit and does not scroll. An ellipsis is a choice, not a fault.
function cutOff() {
  const bad = [];
  const wide = document.documentElement.clientWidth;
  const boxes = (el) => {
    if (el.matches('button,a,input,select,textarea,[role=button],[role=switch],[role=tab]')) return [el.getBoundingClientRect()];
    return [...el.childNodes].filter((n) => n.nodeType === 3 && n.textContent.trim()).flatMap((n) => {
      const range = document.createRange();
      range.selectNodeContents(n);
      return [...range.getClientRects()];
    });
  };
  for (const el of document.body.querySelectorAll('*')) {
    if (el.closest('svg,canvas,script,style,[aria-hidden=true],.sr-only') || !el.checkVisibility({ opacityProperty: true, visibilityProperty: true })) continue;
    for (const box of boxes(el)) {
      if (box.height <= 1 || box.width <= 1) continue;
      // How far the box may reach, until a frame that scrolls that way takes over.
      const x = { from: 0, to: wide, open: true };
      const y = { from: -Infinity, to: Infinity, open: true };
      for (let up = el; up && up !== document.documentElement && (x.open || y.open); up = up.parentElement) {
        const css = getComputedStyle(up);
        const frame = up.getBoundingClientRect();
        if (css.clipPath !== 'none') { x.open = y.open = false; x.from = y.from = -Infinity; x.to = y.to = Infinity; }
        for (const [way, flow, from, to] of [[x, css.overflowX, frame.left, frame.right], [y, css.overflowY, frame.top, frame.bottom]]) {
          if (!way.open || flow === 'visible') continue;
          if (way === y && css.webkitLineClamp !== 'none') { y.open = false; continue; }
          if (way === x && css.textOverflow === 'ellipsis') { x.open = false; x.from = -Infinity; x.to = Infinity; continue; }
          if (/auto|scroll/.test(flow) && up !== el) { way.open = false; if (way === x) { x.from = -Infinity; x.to = Infinity; } continue; }
          way.from = Math.max(way.from, from);
          way.to = Math.min(way.to, to);
        }
      }
      // Two pixels of a line's height are empty space, not letters.
      const side = box.right > x.to + 1 || box.left < x.from - 1;
      const edge = box.bottom > y.to + 2 || box.top < y.from - 2;
      if (side || edge) {
        bad.push(`${el.tagName.toLowerCase()} "${(el.innerText || el.getAttribute('aria-label') || '').trim().slice(0, 40)}" loses ${side ? 'its side' : `${Math.round(Math.max(box.bottom - y.to, y.from - box.top))} of ${Math.round(box.height)} pixels in height`}`);
        break;
      }
    }
  }
  return bad;
}

// What a person reads in the assistant's views. The texts are joined with " / ", one part a line on the screen.
const views = (cfg, why = '') => {
  const { status, command } = cfg;
  const values = JSON.stringify(command.payload).replace(/[{}[\]().*+?^$|\\]/g, '\\$&');
  return {
    status: [new RegExp(status.name), /Connected/, new RegExp(status.alarm), ...status.readings.map((r) => new RegExp(`/ ${r}\\s+-?\\d`))],
    chart: [new RegExp(`${status.readings.at(-1)} \\(unit now: ${status.unit}\\)`), /one point per hour/, /Latest: -?[\d.]+ average/],
    proposal: [/Waiting for approval/, new RegExp(`Values / ${values} /`), new RegExp(why)],
    approved: [/\/ Approved \//, /1 of 1/],
  };
};
const shows = (seen, wanted) => wanted.every((w) => w.test(seen));

const save = (dir) => fs.writeFileSync(`${dir}/results.json`, `${JSON.stringify(results, null, 1)}\n`);

module.exports = { check, cutOff, enterCode, flat, forward, gql, results, save, shows, signIn, standIn, text, totp, views };
