// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A stand-in for an AI assistant that shows the MCP server's views: it loads the exact bytes the
// server serves (pinned by views_test.go in backend/services/mcp) and speaks the host side.
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
// @ts-expect-error jsdom ships no types; the console's test environment already depends on it.
import { JSDOM } from 'jsdom';

const VIEWS = '../../../backend/services/mcp/server/testdata/views';

export type Message = { id?: number; method?: string; params?: Record<string, unknown>; result?: unknown };
type HostOptions = { capabilities?: object; answers?: Record<string, object>; edit?: (html: string) => string };

/** What a hostile device, person or model may put in a name, a unit or a value. */
export const HOSTILE = `<img src=x onerror="window.owned=1"></script><script>window.owned=1</script><a href="javascript:window.owned=1">APPROVED</a>`;
export const said = (value: string, source = 'device-reported') => ({ value, source });
export const answer = (data: object) => ({ structuredContent: data, content: [{ type: 'text', text: JSON.stringify(data) }] });

export async function openView(name: string, result: object, args: object = {}, options: HostOptions = {}) {
  const html = readFileSync(resolve(VIEWS, `${name}.html`), 'utf8');
  const sent: Message[] = [];
  const dom = new JSDOM(options.edit ? options.edit(html) : html, {
    runScripts: 'dangerously',
    beforeParse(window: any) {
      window.ResizeObserver = class { observe() {} };
      window.postMessage = (message: Message) => sent.push(message);
    },
  });
  const { window } = dom;
  const settle = () => new Promise((done) => setTimeout(done, 0));
  const deliver = async (message: object, source: unknown = window) => {
    window.dispatchEvent(new window.MessageEvent('message', { data: { jsonrpc: '2.0', ...message }, source }));
    await settle();
  };
  const answered = new Set<number>();
  /** Answers every tool call the view has made and not had an answer to. */
  const answerCalls = async () => {
    for (const m of sent.filter((s) => s.method === 'tools/call' && !answered.has(s.id!))) {
      answered.add(m.id!);
      const refused = { isError: true, content: [{ type: 'text', text: 'refused' }] };
      await deliver({ id: m.id, result: options.answers?.[String(m.params!.name)] ?? refused });
    }
  };
  await deliver({
    id: sent[0].id,
    result: {
      protocolVersion: '2026-01-26',
      hostContext: { theme: 'dark', timeZone: 'UTC' },
      hostCapabilities: options.capabilities ?? { serverTools: {}, openLinks: {} },
    },
  });
  await deliver({ method: 'ui/notifications/tool-input', params: { arguments: args } });
  await deliver({ method: 'ui/notifications/tool-result', params: result });
  const document: Document = window.document;
  const buttons = () => [...document.querySelectorAll('button')];
  return {
    document, sent, deliver, answerCalls,
    text: () => document.getElementById('view')!.textContent ?? '',
    buttons: () => buttons().map((b) => b.textContent),
    click: async (label: string) => {
      const button = buttons().find((b) => b.textContent === label);
      if (!button) throw new Error(`no button ${label}`);
      button.click();
      await settle();
    },
    calls: () => sent.filter((m) => m.method === 'tools/call').map((m) => m.params),
    /** Nodes that text could only have made by being read as markup. */
    planted: () => document.querySelectorAll('img, a, iframe, main script, [onerror]').length + (window.owned ? 1 : 0),
  };
}
