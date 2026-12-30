// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The building file reader in a production build, under the headers nginx sends for its frame:
// it answers, it reaches neither the console nor the network, nothing of it is downloaded before
// a file is chosen, and cancelling or running out of time ends its worker.

import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import path from 'node:path';
import { createServer as createDevServer } from 'vite';
import { expect, test, type Page } from '@playwright/test';
import { prepareReview } from '../review-fixtures';
import type { Gate } from './page';

const GATE = '/e2e/import-frame/index.html';
const PARTS = /\/building-import\/|\/_app\/(?:reader|count)-/;
type GateWindow = Window & { gate: Gate };

function downloads(page: Page) {
  const paths: string[] = [];
  page.on('request', (request) => paths.push(new URL(request.url()).pathname));
  return paths;
}

/** Starts a read whose reader is replaced by `code`, and returns its worker, its frame and its answer. */
async function replaced(page: Page, code: string, longestMs?: number) {
  await page.route('**/_app/reader-*.js', (route) => route.fulfill({ contentType: 'text/javascript', body: code }));
  await page.goto(GATE);
  const started = page.waitForEvent('worker');
  const answer = page.evaluate((ms) => (window as unknown as GateWindow).gate.read('a;', ms), longestMs);
  answer.catch(() => {}); // A test that leaves the page does not wait for it.
  const worker = await started;
  return { answer, worker, frame: page.frames().find((frame) => frame.url().endsWith('/frame.html'))! };
}

test('reads a file with WebAssembly, and only downloads its parts when asked to', async ({ page }) => {
  const paths = downloads(page);
  await page.goto(GATE, { waitUntil: 'networkidle' });
  expect(paths.filter((path) => PARTS.test(path))).toEqual([]);

  const text = 'ISO-10303-21;\nHEADER;\nENDSEC;\n'.repeat(5000);
  expect(await page.evaluate((file) => (window as unknown as GateWindow).gate.read(file), text)).toEqual({ semicolons: 15_000 });
  expect(paths.filter((path) => PARTS.test(path)).map((path) => path.replace(/-[\w-]+\./, '.')).sort())
    .toEqual(['/_app/count.wasm', '/_app/reader.js', '/building-import/frame.html']);
  await expect.poll(() => page.workers().length).toBe(0);
  await expect(page.locator('iframe')).toHaveCount(0);
});

test('the building editor downloads nothing of the reader', async ({ page, baseURL }) => {
  const paths = downloads(page);
  await prepareReview(page, '/buildings', 'populated', 'en', 'light', baseURL!);
  await page.goto('/buildings/north-harbor/edit', { waitUntil: 'networkidle' });
  expect(paths.some((path) => path.startsWith('/_app/BuildingEditorPage-'))).toBe(true);
  expect(paths.filter((path) => PARTS.test(path))).toEqual([]);
});

test('neither the frame nor its worker has the console\'s origin, cookies or storage', async ({ page, context, baseURL }) => {
  await context.addCookies([{ name: 'session', value: 'signed-in', url: baseURL! }]);
  await page.addInitScript(() => { if (location.origin !== 'null') localStorage.setItem('token', 'secret'); });
  const { frame, worker } = await replaced(page, 'onmessage = () => {};');
  const look = () => {
    const refused = (read: () => unknown) => { try { return String(read()); } catch (error) { return (error as Error).name; } };
    return [self.origin, refused(() => document.cookie), refused(() => localStorage.getItem('token')), refused(() => parent.document.title)];
  };
  // The same questions asked by the console itself, so a refusal below means something.
  expect(await page.evaluate(look)).toEqual([baseURL, 'session=signed-in', 'secret', 'Building file reader gate']);
  expect(await frame.evaluate(look)).toEqual(['null', 'SecurityError', 'SecurityError', 'SecurityError']);
  expect(await worker.evaluate(() => self.origin)).toBe('null');
  expect(await worker.evaluate(() => { try { indexedDB.open('x'); return 'open'; } catch (error) { return (error as Error).name; } })).toBe('SecurityError');

  // The response alone does the same for a page opened without the console's sandboxed frame.
  await page.goto('/building-import/frame.html');
  expect(await page.evaluate(() => self.origin)).toBe('null');
});

/** Every way a worker has to reach a server. Runs in the page; settles when each has ended. */
async function callOut(to: string) {
  const ended = (target: EventTarget, ...events: string[]) => new Promise((resolve) => events.forEach((name) => target.addEventListener(name, resolve)));
  await fetch(`${to}/fetch`, { mode: 'no-cors' }).catch(() => {});
  const xhr = new XMLHttpRequest();
  xhr.open('GET', `${to}/xhr`);
  const sent = ended(xhr, 'loadend');
  xhr.send();
  await sent;
  try { await ended(new WebSocket(`${to.replace('http', 'ws')}/socket`), 'error', 'close'); } catch { /* refused at once */ }
  try {
    const events = new EventSource(`${to}/events`);
    await ended(events, 'error');
    events.close();
  } catch { /* WebKit throws where others report an error */ }
  try { (self as unknown as { importScripts: (url: string) => void }).importScripts(`${to}/script`); } catch { /* refused */ }
  const child = new Worker(URL.createObjectURL(new Blob([`fetch('${to}/child', { mode: 'no-cors' }).catch(() => {}).then(() => postMessage(0))`])));
  await ended(child, 'message', 'error');
}

