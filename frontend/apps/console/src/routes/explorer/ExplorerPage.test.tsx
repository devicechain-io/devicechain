// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The explorer under jsdom with the real client transport, the real i18n catalogs and the
// real published SDL. Faked: `fetch` (so every byte the page puts on the wire is read back
// here), the registered session tokens, and the area-status read.
//
// Each describe below is one property the page must not lose, and each was checked by
// breaking it (the PR records the mutants): the schema comes from the published file and
// never from an introspection query; a document goes to the area selected; it carries the
// session's token for that area's plane; and a document that fails the local check is never
// sent at all.

import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { setAuthTokenGetter, setIdentityTokenGetter } from '@devicechain/client';
import { PUBLISHED_SDL } from '@/gql/published-sdl';

const { area } = vi.hoisted(() => ({ area: { absent: false } }));
vi.mock('@/lib/capabilities', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/capabilities')>();
  return { ...actual, useAreaAbsent: () => area.absent };
});

import ExplorerPage from './ExplorerPage';
import { EXPLORER_AREAS, resetSchemaCache, schemaUrl } from './schema';

// The committed copy under public/, read the way the static server would serve it.
const SDL_DIR = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../../public/published-sdl');
const SDL: Record<string, string> = Object.fromEntries(
  readdirSync(SDL_DIR).map((f) => [`/published-sdl/${f}`, readFileSync(path.join(SDL_DIR, f), 'utf8')]),
);

/** The published SDL behind a schema asset URL, as the static server would answer it. */
function sdlFor(url: string): string | undefined {
  const file = url.replace(/[?#].*$/, '').replace(/^.*\//, '');
  return Object.entries(SDL).find(([p]) => p.endsWith(`/${file}`))?.[1];
}

interface Sent {
  url: string;
  auth: string | null;
  body: { query: string; variables?: unknown };
}

let sent: Sent[];
let schemaFetches: string[];
let schemaStatus: number;
let apiAnswer: () => Response;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
  const url = String(input);
  if (url.startsWith('/api/')) {
    const headers = new Headers(init?.headers);
    sent.push({ url, auth: headers.get('Authorization'), body: JSON.parse(String(init?.body)) });
    return apiAnswer();
  }
  schemaFetches.push(url);
  const sdl = sdlFor(url);
  if (schemaStatus !== 200 || sdl === undefined) return new Response('missing', { status: schemaStatus === 200 ? 404 : schemaStatus });
  return new Response(sdl, { status: 200 });
});

beforeEach(() => {
  sent = [];
  schemaFetches = [];
  schemaStatus = 200;
  area.absent = false;
  apiAnswer = () => json({ data: { ok: true } });
  resetSchemaCache();
  vi.stubGlobal('fetch', fetchMock);
  setAuthTokenGetter(async () => 'tenant-token');
  setIdentityTokenGetter(async () => 'identity-token');
});

afterEach(() => {
  cleanup();
  fetchMock.mockClear();
  vi.unstubAllGlobals();
  setAuthTokenGetter(null);
  setIdentityTokenGetter(null);
});

function renderAt(search = '?area=device-state') {
  return render(
    <MemoryRouter initialEntries={[`/explorer${search}`]}>
      <ExplorerPage />
    </MemoryRouter>,
  );
}

const editor = () => screen.findByTestId('explorer-editor') as Promise<HTMLTextAreaElement>;

async function type(text: string) {
  const el = await editor();
  fireEvent.change(el, { target: { value: text, selectionStart: text.length } });
  return el;
}

const runButton = () => screen.getByTestId('explorer-run') as HTMLButtonElement;

// A document valid against the published device-state schema.
const VALID = '{ deviceStatesByDeviceToken(deviceTokens: ["d-1"]) { __typename } }';

