// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The building file reader in a production build, under the headers nginx sends for its frame:
// it answers, it reaches neither the console nor the network, nothing of it is downloaded before
// a file is chosen, and cancelling or running out of time ends its worker.

import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import path from 'node:path';
import { createServer as createDevServer } from 'vite';
import { expect, test, type Page } from '@playwright/test';
import { prepareReview } from '../review-fixtures';
import type { Gate } from './page';
import type { FileAnswer } from '../../src/routes/buildings/ifc/read-file';
import PIN from '../../src/routes/buildings/ifc/web-ifc/web-ifc.json' with { type: 'json' };

const GATE = '/e2e/import-frame/index.html';
const PARTS = /\/building-import\/|\/_app\/(?:reader|web-ifc)/;
type GateWindow = Window & { gate: Gate };
const local = (file: string) => readFileSync(path.resolve(import.meta.dirname, file), 'utf8');

function downloads(page: Page) {
  const paths: string[] = [];
  page.on('request', (request) => paths.push(new URL(request.url()).pathname));
  return paths;
}

/** Starts a read whose reader is replaced by `code`, and returns its worker, its frame and its answer. */
async function replaced(page: Page, code: string, longestMs?: number) {
  // web-ifc itself is left out: it is not what these ask about, and Firefox under Playwright has crashed
  // the page when a worker holding its 6 MB was inspected as it started.
  await page.route('**/_app/web-ifc-api-iife-*.js', (route) => route.fulfill({ contentType: 'text/javascript', body: '' }));
  await page.route('**/_app/reader-*.js', (route) => route.fulfill({ contentType: 'text/javascript', body: code }));
  await page.goto(GATE);
  const started = page.waitForEvent('worker');
  const answer = page.evaluate((ms) => (window as unknown as GateWindow).gate.read('a;', ms), longestMs);
  answer.catch(() => {}); // A test that leaves the page does not wait for it.
  const worker = await started;
  return { answer, worker, frame: page.frames().find((frame) => frame.url().endsWith('/frame.html'))! };
}

test('reads a building with the pinned web-ifc files, and only downloads its parts when asked to', async ({ page }) => {
  const paths = downloads(page);
  const sums = new Map<string, Promise<string>>();
  page.on('response', (response) => {
    // Only a full answer has a body: a later read may be told its copy is still good.
    if (response.ok() && response.url().includes('/_app/web-ifc')) sums.set(new URL(response.url()).pathname, response.body().then((body) => createHash('sha256').update(body).digest('hex')));
  });
  await page.goto(GATE, { waitUntil: 'networkidle' });
  expect(paths.filter((path) => PARTS.test(path))).toEqual([]);

  const read = (file: string) => page.evaluate((text) => (window as unknown as GateWindow).gate.read(text), local(`samples/${file}.ifc`));
  // The numbers are reader.test.ts's; here it is enough that they arrive through the frame.
  const counts = async (file: string) => {
    const found = (await read(file)) as FileAnswer;
    return [found.schema, found.storeys.map((storey) => storey.elevation?.toFixed(3)), found.spaces.map((space) => `${space.number} ${space.storey} ${space.place?.x.toFixed(3)}`)];
  };
  expect(await counts('mm-rotated')).toEqual(['IFC4', ['0.000', '3.200'], ['Hall 0 10.000', 'Ell 0 16.928', 'Loft 1 10.616']]);
  expect([...new Set(paths.filter((path) => PARTS.test(path)).map((path) => path.replace(/-[\w-]{8}\./, '.')))].sort())
    .toEqual(['/_app/reader.js', '/_app/web-ifc-api-iife.js', '/_app/web-ifc.wasm', '/building-import/frame.html']);
  expect(await Promise.all([...sums.values()])).toEqual([...sums.keys()].map((path) => PIN.files[path.endsWith('.wasm') ? 'web-ifc.wasm' : 'web-ifc-api-iife.js']));
  expect(await counts('feet')).toEqual(['IFC2X3', ['0.000', '3.658'], ['Office 0 30.480', 'Store 1 28.956']]);
  expect(await page.evaluate(() => (window as unknown as GateWindow).gate.read('not a building'))).toBe('failed');
  await expect.poll(() => page.workers().length).toBe(0);
  await expect(page.locator('iframe')).toHaveCount(0);
});

