// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import { routes } from './App';
import { MemorySession } from './provider';
import type { AdoptionPlan, Instance } from './contract.generated';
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

function open(path: string, responses: unknown[], identity = session) {
  const send = vi.fn<typeof fetch>(async () => Response.json(responses.shift()));
  vi.stubGlobal('fetch', send);
  const router = createMemoryRouter(routes(identity), { initialEntries: [path] });
  render(<RouterProvider router={router} />);
  return send;
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it('does not contact the provider or offer a login on a signed-out deep link', async () => {
  const send = open('/projects/alpha/instances/one/plan', [], new MemorySession());
  expect(screen.getByRole('heading').textContent).toBe(en.signedOut);
  expect(screen.queryByRole('textbox')).toBeNull();
  expect(send).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: en.dark }));
  expect(document.documentElement.classList.contains('dark')).toBe(true);
  const language = screen.getByRole('combobox');
  fireEvent.change(language, { target: { value: 'es' } });
  await screen.findByText(es.signedOut);
  fireEvent.change(language, { target: { value: 'zh-CN' } });
  await screen.findByText(zh.signedOut);
  fireEvent.change(language, { target: { value: 'en' } });
  await screen.findByText(en.signedOut);
});

it('keeps every locale complete', () => {
  function keys(catalog: object): string[] {
    return Object.entries(catalog).flatMap(([key, value]) =>
      typeof value === 'string' && value.trim() ? [key] : keys(value).map(child => key + '.' + child));
  }
  for (const catalog of [es, zh]) expect(keys(catalog).sort()).toEqual(keys(en).sort());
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
  const send = open(path, [{ ...instance, stale: true }]);
  await screen.findByText(en.error.staleBinding);
  expect(send).toHaveBeenCalledTimes(1);
});
