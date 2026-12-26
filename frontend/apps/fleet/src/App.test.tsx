// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import { routes } from './App';
import { locales } from './i18n/config';
import { browserSession, MemorySession, type ProviderSession } from './provider';
import type { AdoptionPlan, Instance } from './contract.generated';
import de from './i18n/locales/de/fleet.json';
import en from './i18n/locales/en/fleet.json';
import es from './i18n/locales/es/fleet.json';
import zh from './i18n/locales/zh-CN/fleet.json';

const instance: Instance = {
  id: 'one', mode: 'discovered', desiredGeneration: 4, ready: 'True', stale: false, connected: true,
  binding: { clusterId: 'east', enrollmentUid: 'enrollment', instanceName: 'Factory', instanceUid: 'uid' },
  observedAt: '2026-12-17T15:00:00Z', observationAgeSeconds: 12,
};
const plan: AdoptionPlan = {
  action: 'adopt', project: 'alpha', actor: { issuer: 'issuer', subject: 'viewer' },
  binding: instance.binding, expectedGeneration: 4, release: 'v2', mode: 'observeOnly',
  resolvedAreas: ['automation'], expiresAt: '2020-12-17T15:00:00Z', digest: 'a'.repeat(64),
};
const session = new MemorySession('test-provider-identity');

async function open(path: string, responses: unknown[], identity: ProviderSession = session) {
  const send = vi.fn<typeof fetch>(async () => {
    const value = responses.shift();
    return value instanceof Response ? value : Response.json(value);
  });
  vi.stubGlobal('fetch', send);
  const router = createMemoryRouter(routes(identity), { initialEntries: [path] });
  // Wait for loaders and actions, then let act flush the route's commit and effects.
  async function finishNavigation(start: () => void) {
    await act(async () => {
      start();
      if (router.state.initialized && router.state.navigation.state === 'idle') return;
      await new Promise<void>(resolve => {
        const unsubscribe = router.subscribe(({ initialized, navigation }) => {
          if (!initialized || navigation.state !== 'idle') return;
          unsubscribe();
          resolve();
        });
      });
    });
  }
  await finishNavigation(() => render(<RouterProvider router={router} />));
  return { send, finishNavigation };
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function chooseOption(name: string, option: string) {
  fireEvent.click(screen.getByRole('combobox', { name }));
  fireEvent.click(screen.getByRole('option', { name: option }));
}

it('offers sign-in without reading inventory on a signed-out deep link', async () => {
  const { send } = await open('/projects/alpha/instances/one/plan', [], new MemorySession());
  expect(screen.getByRole('heading').textContent).toBe(en.signedOut);
  expect(screen.getByText(en.signIn).closest('form')?.getAttribute('action')).toBe('/auth/login/builtin');
  expect(new FormData(screen.getByText(en.signIn).closest('form')!).get('returnTo')).toBe('/projects/alpha/instances/one/plan');
  expect(screen.queryByText(en.signInExternal)).toBeNull();
  expect(screen.queryByRole('textbox')).toBeNull();
  expect(send).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: en.dark }));
  expect(document.documentElement.classList.contains('dark')).toBe(true);
  chooseOption(en.language, 'Español');
  expect(screen.getByRole('heading').textContent).toBe(es.signedOut);
  chooseOption(es.language, '简体中文');
  expect(screen.getByRole('heading').textContent).toBe(zh.signedOut);
  chooseOption(zh.language, 'Deutsch');
  expect(screen.getByRole('heading').textContent).toBe(de.signedOut);
  expect(document.documentElement.lang).toBe('de');
  chooseOption(de.language, 'English');
  expect(screen.getByRole('heading').textContent).toBe(en.signedOut);
});

