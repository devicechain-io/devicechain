// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import { routes } from './App';
import { createCommand, customerLink } from './placement';
import { MemorySession } from './provider';
import type { Instance, Placement, PlacementReservation } from './contract.generated';
import de from './i18n/locales/de/fleet.json';
import en from './i18n/locales/en/fleet.json';
import es from './i18n/locales/es/fleet.json';
import zh from './i18n/locales/zh-CN/fleet.json';

const text = en.tenants;
const west: Instance = {
  id: 'one', mode: 'observeOnly', desiredGeneration: 4, ready: 'True', stale: false, connected: true,
  binding: { clusterId: 'west', enrollmentUid: 'e1', instanceName: 'factory', instanceUid: 'u1' },
  observedAt: '2026-12-29T15:00:00Z', observationAgeSeconds: 3,
  spec: { provider: 'gke', managed: true, tls: true, host: 'west.example.org', mqttExposure: 'gateway', mqttHost: 'mqtt.west.example.org' },
};
const east: Instance = {
  ...west, id: 'two', binding: { ...west.binding, clusterId: 'east', instanceUid: 'u2' }, spec: { ...west.spec!, host: 'east.example.org' },
};
const active: Placement = {
  id: 'p1', token: 'acme-1', binding: west.binding, https: 'https://west.example.org', mqtt: 'mqtts://mqtt.west.example.org:8883',
  pending: false, instanceId: 'one', name: "O'Hara Mills", tier: 'silver', requestId: 'request-1',
  home: { link: 'available', instance: west },
};
const pending: Placement = { ...active, pending: true, https: '', mqtt: '', home: { link: 'inactive', confirmable: true, instance: west } };

type Post = { path: string; body?: PlacementReservation };
type Served = { placement?: Placement; instances?: Instance[]; post?: (post: Post) => Placement | Response };

// The provider as these pages see it. A Response with status 500 stands for any lost answer.
async function open(path: string, served: Served) {
  const posts: Post[] = [];
  const send = vi.fn<typeof fetch>(async (input, init) => {
    const target = String(input).replace('/provider/v1/projects/alpha', '');
    if (init?.method === 'POST') {
      const post = { path: target, body: init.body ? JSON.parse(String(init.body)) : undefined };
      posts.push(post);
      const answer = served.post!(post);
      return answer instanceof Response ? answer : Response.json(answer);
    }
    if (target.startsWith('/instances?')) return Response.json({ items: served.instances ?? [west, east] });
    const instance = (served.instances ?? [west, east]).find(({ id }) => target === '/instances/' + id);
    if (instance) return Response.json(instance);
    // Only a read says how the instance is. A write's answer does not.
    const read = served.placement && { home: pending.home, ...served.placement };
    if (target.startsWith('/placements?')) return Response.json({ items: read ? [read] : [] });
    if (read && target.startsWith('/placements/')) return Response.json(read);
    return Response.json({ code: 'NotFound' }, { status: 404 });
  });
  vi.stubGlobal('fetch', send);
  const router = createMemoryRouter(routes(new MemorySession('provider-secret')), { initialEntries: ['/projects/alpha/' + path] });
  render(<RouterProvider router={router} />);
  await screen.findByRole('heading', { level: 1 });
  return { posts, send, router };
}

const refused = (code: string, status = 409) => Response.json({ code }, { status });
const lost = () => new Response(null, { status: 500 });
const button = (name: string) => screen.getByRole<HTMLButtonElement>('button', { name });
const click = async (name: string) => act(async () => { fireEvent.click(button(name)); });
const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const anchors = () => screen.queryAllByRole('link').map(link => link.getAttribute('href')!).filter(href => !href.startsWith('/'));

async function reserve() {
  type(text.name, ' Acme ');
  type(text.tier, 'silver');
  fireEvent.click(screen.getByRole('combobox', { name: en.instance }));
  fireEvent.click(screen.getByRole('option', { name: 'factory · west' }));
  await click(text.reserveSend);
}
async function confirm(tier: string) {
  type(text.tierThere, tier);
  await click(text.confirmSend);
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  sessionStorage.clear();
});

it.each([['pending', pending], ['abandoned', { ...pending, retiredAt: '2026-12-29T15:00:00Z' }],
  ['retired', { ...active, retiredAt: '2026-12-29T15:00:00Z' }]] as const)('never shows a customer link for a %s tenant', async (state, placement) => {
  await open('tenants/p1', { placement });
  expect(screen.getByText(text.states[state])).toBeTruthy();
  expect(anchors()).toEqual([]);
  expect(document.body.textContent).not.toContain('https://');
  expect(screen.queryByText(text.link)).toBeNull();
  // Not even where a provider answered with addresses it should have held back.
  expect(customerLink({ ...placement, https: active.https, home: active.home })).toBeUndefined();
});