test('neither the frame nor its worker can make a request', async ({ page }) => {
  const seen = new Set<string>();
  const server = createServer((request, response) => {
    seen.add(request.url!);
    response.setHeader('Access-Control-Allow-Origin', '*');
    response.end();
  });
  server.on('upgrade', (request, socket) => { seen.add(request.url!); socket.destroy(); });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const to = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  const fromFrame = async (url: string) => {
    await fetch(`${url}/frame-fetch`, { mode: 'no-cors' }).catch(() => {});
    navigator.sendBeacon(`${url}/beacon`);
    for (const [tag, address] of [['img', 'src'], ['script', 'src'], ['iframe', 'src'], ['link', 'href']]) {
      const element = Object.assign(document.createElement(tag), { [address]: `${url}/${tag}`, rel: 'stylesheet' });
      document.body.append(element);
      await new Promise((resolve) => { element.onload = element.onerror = resolve; setTimeout(resolve, 1000); });
    }
  };
  try {
    const { frame, worker } = await replaced(page, 'onmessage = () => {};');
    await worker.evaluate(callOut, to);
    await frame.evaluate(fromFrame, to);
    expect([...seen]).toEqual([]);

    // The same calls from the console's own page and a worker of it all arrive.
    const started = page.waitForEvent('worker');
    await page.evaluate(() => { new Worker(URL.createObjectURL(new Blob(['']))); });
    await (await started).evaluate(callOut, to);
    await page.evaluate(fromFrame, to);
    expect([...seen].sort()).toEqual(['/beacon', '/child', '/events', '/fetch', '/frame-fetch', '/iframe', '/img', '/link', '/script', '/socket', '/xhr']);
  } finally {
    server.closeAllConnections();
    server.close();
  }
});

for (const [why, longestMs] of [['cancelled', undefined], ['slow', 1500]] as const) {
  test(`a reader that never ends is ended when it is ${why}`, async ({ page }) => {
    const { answer, worker } = await replaced(page, 'onmessage = () => { for (;;); };', longestMs);
    const ended = new Promise((resolve) => worker.on('close', resolve));
    if (why === 'cancelled') await page.evaluate(() => (window as unknown as GateWindow).gate.cancel());
    expect(await answer).toBe(why);
    await ended;
    await expect.poll(() => page.workers().length).toBe(0);
    await expect(page.locator('iframe')).toHaveCount(0);
  });
}

test('a reader that breaks or answers something else is reported', async ({ page }) => {
  const answers = ['{ semicolons: "<b>1</b>" }', '{ semicolons: -1 }', '{ semicolons: 99 }', '{ semicolons: 1, more: "x" }'];
  for (const code of ['throw new Error();', ...answers.map((answer) => `onmessage = () => postMessage(${answer});`)]) {
    const { answer } = await replaced(page, code);
    expect(await answer).toBe('failed');
    await page.unrouteAll();
  }
});

for (const [page_, status, body] of [['is missing', 404, 'Not found'], ['is a login page', 200, '<form>Sign in</form>']] as const) {
  test(`says so quickly, and not as slow, when the frame page ${page_}`, async ({ page }) => {
    await page.route('**/building-import/frame.html', (route) => route.fulfill({ status, contentType: 'text/html', body }));
    await page.goto(GATE);
    const began = Date.now();
    expect(await page.evaluate(() => (window as unknown as GateWindow).gate.read('a;'))).toBe('unavailable');
    expect(Date.now() - began).toBeLessThan(8_000);
  });
}

// What nginx sends for the frame page, from the running preview server and from a development one.
test('every way of asking for the frame page gets nginx\'s headers', async ({ request }) => {
  const sent = ['content-security-policy', 'x-frame-options', 'x-content-type-options', 'x-dns-prefetch-control'];
  const app = path.resolve(import.meta.dirname, '../..');
  const dev = await createDevServer({ root: app, configFile: path.join(app, 'vite.config.ts'), logLevel: 'silent', server: { port: 0, host: '127.0.0.1' } });
  try {
    await dev.listen();
    const development = `http://127.0.0.1:${(dev.httpServer!.address() as AddressInfo).port}`;
    for (const server of ['', development]) {
      for (const address of ['/building-import/frame.html', '/building-import/frame.html?x=1', '//building-import//frame.html']) {
        const headers = (await request.get(`${server || test.info().project.use.baseURL}${address}`)).headers();
        expect(sent.filter((name) => !headers[name]), `${server || 'preview'} ${address}`).toEqual([]);
        expect(headers['content-security-policy']).toContain('sandbox allow-scripts');
      }
    }
  } finally {
    await dev.close();
  }
});