it('keeps every locale complete', () => {
  function keys(catalog: object): string[] {
    return Object.entries(catalog).flatMap(([key, value]) => {
      if (typeof value === 'object' && value) return keys(value).map(child => key + '.' + child);
      expect(typeof value).toBe('string');
      expect(value.trim()).not.toBe('');
      expect(value).not.toMatch(/[?\uFFFD]/);
      return [key];
    });
  }
  for (const catalog of [es, zh, de]) expect(keys(catalog).sort()).toEqual(keys(en).sort());
});

it('filters, pages, and switches projects without carrying old rows or cursors', async () => {
  const page = { items: [{ ...instance, stale: true }], nextAfter: 'cursor&1' };
  const { send, finishNavigation } = await open('/', [page, page, { items: [] }, page, { items: [] }]);
  const choose = (name: string) => {
    fireEvent.change(screen.getByLabelText(en.projectId), { target: { value: name } });
    fireEvent.click(screen.getByText(en.open));
  };
  await finishNavigation(() => choose('alpha'));
  const stale = screen.getByText(en.health.stale);
  expect(stale.classList.contains('text-success')).toBe(false);
  expect(screen.getByText(/12 sec/)).toBeTruthy();
  fireEvent.change(screen.getByLabelText(en.cluster), { target: { value: 'east' } });
  chooseOption(en.readiness, en.health.unknown);
  await finishNavigation(() => fireEvent.click(screen.getByText(en.filter)));
  await finishNavigation(() => fireEvent.click(screen.getByText(en.next)));
  expect(screen.getByText(en.empty)).toBeTruthy();
  expect(send.mock.calls[2][0]).toBe('/provider/v1/projects/alpha/instances?ready=Unknown&cluster=east&after=cursor%261&limit=25');
  await finishNavigation(() => fireEvent.click(screen.getByText(en.previous)));
  expect(screen.getByText('Factory')).toBeTruthy();
  await finishNavigation(() => fireEvent.click(screen.getByText(en.projects)));
  await finishNavigation(() => choose('beta'));
  expect(screen.getByText(en.empty)).toBeTruthy();
  expect(send.mock.calls[4][0]).toBe('/provider/v1/projects/beta/instances?limit=25');
  expect(screen.queryByText('Factory')).toBeNull();
  expect(JSON.stringify(localStorage)).not.toContain('test-provider-identity');
});

it('shows capabilities, then the exact observe-only digest and expiry without execution controls', async () => {
  const { send, finishNavigation } = await open('/', [
    { items: [instance] }, instance,
    { mode: 'discovered', executableActions: [], reason: 'NotExecutableInThisBuild' },
    instance, plan,
  ]);
  fireEvent.change(screen.getByLabelText(en.projectId), { target: { value: 'alpha' } });
  await finishNavigation(() => fireEvent.click(screen.getByText(en.open)));
  await finishNavigation(() => fireEvent.click(screen.getByText('Factory')));
  expect(screen.getByText(en.changes.adoptFirst)).toBeTruthy();
  await finishNavigation(() => fireEvent.click(screen.getByText(en.review)));
  expect(screen.getByText(plan.digest)).toBeTruthy();
  expect(screen.getByText(en.modes.observeOnly)).toBeTruthy();
  expect(screen.getByText(en.expired)).toBeTruthy();
  expect(document.querySelector('time')?.dateTime).toBe(plan.expiresAt);
  expect(screen.queryAllByRole('button')).toHaveLength(1); // theme only
  expect(send.mock.calls[4][0]).toBe('/provider/v1/projects/alpha/instance-plans');
});

it('refuses a substituted plan and never posts for a stale target', async () => {
  const path = '/projects/alpha/instances/one/plan';
  await open(path, [instance, { ...plan, project: 'other' }]);
  expect(screen.getByText(en.error.staleBinding)).toBeTruthy();
  expect(screen.queryByText(plan.digest)).toBeNull();
  cleanup();
  await open(path, [{ ...instance, spec: { provider: 'local', managed: false, imageVersion: 'v1.18.0' } }, livePlan()]);
  expect(screen.getByText(en.error.staleBinding)).toBeTruthy();
  expect(screen.queryByText(en.accept)).toBeNull();
  cleanup();
  const { send } = await open(path, [{ ...instance, stale: true }]);
  expect(screen.getByText(en.error.staleBinding)).toBeTruthy();
  expect(send).toHaveBeenCalledTimes(1);
});