it('links only to the https address the provider approved for that instance', async () => {
  expect(customerLink(active)).toBe('https://west.example.org');
  for (const https of ['http://west.example.org', 'https://west.example.org/path', 'https://a@evil.example', '']) {
    expect(customerLink({ ...active, https })).toBeUndefined();
  }
});

// What the list says and what the tenant's page shows and copies must never differ.
const bound = west.binding;
const time = new Date(west.observedAt!).toLocaleString('en');
const hidden = { ...west, ready: 'Unknown', stale: true } as const;
it.each([
  ['healthy', active.home, 'ready', undefined],
  ['rebuilt under the same name', { link: 'rebuilt', instance: hidden }, 'stale', 'rebuilt'],
  ['removed', { link: 'removed', instance: hidden }, 'stale', 'removed'],
  ['enrolled again', { link: 'reenrolled', instance: hidden }, 'stale', 'reenrolled'],
  ['stale', { link: 'stale', instance: hidden }, 'stale', 'stale'],
  ['disconnected', { link: 'disconnected', instance: { ...hidden, connected: false } }, 'disconnected', 'disconnected'],
  ['not ready', { link: 'notReady', instance: { ...west, ready: 'False' } }, 'notReady', 'notReady'],
  ['not adopted', { link: 'notAdopted', instance: west }, 'ready', 'notAdopted'],
  ['at another address', { link: 'addressChanged', instance: west }, 'ready', 'addressChanged'],
  ['never reported', { link: 'unknown' }, 'unknown', 'unknown'],
  ['without a verdict', undefined, 'unknown', 'unknown'],
  ['with a verdict this page does not know', { link: 'later' as 'unknown', instance: west }, 'ready', 'unknown'],
  // A provider that contradicts itself is not trusted.
  ['available but stale', { link: 'available', instance: hidden }, 'stale', 'unknown'],
  ['available but unknown', { link: 'available' }, 'unknown', 'unknown'],
  ['available on another instance', { link: 'available', instance: { ...west, binding: { ...bound, instanceUid: 'new' } } }, 'ready', 'unknown'],
  ['available under another enrollment', { link: 'available', instance: { ...west, binding: { ...bound, enrollmentUid: 'e2' } } }, 'ready', 'unknown'],
] as [string, Placement['home'], keyof typeof en.health, keyof typeof text.noLink | undefined][])(
  'agrees in the list and on the page about an instance that is %s', async (_, home, health, reason) => {
    const placement = { ...active, home };
    await open('tenants', { placement });
    expect(screen.getByRole('cell', { name: reason ? text.linkHidden : text.linkShown })).toBeTruthy();
    expect(screen.getByRole('cell', { name: en.health[health] })).toBeTruthy();
    cleanup();
    await open('tenants/p1', { placement });
    expect(screen.getByText(en.health[health])).toBeTruthy();
    if (reason) {
      expect(screen.getByText(text.noLink[reason].replace('{{time}}', time))).toBeTruthy();
      expect(anchors()).toEqual([]);
      expect(screen.queryByRole('button', { name: text.copyLink })).toBeNull();
      expect(document.body.textContent).not.toContain('https://');
    } else {
      expect(anchors()).toEqual(['https://west.example.org']);
      expect(button(text.copyLink)).toBeTruthy();
    }
    // The entry itself is unchanged and can still be retired.
    expect(screen.getByText(text.states.active)).toBeTruthy();
    expect(button(text.retire.title)).toBeTruthy();
  });