describe('the schema is the published SDL, never introspection', () => {
  it('fetches the area’s published schema asset and sends nothing to the area until Run', async () => {
    renderAt();
    await editor();
    expect(schemaFetches).toEqual([schemaUrl('device-state')]);
    expect(sent).toEqual([]);
  });

  it('never puts an introspection query on the wire, and refuses one typed by hand', async () => {
    renderAt();
    await type(VALID);
    fireEvent.click(runButton());
    await screen.findByTestId('explorer-result');

    await type('{ __schema { types { name } } }');
    expect(screen.getByTestId('explorer-check').textContent).toMatch(/__schema, __type/);
    expect(runButton().disabled).toBe(true);
    fireEvent.keyDown(await editor(), { key: 'Enter', ctrlKey: true });

    expect(sent).toHaveLength(1);
    for (const s of sent) {
      expect(s.body.query).not.toMatch(/__schema|__type\b|IntrospectionQuery/);
    }
  });

  it('completes from the published schema', async () => {
    renderAt();
    const el = await type('{ deviceStatesByD');
    const list = await screen.findByTestId('explorer-suggestions');
    expect(list.textContent).toContain('deviceStatesByDeviceToken');
    fireEvent.keyDown(el, { key: 'Enter' });
    expect(el.value).toBe('{ deviceStatesByDeviceToken');
    expect(sent).toEqual([]);
  });
});

describe('a schema that cannot be loaded', () => {
  it('says so, offers a retry, and offers no editor to run from', async () => {
    schemaStatus = 404;
    renderAt();
    expect(await screen.findByText(/published schema for device-state could not be loaded/)).toBeTruthy();
    expect(screen.queryByTestId('explorer-editor')).toBeNull();
    expect(runButton().disabled).toBe(true);

    schemaStatus = 200;
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await editor()).toBeTruthy();
    expect(sent).toEqual([]);
  });

  it('a network failure reads the same', async () => {
    fetchMock.mockImplementationOnce(async () => {
      throw new TypeError('Failed to fetch');
    });
    renderAt();
    expect(await screen.findByText(/could not be loaded/)).toBeTruthy();
  });
});