const livePlan = () => ({ ...plan, expiresAt: new Date(Date.now() + 120_000).toISOString() });

it('binds the session in memory, accepts the reviewed digest and reloads observe-only inventory', async () => {
  const bootstrap = vi.fn(async () => Response.json({ binding: 'tab-proof', subject: 'operator', expires: Math.floor(Date.now() / 1000) + 300 }));
  const identity = await browserSession('complete', bootstrap);
  expect(bootstrap).toHaveBeenCalledWith('/auth/session', expect.objectContaining({ credentials: 'same-origin' }));
  const { send, finishNavigation } = await open('/projects/alpha/instances/one/plan', [
    instance, livePlan(), new Response(null, { status: 204 }),
    { ...instance, mode: 'observeOnly' },
    { mode: 'observeOnly', executableActions: [], reason: 'NotExecutableInThisBuild' },
    { state: 'awaitingInstance', planDigest: plan.digest },
  ], identity);
  await finishNavigation(() => fireEvent.click(screen.getByRole('button', { name: en.accept })));
  expect(screen.getByText(en.changes.open)).toBeTruthy();
  expect(screen.getByText('operator')).toBeTruthy();
  expect(screen.getByText(en.modes.observeOnly)).toBeTruthy();
  expect(screen.queryByText(en.review)).toBeNull();
  expect(send.mock.calls.map(([path]) => path)).toEqual([
    '/provider/v1/projects/alpha/instances/one', '/provider/v1/projects/alpha/instance-plans',
    '/provider/v1/projects/alpha/instance-adoptions', '/provider/v1/projects/alpha/instances/one',
    '/provider/v1/projects/alpha/instances/one/capabilities',
    '/provider/v1/projects/alpha/instances/one/management',
  ]);
  expect(JSON.parse(String(send.mock.calls[2][1]?.body))).toEqual({ digest: plan.digest });
  for (const [, init] of send.mock.calls) {
    expect(init?.credentials).toBe('same-origin');
    expect(new Headers(init?.headers).get('X-Fleet-Session')).toBe('tab-proof');
  }
  expect(JSON.stringify(localStorage)).not.toContain('tab-proof');
  expect(JSON.stringify(sessionStorage)).not.toContain('tab-proof');
});

it.each([
  ['managed', { state: 'managed', planDigest: plan.digest }, en.modes.managed],
  ['released by its owner', { state: 'awaitingInstance', planDigest: plan.digest }, en.modes.observeOnly],
  ['on a provider that only observes', new Response(null, { status: 404 }), en.modes.observeOnly],
])('says what the provider may do with an adopted instance: %s', async (_, management, label) => {
  await open('/projects/alpha/instances/one', [
    { ...instance, mode: 'observeOnly' },
    { mode: 'observeOnly', executableActions: [], reason: 'NotExecutableInThisBuild' }, management,
  ]);
  expect(screen.getByText(label)).toBeTruthy();
});

it.each([401, 403, 404, 409, 200])('fails loudly on refused or unexpected acceptance status %i', async status => {
  const { send, finishNavigation } = await open('/projects/alpha/instances/one/plan', [
    instance, livePlan(), Response.json({ code: 'StaleBinding' }, { status }),
  ]);
  await finishNavigation(() => fireEvent.click(screen.getByRole('button', { name: en.accept })));
  expect(screen.getByRole('alert')).toBeTruthy();
  expect(screen.queryByText(en.accept)).toBeNull();
  expect(send).toHaveBeenCalledTimes(3);
});

