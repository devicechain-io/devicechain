// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
// The pipe carries credentials. No browser traces, console logs or saved storage.
import { chromium } from 'playwright';
import { createInterface } from 'node:readline';
import assert from 'node:assert/strict';

const origin = 'https://fleet.provider.test';
const dex = 'https://dex.dex.svc.cluster.local:5556';
const browser = await chromium.launch({ args: ['--no-proxy-server',
  '--host-resolver-rules=MAP *.provider.test 127.0.0.1, MAP dex.dex.svc.cluster.local 127.0.0.1'] });
const actors = {};
const reply = obj => process.stdout.write(JSON.stringify(obj) + '\n');

async function fetchJSON(page, path, binding) {
  return page.evaluate(async ({ path, binding }) => {
    const response = await fetch(path, { redirect: 'error', cache: 'no-store',
      headers: binding ? { 'X-Fleet-Session': binding } : {} });
    return { status: response.status, data: response.status === 204 ? null : await response.json() };
  }, { path, binding });
}

async function login({ actor, subject, password, code, broken }) {
  const mode = actor === 'a' ? 'builtin' : 'external';
  const page = await browser.newPage();
  if (mode === 'external') {
    // Dex redirects to its connector before reading the authproxy headers.
    const user = actor === 'b' ? 'bob@provider.test' : 'carol@provider.test';
    await page.setExtraHTTPHeaders({ 'X-Remote-User': user, 'X-Remote-Email': user });
  }
  const callback = '/auth/callback/' + mode;
  const flow = { mode, browser: true, expectedSubject: subject };
  const first = page.waitForResponse(r => r.url() === origin + '/auth/session');
  await page.goto(origin);
  flow.anonymous = { status: (await first).status(), tlsVerified: true };
  const answer = page.waitForResponse(r => broken ? r.url().startsWith(dex + '/dex/auth/proxy?') :
    r.url().startsWith(origin + callback + '?'));
  await page.locator('form[action="/auth/login/' + mode + '"] button').click();
  if (mode === 'builtin') {
    await page.waitForURL(url => url.origin === 'https://login.provider.test' && url.pathname === '/oauth/authorize');
    await page.locator('input[name=email]').first().fill(subject);
    await page.locator('input[name=password]').fill(password);
    await page.locator('input[name=password]').press('Enter');
    await page.locator('input[name=code]').fill(code);
    await page.locator('input[name=code]').press('Enter');
    await page.locator('button[value=allow]').click();
  }
  const response = await answer;
  if (broken) {
    assert.equal(response.status(), 400);
    assert.match(await response.text(), /unregistered redirect_uri/i);
    await page.goto(origin);
    const check = await fetchJSON(page, '/auth/session');
    assert.equal(check.status, 204);
    await page.close();
    return { ...flow, callback: null, session: { status: check.status, tlsVerified: true }, consoleRendered: false };
  }
  flow.callback = { path: new URL(response.url()).pathname, status: response.status(), tlsVerified: true };
  await page.setExtraHTTPHeaders({});
  await page.locator('form[action="/auth/logout"]').waitFor();
  await page.getByText(subject, { exact: true }).waitFor();
  flow.consoleRendered = true;
  const session = await fetchJSON(page, '/auth/session');
  assert.ok(session.data.binding);
  flow.session = { status: session.status, subject: session.data.subject, tlsVerified: true };
  actors[actor] = { page, binding: session.data.binding };
  return flow;
}

async function read({ actor, project }) {
  const { page, binding } = actors[actor];
  const session = await fetchJSON(page, '/auth/session');
  const sameBrowserSession = session.data.binding === binding;
  assert.ok(sameBrowserSession);
  const { status, data } = await fetchJSON(page, '/provider/v1/projects/' + project + '/instances', binding);
  if (status === 404) assert.deepEqual(data, { code: 'NotFound' });
  else assert.equal(status, 200);
  return { actor, project, subject: session.data.subject, sessionStatus: session.status, sameBrowserSession,
    status, code: data.code, markers: status === 404 ? [] : data.items.map(item => item.id) };
}

try {
  reply({ ready: true });
  for await (const line of createInterface({ input: process.stdin })) {
    const command = JSON.parse(line);
    reply(command.project ? await read(command) : await login(command));
  }
} finally {
  await browser.close();
}