// The shipped reader script with its one job swapped for a parse that never lets go of memory.
test('a runaway parse is stopped at 256 MiB of WebAssembly memory', async ({ page }) => {
  const script = local('../../src/routes/buildings/ifc/reader.js');
  const job = script.slice(script.indexOf('self.onmessage = async'));
  const runaway = `self.onmessage = async ({ data: { wasm, file } }) => {
    self.fetch = async () => new Response(wasm, { headers: { 'Content-Type': 'application/wasm' } });
    const api = new WebIFC.IfcAPI();
    await api.Init((name) => name, true);
    let opened = 0;
    try { for (; opened < 12; opened++) api.OpenModel(new Uint8Array(file)); } catch {}
    const said = (elevation) => ({ id: null, name: null, elevation, building: null });
    self.postMessage(JSON.stringify({ schema: 'IFC4', storeys: [said(Math.ceil(api.wasmModule.HEAPU8.buffer.byteLength / 1048576)), said(opened)], spaces: [] }));
  };`;
  await page.route('**/_app/reader-*.js', (route) => route.fulfill({ contentType: 'text/javascript', body: script.replace(job, () => runaway) }));
  await page.goto(GATE);
  const answer = await page.evaluate(() => {
    const points: string[] = [];
    for (let i = 1, size = 0; size < 24_900_000; i++) {
      points.push(`#${i}=IFCCARTESIANPOINT((${i}.5,${i}.25,0.));`);
      size += points[i - 1].length + 1;
    }
    return (window as unknown as GateWindow).gate.read(`ISO-10303-21;\nHEADER;\nFILE_SCHEMA(('IFC4'));\nENDSEC;\nDATA;\n${points.join('\n')}\nENDSEC;\nEND-ISO-10303-21;\n`);
  }) as FileAnswer;
  const [mebibytes, opened] = answer.storeys.map((storey) => storey.elevation!);
  expect(mebibytes).toBeGreaterThan(100);
  expect(mebibytes).toBeLessThanOrEqual(256);
  expect(opened).toBeGreaterThan(0);
  expect(opened).toBeLessThan(12);
});

test('the building editor downloads nothing of the reader', async ({ page, baseURL }) => {
  const paths = downloads(page);
  await prepareReview(page, '/buildings', 'populated', 'en', 'light', baseURL!);
  await page.goto('/buildings/north-harbor/edit', { waitUntil: 'networkidle' });
  expect(paths.some((path) => path.startsWith('/_app/BuildingEditorPage-'))).toBe(true);
  expect(paths.filter((path) => PARTS.test(path))).toEqual([]);
});