describe('the document goes to the area selected', () => {
  it('sends to the area named in the address', async () => {
    renderAt('?area=device-state');
    await type(VALID);
    fireEvent.click(runButton());
    await screen.findByTestId('explorer-result');
    expect(sent.map((s) => s.url)).toEqual(['/api/device-state/graphql']);
    expect(sent[0].body.query).toBe(VALID);
  });

  it('switching the area in the picker loads that area’s schema and sends there', async () => {
    renderAt('?area=device-state');
    await editor();
    fireEvent.click(document.querySelector('[data-shot="combobox"]')!);
    fireEvent.click(await waitFor(() => {
      const option = document.querySelector('[data-shot-value="dashboard-management"]');
      if (!option) throw new Error('no option yet');
      return option;
    }));
    await waitFor(() => expect(schemaFetches).toContain(schemaUrl('dashboard-management')));
    await waitFor(() => expect(screen.getByTestId('explorer-editor')).toBeTruthy());

    const doc = '{ __typename }';
    await type(doc);
    await waitFor(() => expect(runButton().disabled).toBe(false));
    fireEvent.click(runButton());
    await screen.findByTestId('explorer-result');
    expect(sent.map((s) => s.url)).toEqual(['/api/dashboard-management/graphql']);
  });

  it('offers every console area with a published schema, and only those', () => {
    const offered = EXPLORER_AREAS.map((a) => a.area);
    // The WHOLE published console-plane set, both ways: an endpoint the client does not know
    // would otherwise drop out of the picker silently, since the offer is an intersection.
    expect([...offered].sort()).toEqual(Object.keys(PUBLISHED_SDL).sort());
    // ...and that index names every schema file this build ships, so neither side is short.
    const indexed = new Set(Object.values(PUBLISHED_SDL).map((e) => e.path.replace(/[?#].*$/, '').replace(/^.*\//, '')));
    expect([...indexed].sort()).toEqual(readdirSync(SDL_DIR).sort());
    // update-management is documented in prose only, so nothing could check a document for it.
    expect(offered).not.toContain('update-management');
    for (const { area: a, plane } of EXPLORER_AREAS) expect(plane, a).toBe(PUBLISHED_SDL[a].plane);
  });

  it('an area this instance did not deploy is named, and nothing is sent', async () => {
    area.absent = true;
    renderAt('?area=device-state');
    await type(VALID);
    expect(screen.getByTestId('area-unavailable-inline').textContent).toContain('device-state');
    expect(runButton().disabled).toBe(true);
    fireEvent.keyDown(await editor(), { key: 'Enter', ctrlKey: true });
    await act(async () => {});
    expect(sent).toEqual([]);
  });
});

describe('the request carries the session for the area’s plane', () => {
  it('a tenant area gets the tenant access token', async () => {
    renderAt('?area=device-state');
    await type(VALID);
    fireEvent.click(runButton());
    await screen.findByTestId('explorer-result');
    expect(sent[0].auth).toBe('Bearer tenant-token');
  });

  it('an operator area gets the identity token', async () => {
    renderAt('?area=user-management/settings');
    await type('{ __typename }');
    await waitFor(() => expect(runButton().disabled).toBe(false));
    fireEvent.click(runButton());
    await screen.findByTestId('explorer-result');
    expect(sent.map((s) => [s.url, s.auth])).toEqual([['/api/user-management/settings/graphql', 'Bearer identity-token']]);
  });

  it('the event-management admin API is reachable, on the identity token', async () => {
    renderAt('?area=event-management/admin');
    await waitFor(() => expect(schemaFetches).toContain(schemaUrl('event-management/admin')));
    await type('{ __typename }');
    await waitFor(() => expect(runButton().disabled).toBe(false));
    fireEvent.click(runButton());
    await screen.findByTestId('explorer-result');
    expect(sent.map((s) => [s.url, s.auth])).toEqual([['/api/event-management/admin/graphql', 'Bearer identity-token']]);
  });
});

describe('authorization failures read as a refusal, not an outage', () => {
  it('a FORBIDDEN answer names the missing authority', async () => {
    apiAnswer = () =>
      json({ errors: [{ message: 'forbidden: missing required authority', extensions: { code: 'FORBIDDEN' } }] });
    renderAt();
    await type(VALID);
    fireEvent.click(runButton());
    expect(await screen.findByTestId('explorer-error-forbidden')).toBeTruthy();
    expect(screen.getByText(/does not grant the authority/)).toBeTruthy();
  });

  it('a 401 says the sign-in was not accepted', async () => {
    apiAnswer = () => new Response('', { status: 401 });
    renderAt();
    await type(VALID);
    fireEvent.click(runButton());
    expect(await screen.findByTestId('explorer-error-unauthenticated')).toBeTruthy();
  });

  it('an area that does not answer is unreachable, not forbidden', async () => {
    apiAnswer = () => new Response('', { status: 503 });
    renderAt();
    await type(VALID);
    fireEvent.click(runButton());
    expect(await screen.findByTestId('explorer-error-unreachable')).toBeTruthy();
  });
});

describe('a partial result keeps its data beside its errors', () => {
  it('shows the completed field and the failure, from one request', async () => {
    apiAnswer = () =>
      json({
        data: { created: { token: 'new-device' }, other: null },
        errors: [{ message: 'other failed', path: ['other'] }],
      });
    renderAt();
    await type(VALID);
    fireEvent.click(runButton());
    const partial = await screen.findByTestId('explorer-result-partial');
    expect(partial.textContent).toContain('new-device');
    expect(screen.getByTestId('explorer-error-failed').textContent).toContain('other failed');
    expect(sent).toHaveLength(1);
  });
});

describe('a locally invalid document is never sent', () => {
  it('neither the button nor the keyboard shortcut dispatches it', async () => {
    renderAt();
    const el = await type('{ deviceStatesByDeviceToken { nope } }');
    expect(screen.getByTestId('explorer-check').textContent).toMatch(/does not match the published schema/);
    expect(runButton().disabled).toBe(true);
    fireEvent.click(runButton());
    fireEvent.keyDown(el, { key: 'Enter', ctrlKey: true });
    await act(async () => {});
    expect(sent).toEqual([]);
  });

  it('nor is a valid document with variables that are not a JSON object', async () => {
    renderAt();
    const el = await type(VALID);
    fireEvent.change(screen.getByTestId('explorer-variables'), { target: { value: '[1, 2]' } });
    expect(screen.getByTestId('explorer-variables-invalid')).toBeTruthy();
    fireEvent.keyDown(el, { key: 'Enter', ctrlKey: true });
    await act(async () => {});
    expect(sent).toEqual([]);
  });

  it('a valid one is, with its variables', async () => {
    renderAt();
    const el = await type('query Q($t: [String!]!) { deviceStatesByDeviceToken(deviceTokens: $t) { __typename } }');
    fireEvent.change(screen.getByTestId('explorer-variables'), { target: { value: '{"t": ["d-1"]}' } });
    fireEvent.keyDown(el, { key: 'Enter', ctrlKey: true });
    await screen.findByTestId('explorer-result');
    expect(sent[0].body.variables).toEqual({ t: ['d-1'] });
  });
});
