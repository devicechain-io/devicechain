// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import { routes } from './App';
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

function open(path: string, responses: unknown[], identity: ProviderSession = session) {
  const send = vi.fn<typeof fetch>(async () => {
    const value = responses.shift();
    return value instanceof Response ? value : Response.json(value);
  });
  vi.stubGlobal('fetch', send);
  const router = createMemoryRouter(routes(identity), { initialEntries: [path] });
  render(<RouterProvider router={router} />);
  return send;
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it('offers sign-in without reading inventory on a signed-out deep link', async () => {
  const send = open('/projects/alpha/instances/one/plan', [], new MemorySession());
  expect(screen.getByRole('heading').textContent).toBe(en.signedOut);
  expect(screen.getByText(en.signIn).closest('form')?.getAttribute('action')).toBe('/auth/login/builtin');
  expect(new FormData(screen.getByText(en.signIn).closest('form')!).get('returnTo')).toBe('/projects/alpha/instances/one/plan');
  expect(screen.queryByText(en.signInExternal)).toBeNull();
  expect(screen.queryByRole('textbox')).toBeNull();
  expect(send).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: en.dark }));
  expect(document.documentElement.classList.contains('dark')).toBe(true);
  const language = screen.getByRole('combobox');
  fireEvent.change(language, { target: { value: 'es' } });
  await screen.findByText(es.signedOut);
  fireEvent.change(language, { target: { value: 'zh-CN' } });
  await screen.findByText(zh.signedOut);
  fireEvent.change(language, { target: { value: 'de' } });
  await screen.findByText(de.signedOut);
  expect(document.documentElement.lang).toBe('de');
  fireEvent.change(language, { target: { value: 'en' } });
  await screen.findByText(en.signedOut);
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
  const send = open('/', [page, page, { items: [] }, page, { items: [] }]);
  const choose = (name: string) => {
    fireEvent.change(screen.getByLabelText(en.projectId), { target: { value: name } });
    fireEvent.click(screen.getByText(en.open));
  };
  choose('alpha');
  const stale = await screen.findByText(en.health.stale);
  expect(stale.classList.contains('text-success')).toBe(false);
  expect(screen.getByText(/12 sec/)).toBeTruthy();
  fireEvent.change(screen.getByLabelText(en.cluster), { target: { value: 'east' } });
  fireEvent.change(screen.getByLabelText(en.readiness), { target: { value: 'Unknown' } });
  fireEvent.click(screen.getByText(en.filter));
  fireEvent.click(await screen.findByText(en.next));
  await screen.findByText(en.empty);
  expect(send.mock.calls[2][0]).toBe('/provider/v1/projects/alpha/instances?ready=Unknown&cluster=east&after=cursor%261&limit=25');
  fireEvent.click(screen.getByText(en.previous));
  await screen.findByText('Factory');
  fireEvent.click(screen.getByText(en.projects));
  choose('beta');
  await screen.findByText(en.empty);
  expect(send.mock.calls[4][0]).toBe('/provider/v1/projects/beta/instances?limit=25');
  expect(screen.queryByText('Factory')).toBeNull();
  expect(JSON.stringify(localStorage)).not.toContain('test-provider-identity');
});

it('shows capabilities, then the exact observe-only digest and expiry without execution controls', async () => {
  const send = open('/', [
    { items: [instance] }, instance,
    { mode: 'discovered', executableActions: [], reason: 'NotExecutableInThisBuild' },
    instance, plan,
  ]);
  fireEvent.change(screen.getByLabelText(en.projectId), { target: { value: 'alpha' } });
  fireEvent.click(screen.getByText(en.open));
  fireEvent.click(await screen.findByText('Factory'));
  await screen.findByText(en.error.disabled);
  fireEvent.click(screen.getByText(en.review));
  await screen.findByText(plan.digest);
  expect(screen.getByText(en.modes.observeOnly)).toBeTruthy();
  expect(screen.getByText(en.expired)).toBeTruthy();
  expect(document.querySelector('time')?.dateTime).toBe(plan.expiresAt);
  expect(screen.queryAllByRole('button')).toHaveLength(1); // theme only
  expect(send.mock.calls[4][0]).toBe('/provider/v1/projects/alpha/instance-plans');
});

it('refuses a substituted plan and never posts for a stale target', async () => {
  const path = '/projects/alpha/instances/one/plan';
  open(path, [instance, { ...plan, project: 'other' }]);
  await screen.findByText(en.error.staleBinding);
  expect(screen.queryByText(plan.digest)).toBeNull();
  cleanup();
  open(path, [{ ...instance, spec: { provider: 'local', managed: false, imageVersion: 'v1.18.0' } }, livePlan()]);
  await screen.findByText(en.error.staleBinding);
  expect(screen.queryByText(en.accept)).toBeNull();
  cleanup();
  const send = open(path, [{ ...instance, stale: true }]);
  await screen.findByText(en.error.staleBinding);
  expect(send).toHaveBeenCalledTimes(1);
});