test('rooms of a real file are looked at, added, saved, and there again when the building is opened anew; the file never leaves', async ({ page, baseURL }) => {
  const manual = { key: 'porch', name: 'Porch', kind: 'ROOM', polygon: [[0, -3], [6, -3], [6, 0], [0, 0]] };
  let stored = { document: JSON.stringify({
    schemaVersion: 1, frame: { id: '7', token: 'site', revision: 2, latitude: 48.1, longitude: 11.5, elevationMeters: 520, yawDegrees: 0 },
    floors: [{ key: 'g', name: 'Ground floor', short: 'G', order: 0, z: 0, height: 3, backdrop: { pictureToken: 'pic', widthPx: 1600, heightPx: 1000, origin: [100, 700], metresPerPixel: 0.0125, turnDegrees: 0 }, rooms: [manual] }],
  }), stamp: 0 };
  const building = () => ({ token: 'north-harbor', name: 'North harbor', updatedAt: `2026-12-30T10:00:0${stored.stamp}Z`, publishedVersion: null, placementEpoch: '1' });
  const answers: Record<string, (variables: { document: string }) => object> = {
    BuildingByToken: () => ({ buildingsByToken: [building()] }),
    BuildingDraft: () => ({ buildingDraft: { document: stored.document, updatedAt: building().updatedAt, severalFloors: false, equipmentWrites: false } }),
    SaveBuildingDraft: ({ document }) => { stored = { document, stamp: stored.stamp + 1 }; return { saveBuildingDraft: building() }; },
  };
  await prepareReview(page, '/buildings', 'populated', 'en', 'light', baseURL!);
  await page.route('**/api/**/graphql', (route) => {
    const { query, variables } = route.request().postDataJSON();
    const answer = answers[/(?:query|mutation)\s+(\w+)/.exec(query)?.[1] ?? ''];
    return answer ? route.fulfill({ json: { data: answer(variables) } }) : route.fallback();
  });
  await page.route('**/buildings/*/pictures/*', (route) => route.fulfill({ status: 404 }));
  await page.route(/^blob:/, (route) => route.continue()); // WebKit asks here for the reader's worker too, which the review's own rule refuses
  const sent: string[] = [];
  page.on('request', (request) => { if (request.method() !== 'GET') sent.push(`${request.method()} ${request.postDataBuffer()?.toString('latin1') ?? ''}`); });

  const before = stored.document;
  await page.goto('/buildings/north-harbor/edit');
  await page.getByRole('tab', { name: 'Picture and scale' }).click();
  await page.locator('input[accept=".ifc"]').setInputFiles(path.resolve(import.meta.dirname, 'samples/mm-rotated.ifc'));
  await page.getByRole('radio', { name: /^Ground/ }).click();
  // The site is turned by 30 degrees in the file, and straight on the plan: Hall is 6 m wide from (10, 5).
  for (const [name, right, ahead] of [['1, In the file', 10, 5], ['1, On the plan', 0, 0], ['2, In the file', 15.196, 8], ['2, On the plan', 6, 0]]) {
    await page.getByRole('spinbutton', { name: `Landmark ${name}, metres to the right` }).fill(String(right));
    await page.getByRole('spinbutton', { name: `Landmark ${name}, metres ahead` }).fill(String(ahead));
  }
  await expect(page.getByRole('list', { name: '2 rooms come in' }).getByRole('listitem')).toHaveText(['Hall', 'Ell']);
  expect(stored.document).toBe(before);
  await page.getByRole('button', { name: 'Add 2 rooms to the draft' }).click();
  await expect(page.getByRole('button', { name: /^Hall/ })).toBeVisible();
  expect(stored.document).toBe(before);
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByText(/^The draft is saved/)).toBeVisible();

  const { rooms } = JSON.parse(stored.document).floors[0];
  expect(rooms[0]).toEqual(manual);
  expect(rooms.slice(1).map((room: { name: string }) => room.name)).toEqual(['Hall', 'Ell']);
  expect(rooms[1].key).toMatch(/^ifc-[0-9a-f]{32}-[0-9a-f]{32}$/);
  rooms[1].polygon.flat().forEach((metres: number, i: number) => expect(metres).toBeCloseTo([0, 0, 6, 0, 6, 4, 0, 4][i], 2));
  expect(sent.length).toBeGreaterThan(0);
  expect(sent.filter((what) => !what.startsWith('POST {') || /ISO-10303|IFCSPACE/.test(what))).toEqual([]);

  await page.reload();
  await page.getByRole('tab', { name: 'Rooms' }).click();
  for (const name of [/^Porch/, /^Hall/, /^Ell/]) await expect(page.getByRole('button', { name })).toBeVisible();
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
  const fine = 'schema: "IFC4", storeys: []';
  // As an object rather than text, as text that is not the answer's shape, and as text that is not JSON.
  const answers = [`{ ${fine}, spaces: [] }`, `JSON.stringify({ ${fine}, spaces: 1 })`, `JSON.stringify({ ${fine}, spaces: [], more: "x" })`, '"<b>"'];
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