it('opens and copies the plain link, and sends the instance nothing of the provider', async () => {
  const writeText = vi.fn(async () => {});
  vi.stubGlobal('navigator', Object.assign(Object.create(navigator), { clipboard: { writeText } }));
  const { send } = await open('tenants/p1', { placement: active });
  expect(anchors()).toEqual(['https://west.example.org']);
  expect(screen.getByRole('link', { name: 'factory' }).getAttribute('href')).toBe('/projects/alpha/instances/one');
  expect(screen.getByRole('link', { name: 'https://west.example.org' }).getAttribute('rel')).toBe('noopener noreferrer');
  await click(text.copyLink);
  expect(writeText).toHaveBeenCalledWith('https://west.example.org');
  expect(screen.getByText(text.copied)).toBeTruthy();
  for (const [url] of send.mock.calls) expect(String(url)).toMatch(/^\/provider\/v1\/projects\/alpha\//);
  expect(document.body.innerHTML).not.toContain('provider-secret');
});

it('reserves on the chosen instance and then shows the exact command', async () => {
  const served: Served = { post: ({ body }) => served.placement = { ...body!, pending: true, https: '', mqtt: '' } };
  const { posts, router } = await open('reserve', served);
  await click(text.reserveSend);
  expect(screen.getByRole('alert').textContent).toBe(text.refused.InvalidRequest);
  expect(posts).toEqual([]);
  await reserve();
  const { body } = posts[0];
  expect(body).toMatchObject({ name: 'Acme', tier: 'silver', instanceId: 'one', binding: west.binding, https: active.https, mqtt: active.mqtt });
  expect(router.state.location.pathname).toBe('/projects/alpha/tenants/' + body!.id);
  expect(screen.getByText(`dcctl tenant create --server west.example.org --tls --id ${body!.token} --name 'Acme' --tier silver ` +
    '--email "$OPERATOR_EMAIL" --password "$OPERATOR_PASSWORD"')).toBeTruthy();
  expect(createCommand(pending, 'h')).toContain(`--name 'O'\\''Hara Mills' `);
  expect(sessionStorage.length).toBe(0);
});

it('after a lost reply offers only to look again or repeat the same request, even after a reload', async () => {
  const served: Served = { post: lost };
  const first = await open('reserve', served);
  await reserve();
  const stuck = () => {
    expect(screen.getByRole('alert').textContent).toBe(text.lost);
    expect(screen.queryByRole('combobox', { name: en.instance })).toBeNull();
    expect(screen.queryByRole('textbox')).toBeNull();
    expect(screen.queryByText('east')).toBeNull();
  };
  stuck();
  cleanup();
  const { posts, router } = await open('reserve', served);
  stuck();
  await click(text.lookAgain);
  expect(screen.getByRole('alert').textContent).toBe(text.absent);
  await click(text.sendAgain);
  stuck();
  expect(posts).toEqual(first.posts);
  served.placement = { ...posts[0].body!, pending: true, https: '', mqtt: '' };
  await click(text.lookAgain);
  expect(router.state.location.pathname).toBe('/projects/alpha/tenants/' + posts[0].body!.id);
  expect(posts).toHaveLength(1);
});

it('treats another tenant’s answer as unknown, and a first refusal as final', async () => {
  let answer: Placement | Response = refused('StaleBinding');
  await open('reserve', { post: () => answer });
  await reserve();
  expect(screen.getByRole('alert').textContent).toBe(text.refused.StaleBinding);
  answer = pending;
  await reserve();
  expect(screen.getByRole('alert').textContent).toBe(text.lost);
  answer = refused('PlacementConflict');
  await click(text.sendAgain);
  expect(screen.getByRole('alert').textContent).toBe(text.refused.PlacementConflict);
  expect(button(text.reserveSend)).toBeTruthy();
});

// The lost original may still arrive when the instance is ready again, beside a second reservation elsewhere.
it('keeps an unresolved request when repeating it is refused because of the instance', async () => {
  let answer: Placement | Response = lost();
  const served: Served = { post: () => answer };
  const { posts, router } = await open('reserve', served);
  await reserve();
  answer = refused('StaleBinding');
  await click(text.sendAgain);
  expect(screen.getAllByRole('alert').map(alert => alert.textContent)).toEqual([text.lost, text.refused.StaleBinding]);
  expect(screen.queryByRole('button', { name: text.reserveSend })).toBeNull();
  expect(sessionStorage.length).toBe(1);
  served.placement = { ...posts[0].body!, pending: true, https: '', mqtt: '' };
  await click(text.lookAgain);
  expect(router.state.location.pathname).toBe('/projects/alpha/tenants/' + posts[0].body!.id);
  expect(posts[1]).toEqual(posts[0]);
  expect(sessionStorage.length).toBe(0);
});

it('never shows a confirmation with the wrong tier as a success', async () => {
  let answer: Placement | Response = refused('PlacementConflict');
  const served: Served = { placement: pending, post: () => answer };
  const { posts } = await open('tenants/p1', served);
  await confirm('gold');
  expect(screen.getByRole('alert').textContent).toBe(text.refused.WrongTier);
  expect(posts).toEqual([]);
  await confirm('silver');
  expect(screen.getByRole('alert').textContent).toBe(text.refused.PlacementConflict);
  for (const wrong of [{ ...active, tier: 'gold' }, lost()]) {
    answer = wrong;
    await confirm('silver');
    expect(screen.getByRole('alert').textContent).toBe(text.lostChange);
    expect(screen.queryByText(text.states.active)).toBeNull();
  }
  served.post = () => served.placement = active;
  await confirm('silver');
  expect(posts.at(-1)).toEqual({ path: '/placements/confirm', body: { ...active, pending: undefined, home: undefined } });
  expect(screen.getByText(text.states.active)).toBeTruthy();
  expect(anchors()).toEqual(['https://west.example.org']);
});

// The provider answers NotFound for a missing permission and for an entry or instance it no longer finds.
it('does not blame only the permission when a confirmation is not found', async () => {
  await open('tenants/p1', { placement: pending, post: () => refused('NotFound', 404) });
  await confirm('silver');
  expect(screen.getByRole('alert').textContent).toBe(text.refused.NotFound);
  expect(screen.queryByText(text.states.active)).toBeNull();
  for (const [locale, permission, instance] of [
    [en, 'permission', 'instance'], [es, 'permiso', 'instancia'], [de, 'Berechtigung', 'Instanz'], [zh, '权限', '实例'],
  ] as const) {
    expect(locale.tenants.refused.NotFound).toContain(permission);
    expect(locale.tenants.refused.NotFound).toContain(instance);
  }
});

it('offers no creation or confirmation on an instance that is not ready', async () => {
  await open('tenants/p1', { placement: pending, instances: [{ ...west, stale: true }] });
  expect(screen.getByText(text.notEligible)).toBeTruthy();
  expect(screen.queryByText(text.confirm)).toBeNull();
  cleanup();
  // It looks healthy, but its addresses are no longer the reserved ones, which only the provider knows.
  await open('tenants/p1', { placement: { ...pending, home: { link: 'inactive', instance: west } } });
  expect(screen.getByText(text.notEligible)).toBeTruthy();
  expect(document.body.textContent).not.toContain('dcctl');
  expect(screen.queryByText(text.confirm)).toBeNull();
  cleanup();
  await open('reserve', { instances: [{ ...west, mode: 'discovered' }] });
  expect(screen.getByText(text.noInstances)).toBeTruthy();
});

it.each([['abandon', pending], ['retire', active]] as const)('will %s only when asked twice', async (kind, placement) => {
  const served: Served = { placement, post: () => served.placement = { ...placement, retiredAt: '2026-12-29T15:00:00Z' } };
  const { posts } = await open('tenants/p1', served);
  await click(text[kind].title);
  expect(posts).toEqual([]);
  await click(text[kind].send);
  expect(posts).toEqual([{ path: `/placements/p1/${kind}`, body: undefined }]);
  expect(screen.getByText(text.states[kind === 'abandon' ? 'abandoned' : 'retired'])).toBeTruthy();
  expect(screen.queryByRole('button', { name: text[kind].title })).toBeNull();
});

it('asks again when a reservation becomes active while its abandonment is being confirmed', async () => {
  const served: Served = { placement: pending, post: () => refused('NotFound', 404) };
  const { posts, router } = await open('tenants/p1', served);
  await click(text.abandon.title);
  expect(button(text.abandon.send)).toBeTruthy();
  served.placement = active;
  await act(async () => { await router.revalidate(); });
  expect(screen.getByText(text.states.active)).toBeTruthy();
  expect(screen.queryByRole('button', { name: text.retire.send })).toBeNull();
  expect(button(text.retire.title)).toBeTruthy();
  expect(posts).toEqual([]);
});

it('lists where each tenant lives, and leads to the other sections', async () => {
  await open('tenants', { placement: { ...active, name: undefined, tier: undefined } });
  expect(screen.getByRole('link', { name: 'acme-1' }).getAttribute('href')).toBe('/projects/alpha/tenants/p1');
  expect(screen.getByRole('cell', { name: 'west' })).toBeTruthy();
  expect(screen.getByRole('link', { name: text.reserve }).getAttribute('href')).toBe('/projects/alpha/reserve');
  expect(screen.getByRole('link', { name: en.usage.open }).getAttribute('href')).toBe('/projects/alpha/usage');
  expect(screen.getByRole('link', { name: en.usage.toInstances }).getAttribute('href')).toBe('/projects/alpha/instances');
  expect(anchors()).toEqual([]);
});