it('shows the external issuer error code on the sign-in page', async () => {
  const identity = await browserSession('failed', async () =>
    new Response(null, { status: 204, headers: { 'X-Fleet-External': 'true' } }), 'unauthorized_client');
  await open('/', [], identity);
  expect(screen.getByRole('alert').textContent).toBe(en.error.issuer.replace('{{code}}', 'unauthorized_client'));
});

it.each([null, 'failed'])('offers only configured login routes after %s', async result => {
  const identity = await browserSession(result, async () =>
    new Response(null, { status: 204, headers: { 'X-Fleet-External': 'true' } }));
  const { send } = await open('/', [], identity);
  if (result) expect(screen.getByRole('alert').textContent).toBe(en.error.signIn);
  let languageLabel = en.language;
  for (const [code, messages] of [['es', es], ['zh-CN', zh], ['de', de], ['en', en]] as const) {
    chooseOption(languageLabel, locales[code]);
    languageLabel = messages.language;
    for (const [label, mode] of [[messages.signIn, 'builtin'], [messages.signInExternal, 'external']]) {
      const form = screen.getByText(label).closest('form');
      expect(form?.method).toBe('post');
      expect(form?.getAttribute('action')).toBe('/auth/login/' + mode);
    }
  }
  expect(send).not.toHaveBeenCalled();
});

it('never loads project data after failed sign-in or session bootstrap', async () => {
  for (const result of [
    await browserSession('failed', async () => new Response(null, { status: 204 })),
    await browserSession('complete', async () => new Response(null, { status: 204 })),
    await browserSession(null, async () => new Response(null, { status: 401 })),
    await browserSession(null, async () => Response.json({ binding: 'stale', expires: 1 })),
  ]) {
    const { send } = await open('/projects/alpha/instances', [], result);
    expect(screen.getByRole('alert')).toBeTruthy();
    expect(send).not.toHaveBeenCalled();
    cleanup();
  }
});

it.each([401, 503])('removes an open plan when session revalidation returns %i', async status => {
  const identity = await browserSession(null, async () => Response.json({
    subject: 'operator', binding: 'binding', expires: Math.floor(Date.now() / 1000) + 120,
  }));
  const { send } = await open('/projects/alpha/instances/one/plan', [
    instance, livePlan(), new Response(null, { status }),
  ], identity);
  expect(screen.getByRole('button', { name: en.accept })).toBeTruthy();
  await act(async () => {
    fireEvent(document, new Event('visibilitychange'));
    expect(send).toHaveBeenNthCalledWith(3, '/auth/session', expect.anything());
    await send.mock.results[2].value;
  });
  expect(screen.getByRole('alert').textContent).toBe(status === 401 ? en.error.unauthorized : en.error.unavailable);
  expect(screen.queryByText(plan.digest)).toBeNull();
  expect(screen.queryByText(en.accept)).toBeNull();
  expect(send).toHaveBeenCalledTimes(3);
  if (status === 401) {
    expect(identity.binding).toBeUndefined();
    expect(screen.queryByText('operator')).toBeNull();
    expect(screen.queryByText(en.signOut)).toBeNull();
    expect(screen.getByText(en.signIn)).toBeTruthy();
  } else {
    expect(identity.binding).toBe('binding');
    expect(screen.getByText(en.retry)).toBeTruthy();
    expect(screen.queryByText(en.signIn)).toBeNull();
  }
});

it('clears the browser identity on project refusal', async () => {
  const identity = await browserSession(null, async () => Response.json({
    subject: 'operator', binding: 'binding', expires: Math.floor(Date.now() / 1000) + 120,
  }));
  await open('/projects/alpha/instances', [new Response(null, { status: 401 })], identity);
  expect(screen.getByText(en.signIn)).toBeTruthy();
  expect(identity.subject).toBeUndefined();
  expect(screen.queryByText(en.signOut)).toBeNull();
});
