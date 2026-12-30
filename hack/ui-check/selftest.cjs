// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The judges of the console check against recorded good and bad evidence: no browser, no instance.
//   node selftest.cjs                                 every judge must accept the good and refuse the bad
//   node selftest.cjs turned-red CHECK BASE PLANTED   exit 0 when CHECK was green in BASE and is red in PLANTED
const fs = require('fs');
const { cutOff, shows, standIn, totp, views } = require('./lib.cjs');

const turnedRed = (wanted, base, planted) => base.some((b) => b.ok && b.name.includes(wanted)
  && planted.some((p) => p.name === b.name && !p.ok));

let wrong = 0;
const expect = (name, got, want) => {
  const ok = JSON.stringify(got) === JSON.stringify(want);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${ok ? '' : `: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`}`);
  if (!ok) wrong++;
};

// What the assistant's views said on a real instance, shortened. Each defect is one edit to that text.
const cfg = JSON.parse(fs.readFileSync(`${__dirname}/config.example.json`, 'utf8'));
const seen = {
  status: 'Cold room 3, loading dock / Preview / Connected / Open alarms / CRITICAL too-warm / Metric\tValue\tTime / battery\t85 %\t30 Dec / humidity\t81.8 %\t30 Dec / temperature\t10.8 °C\t30 Dec',
  chart: 'temperature (unit now: °C) / Preview / Device cold-room-3 · one point per hour / Latest: 10.72 average, 10.4 to 10.9',
  proposal: 'Send a command / Waiting for approval / Values / {"percent":60} / Target / air-1 / 0 of 1 / Why, says the assistant / Console check 4e9cdd',
  approved: 'Send a command / Preview / Approved / People approved it. / Approvals / 1 of 1',
};
const defects = [
  ['status', 'Connected', 'Not connected'], ['status', 'CRITICAL too-warm', 'No open alarms'], ['status', '\t81.8 %', '\tno value'],
  ['chart', '°C', 'unknown'], ['chart', '10.72 average', 'no readings'],
  ['proposal', '{"percent":60}', '{"percent":60,"extra":1}'], ['proposal', '4e9cdd', '000000'],
  ['approved', '1 of 1', '0 of 1'], ['approved', '/ Approved /', '/ Waiting for approval /'],
];

// A page of one frame holding one line of text, with only what cutOff asks of a browser.
function cut(css, frame, line) {
  const plain = { clipPath: 'none', overflowX: 'visible', overflowY: 'visible', webkitLineClamp: 'none', textOverflow: 'clip' };
  const rect = ([left, top, width, height]) => ({ left, top, width, height, right: left + width, bottom: top + height });
  const root = { clientWidth: 360 };
  const el = (style, box, parentElement, childNodes) => ({
    style: { ...plain, ...style }, parentElement, childNodes, tagName: 'DIV', innerText: '21.5 °C',
    getBoundingClientRect: () => rect(box), matches: () => false, closest: () => null, checkVisibility: () => true,
  });
  const outer = el(css, frame, root, []);
  const inner = el({}, line, outer, [{ nodeType: 3, textContent: '21.5 °C' }]);
  global.document = {
    documentElement: root, body: { querySelectorAll: () => [outer, inner] },
    createRange: () => ({ selectNodeContents: () => {}, getClientRects: () => [rect(line)] }),
  };
  global.getComputedStyle = (e) => e.style;
  return cutOff().length > 0;
}

async function ask(ai, mode, change = {}, key = 'k') {
  ai.mode = mode;
  const r = await fetch('http://127.0.0.1:18099/v1/messages', {
    method: 'POST', headers: { 'x-api-key': key, 'anthropic-version': '2023-06-01' },
    body: JSON.stringify({ model: 'm', max_tokens: 9, messages: [{ role: 'user', content: 'draft' }], ...change }),
  });
  const b = await r.json();
  return [r.status, b.stop_reason || b.error.type, (b.content || []).map((c) => c.type).join()];
}

async function selftest() {
  const wanted = views(cfg, 'Console check 4e9cdd');
  for (const [view, good] of Object.entries(seen)) expect(`${view}: the recorded view is accepted`, shows(good, wanted[view]), true);
  for (const [view, from, to] of defects) {
    const bad = seen[view].replace(from, to);
    expect(`${view}: refused with "${to.trim()}"`, [bad !== seen[view], shows(bad, wanted[view])], [true, false]);
  }

  const hidden = { overflowX: 'hidden', overflowY: 'hidden' };
  const frame = [0, 0, 360, 40];
  expect('cut off: a line inside its frame is whole', cut(hidden, frame, [10, 10, 100, 16]), false);
  expect('cut off: a line past the screen edge', cut({}, frame, [300, 10, 100, 16]), true);
  expect('cut off: a line past the side of its frame', cut(hidden, [0, 0, 80, 40], [10, 10, 100, 16]), true);
  expect('cut off: a value 5 pixels too tall for its card', cut(hidden, frame, [10, 30, 100, 15]), true);
  expect('cut off: two pixels are line height, not letters', cut(hidden, frame, [10, 26, 100, 16]), false);
  expect('cut off: a frame that scrolls hides nothing', cut({ overflowX: 'auto', overflowY: 'auto' }, frame, [300, 90, 100, 16]), false);
  expect('cut off: an ellipsis is a choice', cut({ ...hidden, textOverflow: 'ellipsis' }, frame, [300, 10, 100, 16]), false);

  // RFC 6238, appendix B, shortened to six digits.
  const secret = 'GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ';
  expect('second factor: the published codes', [59, 1111111109].map((t) => totp(secret, Math.floor(t / 30))), ['287082', '081804']);

  const ai = await standIn('k', 'm');
  ai.recipe = { name: 'a recipe' };
  expect('stand-in: a good answer', await ask(ai, 'good'), [200, 'end_turn', 'thinking,text']);
  expect('stand-in: a cut-off answer', await ask(ai, 'cut-off'), [200, 'max_tokens', 'thinking,text']);
  expect('stand-in: a refused answer', await ask(ai, 'refused'), [200, 'refusal', '']);
  expect('stand-in: another key', await ask(ai, 'good', {}, 'other'), [401, 'authentication_error', '']);
  for (const bad of [{ model: 'other' }, { temperature: 0 }, { messages: [{ role: 'assistant', content: '{' }] }]) {
    expect(`stand-in: refuses ${Object.keys(bad)}`, await ask(ai, 'good', bad), [400, 'invalid_request_error', '']);
  }

  const run = (ok, name = 'phone 360 home: nothing is cut off') => [{ name, ok }];
  expect('control: green, then red', turnedRed('cut off', run(true), run(false)), true);
  expect('control: still green', turnedRed('cut off', run(true), run(true)), false);
  expect('control: red before the plant', turnedRed('cut off', run(false), run(false)), false);
  expect('control: another check turned red', turnedRed('cut off', run(true), run(false, 'phone 360 home: no error')), false);
  console.log(wrong ? `${wrong} judges are wrong` : 'every judge is right');
  process.exit(wrong ? 1 : 0);
}

const [, , mode, check, base, planted] = process.argv;
if (mode === 'turned-red') {
  const read = (path) => JSON.parse(fs.readFileSync(path, 'utf8'));
  process.exit(turnedRed(check, read(base), read(planted)) ? 0 : 1);
}
selftest();