const livePlan = () => ({ ...plan, expiresAt: new Date(Date.now() + 120_000).toISOString() });

it('binds the session in memory, accepts the reviewed digest and reloads observe-only inventory', async () => {
  const bootstrap = vi.fn(async () => Response.json({ binding: 'tab-proof', subject: 'operator', expires: Math.floor(Date.now() / 1000) + 300 }));
  const identity = await browserSession('complete', bootstrap);
  expect(bootstrap).toHaveBeenCalledWith('/auth/session', expect.objectContaining({ credentials: 'same-origin' }));
  const send = open('/projects/alpha/instances/one/plan', [
    instance, livePlan(), new Response(null, { status: 204 }),
    { ...instance, mode: 'observeOnly' },
    { mode: 'observeOnly', executableActions: [], reason: 'NotExecutableInThisBuild' },
  ], identity);
  fireEvent.click(await screen.findByText(en.accept));
  await screen.findByText(en.error.disabled);
  expect(screen.getByText('operator')).toBeTruthy();
  expect(screen.getByText(en.modes.observeOnly)).toBeTruthy();
  expect(screen.queryByText(en.review)).toBeNull();
  expect(send.mock.calls.map(([path]) => path)).toEqual([
    '/provider/v1/projects/alpha/instances/one', '/provider/v1/projects/alpha/instance-plans',
    '/provider/v1/projects/alpha/instance-adoptions', '/provider/v1/projects/alpha/instances/one',
    '/provider/v1/projects/alpha/instances/one/capabilities',
  ]);
  expect(JSON.parse(String(send.mock.calls[2][1]?.body))).toEqual({ digest: plan.digest });
  for (const [, init] of send.mock.calls) {
    expect(init?.credentials).toBe('same-origin');
    expect(new Headers(init?.headers).get('X-Fleet-Session')).toBe('tab-proof');
  }
  expect(JSON.stringify(localStorage)).not.toContain('tab-proof');
  expect(JSON.stringify(sessionStorage)).not.toContain('tab-proof');
});

it.each([401, 403, 404, 409, 200])('fails loudly on refused or unexpected acceptance status %i', async status => {
  const send = open('/projects/alpha/instances/one/plan', [
    instance, livePlan(), Response.json({ code: 'StaleBinding' }, { status }),
  ]);
  fireEvent.click(await screen.findByText(en.accept));
  await screen.findByRole('alert');
  expect(screen.queryByText(en.accept)).toBeNull();
  expect(send).toHaveBeenCalledTimes(3);
});

it('shows the external issuer error code on the sign-in page', async () => {
  const identity = await browserSession('failed', async () =>
    new Response(null, { status: 204, headers: { 'X-Fleet-External': 'true' } }), 'unauthorized_client');
  open('/', [], identity);
  expect(screen.getByRole('alert').textContent).toBe(en.error.issuer.replace('{{code}}', 'unauthorized_client'));
});

it.each([null, 'failed'])('offers only configured login routes after %s', async result => {
  const identity = await browserSession(result, async () =>
    new Response(null, { status: 204, headers: { 'X-Fleet-External': 'true' } }));
  const send = open('/', [], identity);
  if (result) expect(screen.getByRole('alert').textContent).toBe(en.error.signIn);
  const language = screen.getByRole('combobox');
  for (const [code, messages] of [['es', es], ['zh-CN', zh], ['de', de], ['en', en]] as const) {
    fireEvent.change(language, { target: { value: code } });
    for (const [label, mode] of [[messages.signIn, 'builtin'], [messages.signInExternal, 'external']]) {
      const form = (await screen.findByText(label)).closest('form');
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
    const send = open('/projects/alpha/instances', [], result);
    await screen.findByRole('alert');
    expect(send).not.toHaveBeenCalled();
    cleanup();
  }
});

it.each([401, 503])('removes an open plan when session revalidation returns %i', async status => {
  const identity = await browserSession(null, async () => Response.json({
    subject: 'operator', binding: 'binding', expires: Math.floor(Date.now() / 1000) + 120,
  }));
  const send = open('/projects/alpha/instances/one/plan', [
    instance, livePlan(), new Response(null, { status }),
  ], identity);
  await screen.findByText(en.accept);
  fireEvent(document, new Event('visibilitychange'));
  await screen.findByRole('alert');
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
  open('/projects/alpha/instances', [new Response(null, { status: 401 })], identity);
  await screen.findByText(en.signIn);
  expect(identity.subject).toBeUndefined();
  expect(screen.queryByText(en.signOut)).toBeNull();
});
