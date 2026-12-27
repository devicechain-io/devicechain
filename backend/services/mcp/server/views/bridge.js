// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
'use strict';

// The host connection every view shares: JSON-RPC over postMessage, MCP Apps 2026-01-26. It
// speaks only to the window that embeds it, and has no other way out.
const root = document.getElementById('view');
const host = { capabilities: {}, context: {} };
const pending = new Map();
let lastId = 0;

const post = (message) => window.parent.postMessage({ jsonrpc: '2.0', ...message }, '*');
const request = (method, params) => new Promise((resolve, reject) => {
  const id = ++lastId;
  pending.set(id, { resolve, reject });
  post({ id, method, params });
});

const callTool = async (name, args) => {
  const result = await request('tools/call', { name, arguments: args });
  if (result.isError) throw new Error(refusal(result) || 'The request was refused.');
  return result;
};

const resultText = (result) => (Array.isArray(result.content) ? result.content : [])
  .filter((c) => c && c.type === 'text' && typeof c.text === 'string').map((c) => c.text).join('\n');

// A refusal from the platform is an envelope with the sentence inside it.
const refusal = (result) => {
  const text = resultText(result);
  try { return JSON.parse(text.slice(text.indexOf('{"untrusted"'))).untrusted.message.value || text; } catch { return text; }
};

// A host may pass on only the text, which holds the same JSON.
const resultData = (result) => {
  if (result.structuredContent) return result.structuredContent;
  try { return JSON.parse(resultText(result)); } catch { return null; }
};

const setContext = (context) => {
  Object.assign(host.context, context);
  const dark = host.context.theme ? host.context.theme === 'dark'
    : !!window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
  document.documentElement.dataset.theme = dark ? 'dark' : 'light';
};

// start connects a view. draw(data) gets a successful result; every other end is words. What
// the assistant asked for (tool-input) is not listened to: a view shows what the server answered.
const start = (draw) => {
  const handlers = {
    'ui/notifications/tool-cancelled': () => say('The request was cancelled.'),
    'ui/notifications/tool-result': (p) => {
      const data = p.isError ? null : resultData(p);
      if (!data) return say(refusal(p) || 'The answer cannot be shown here.', 'error');
      return draw(data);
    },
    'ui/notifications/host-context-changed': setContext,
  };
  window.addEventListener('message', (event) => {
    const m = event.data;
    if (event.source !== window.parent || !m || m.jsonrpc !== '2.0') return;
    if (m.method) {
      if (Object.hasOwn(handlers, m.method)) handlers[m.method](m.params || {});
      if (m.id !== undefined) post({ id: m.id, result: {} });
      return;
    }
    const waiting = pending.get(m.id);
    if (!waiting) return;
    pending.delete(m.id);
    if (m.error) waiting.reject(new Error(String(m.error.message || 'The assistant refused the request.')));
    else waiting.resolve(m.result || {});
  });
  setContext({});
  say('Waiting for the answer…');
  let height = 0;
  new ResizeObserver(() => {
    const now = Math.ceil(document.documentElement.getBoundingClientRect().height);
    if (now === height) return;
    height = now;
    post({ method: 'ui/notifications/size-changed', params: { height } });
  }).observe(document.documentElement);
  request('ui/initialize', {
    protocolVersion: '2026-01-26',
    appInfo: { name: 'devicechain', version: '1' },
    clientInfo: { name: 'devicechain', version: '1' },
    appCapabilities: { availableDisplayModes: ['inline'] },
  }).then((result) => {
    host.capabilities = result.hostCapabilities || {};
    setContext(result.hostContext || {});
    post({ method: 'ui/notifications/initialized', params: {} });
  }, (error) => say(error.message, 'error'));
};

// Nodes. Children are nodes or strings, and a string is only ever a text node.
const SVG = 'http://www.w3.org/2000/svg';
const fill = (node, attrs, children) => {
  for (const [name, value] of Object.entries(attrs || {})) node.setAttribute(name, value);
  node.append(...children.flat(Infinity).filter((c) => c !== null && c !== undefined && c !== false && c !== ''));
  return node;
};
const el = (tag, attrs, ...children) => fill(document.createElement(tag), attrs, children);
const svg = (tag, attrs, ...children) => fill(document.createElementNS(SVG, tag), attrs, children);
const button = (label, onClick, attrs) => {
  const node = el('button', { type: 'button', ...attrs }, label);
  node.addEventListener('click', onClick);
  return node;
};
const say = (text, kind) => root.replaceChildren(el('p', { class: kind || 'muted', role: 'status' }, clean(text, 2000)));

// Control and direction-override characters are shown as a mark, so text cannot hide or reorder.
const clean = (value, limit = 200) => {
  const text = String(value).replace(/[\u0000-\u0009\u000b-\u001f\u007f-\u009f\u200e\u200f\u202a-\u202e\u2066-\u2069]/g, '\ufffd');
  return text.length > limit ? text.slice(0, limit) + '…' : text;
};
// said draws a value from an `untrusted` member, in the style the note below explains.
const said = (marked, limit) => (marked && marked.value ? el('bdi', { class: 'said' }, clean(marked.value, limit)) : '');
const saidNote = () => el('p', { class: 'muted' }, 'Dotted text was written by a device, a person or an assistant.');
const heading = (...title) => el('div', { class: 'head' }, el('h1', null, ...title), el('span', { class: 'tag' }, 'Preview'));

// Numbers and times. English in this Preview; the time zone is the host's.
const number = (value) => {
  if (typeof value !== 'number') return '–';
  const size = Math.abs(value);
  return size !== 0 && (size < 0.001 || size >= 1e9) ? value.toExponential(2)
    : value.toLocaleString('en-US', size < 1 ? { maximumSignificantDigits: 3 } : { maximumFractionDigits: size < 1000 ? 2 : 1 });
};
const timeZone = () => {
  try { return new Intl.DateTimeFormat('en-GB', { timeZone: host.context.timeZone }).resolvedOptions().timeZone; } catch { return 'UTC'; }
};
const time = (value, options) => {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? 'unknown time' : new Intl.DateTimeFormat('en-GB', {
    ...(options || { day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit' }), timeZone: timeZone(),
  }).format(date);
};
const duration = (seconds) => {
  for (const [size, name] of [[86400, 'day'], [3600, 'hour'], [60, 'minute'], [1, 'second']]) {
    if (seconds >= size && seconds % size === 0) return seconds === size ? `1 ${name}` : `${seconds / size} ${name}s`;
  }
  return `${seconds} seconds`;
};
