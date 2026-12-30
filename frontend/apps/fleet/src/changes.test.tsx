// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import { routes } from './App';
import { browserSession } from './provider';
import type { Instance, Management, Operation, Preflight } from './contract.generated';
import en from './i18n/locales/en/fleet.json';

const digest = 'a'.repeat(64);
const instance: Instance = {
  id: 'one', mode: 'observeOnly', desiredGeneration: 4, ready: 'True', stale: false, connected: true,
  binding: { clusterId: 'east', enrollmentUid: 'enrollment', instanceName: 'factory', instanceUid: 'uid' },
};
const ready: Preflight = {
  ready: true, currentRelease: 'v2.0.0', releases: ['v2.1.0', 'v2.2.0'], enableAreas: ['mcp'], disableAreas: ['automation'], problems: [],
};
const op: Operation = {
  id: 'op-1', action: 'Upgrade', release: 'v2.1.0', state: 'REQUESTED', requestedBy: 'ada',
  requestedAt: '2026-12-25T15:00:00Z', updatedAt: '2026-12-25T15:00:00Z',
  approval: { digest: 'sha256:terms', selfAfter: '2026-12-25T15:10:00Z', selfPhrase: '1 upgrade' },
};

type Served = { management?: Management | Response; preflight?: Preflight | Response; operations?: Operation[]; post?: (path: string) => Response };

// The provider as this page sees it. Each request reads the current state, as polling does.
async function open(served: Served, subject = 'bob') {
  const posts: { path: string; body: unknown }[] = [];
  const send = vi.fn<typeof fetch>(async (input, init) => {
    const path = String(input).replace('/provider/v1/projects/alpha/instances/one', '');
    if (init?.method === 'POST') {
      posts.push({ path, body: init.body ? JSON.parse(String(init.body)) : undefined });
      return served.post?.(path) ?? new Response(null, { status: 204 });
    }
    if (path === '') return Response.json(instance);
    if (path === '/capabilities') return Response.json({ mode: instance.mode, executableActions: [], reason: 'NotExecutableInThisBuild' });
    if (path === '/management') {
      const answer = served.management ?? { state: 'managed', planDigest: digest };
      return answer instanceof Response ? answer.clone() : Response.json(answer);
    }
    if (path.startsWith('/preflight')) {
      const answer = served.preflight ?? ready;
      return answer instanceof Response ? answer.clone() : Response.json(answer);
    }
    if (path === '/operations') return Response.json({ items: served.operations ?? [] });
    throw new Error('unexpected request ' + path);
  });
  vi.stubGlobal('fetch', send);
  const identity = await browserSession(null, async () => Response.json({
    subject, binding: 'binding', expires: Math.floor(Date.now() / 1000) + 240,
  }));
  const router = createMemoryRouter(routes(identity), { initialEntries: ['/projects/alpha/instances/one/changes'] });
  render(<RouterProvider router={router} />);
  await screen.findByRole('heading', { level: 1, name: en.changes.title.replace('{{name}}', 'factory') });
  return { posts, send, router };
}

const click = async (name: string, role = 'button') => act(async () => { fireEvent.click(screen.getByRole(role, { name })); });
function choose(name: string, option: string) {
  fireEvent.click(screen.getByRole('combobox', { name }));
  fireEvent.click(screen.getByRole('option', { name: option }));
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it('shows the owner the exact command, then lets the provider confirm', async () => {
  await open({ management: { state: 'awaitingInstance', planDigest: digest } });
  expect(screen.getByText(`dcctl executor manage factory --plan sha256:${digest}`)).toBeTruthy();
  expect(screen.queryByText(en.changes.request)).toBeNull();
  expect(screen.getAllByRole('navigation')[0].textContent).toMatch(/factory$/); // its name, not its ID
  cleanup();
  const { posts } = await open({ management: { state: 'awaitingProvider', planDigest: digest } });
  await click(en.changes.confirmManagement);
  expect(posts).toEqual([{ path: '/management', body: { digest } }]);
});

it('leads back to the instance', async () => {
  const { router } = await open({});
  await click(en.changes.back, 'link');
  expect(router.state.location.pathname).toBe('/projects/alpha/instances/one');
  expect(await screen.findByRole('heading', { level: 1, name: 'factory' })).toBeTruthy();
});

it('requests only a checked change, and repeats it under one identifier', async () => {
  let answers = 0;
  const { posts, send } = await open({ post: () => ++answers === 1 ? new Response(null, { status: 500 }) : Response.json(op) });
  const request = () => screen.getByRole<HTMLButtonElement>('button', { name: en.changes.send });
  expect(request().disabled).toBe(true);
  choose(en.release, 'v2.2.0');
  await click(en.changes.check);
  expect(send.mock.calls.map(([path]) => String(path)).some(path => path.endsWith('/preflight?action=Upgrade&release=v2.2.0'))).toBe(true);
  expect(screen.getByText(en.changes.ready)).toBeTruthy();
  await click(en.changes.send);
  expect(screen.getByRole('alert').textContent).toBe(en.error.unavailable);
  await click(en.changes.send);
  expect(posts).toHaveLength(2);
  expect(posts[1]).toEqual(posts[0]);
  expect(posts[0].body).toEqual({ requestId: expect.stringMatching(/^[0-9a-f-]{36}$/), action: 'Upgrade', release: 'v2.2.0' });
  choose(en.changes.kind, en.changes.kinds.disable);
  expect(request().disabled).toBe(true); // a new choice is checked again
  await click(en.changes.check);
  await click(en.changes.send);
  expect(posts[2].body).toMatchObject({ action: 'AreaChange', areaChange: { disable: 'automation' } });
  expect((posts[2].body as { requestId: string }).requestId).not.toBe((posts[0].body as { requestId: string }).requestId);
});

it('says what stands in the way, in words or in the executor’s own', async () => {
  await open({ preflight: { ...ready, ready: false, problems: [{ code: 'RunnerOffline' }, { code: 'NewReason', detail: 'The executor says so.' }] } });
  expect(screen.getByText(en.changes.problems.RunnerOffline)).toBeTruthy();
  expect(screen.getByText('The executor says so.')).toBeTruthy();
  await click(en.changes.check);
  expect(screen.getByRole<HTMLButtonElement>('button', { name: en.changes.send }).disabled).toBe(true);
});

it('asks for a new sign-in when an approval needs one', async () => {
  const { posts } = await open({ operations: [op], post: () => Response.json({ code: 'StepUpRequired' }, { status: 403 }) });
  expect(screen.queryByText(en.changes.request)).toBeNull(); // one change at a time
  expect(screen.getByText(en.changes.approveHelp)).toBeTruthy();
  await click(en.changes.approve);
  expect(posts).toEqual([{ path: '/operations/op-1/approvals', body: { digest: 'sha256:terms' } }]);
  const form = screen.getByRole('button', { name: en.changes.signInAgain }).closest('form')!;
  expect(form.getAttribute('action')).toBe('/auth/login/builtin');
  expect(new FormData(form).get('returnTo')).toBe('/projects/alpha/instances/one/changes');
});

it('lets a requester approve only after the wait and with the phrase', async () => {
  const button = () => screen.getByRole<HTMLButtonElement>('button', { name: en.changes.approve });
  const later = { ...op.approval!, selfAfter: new Date(Date.now() + 600_000).toISOString() };
  await open({ operations: [{ ...op, approval: later }] }, 'ada');
  expect(button().disabled).toBe(true);
  expect(screen.queryByLabelText(en.changes.phrase)).toBeNull();
  cleanup();
  const { posts } = await open({
    operations: [{ ...op, approval: { ...later, selfAfter: '2020-01-01T00:00:00Z' } }],
    post: () => Response.json({ operation: op, decision: { outcome: 'HOLD', code: 'NOT_APPROVED', detail: 'another approver exists' } }),
  }, 'ada');
  expect(button().disabled).toBe(true);
  fireEvent.change(screen.getByLabelText(en.changes.phrase), { target: { value: '1 upgrade' } });
  await click(en.changes.approve);
  expect(posts[0].body).toEqual({ digest: 'sha256:terms', phrase: '1 upgrade' });
  expect(screen.getByText(en.changes.held.replace('{{detail}}', 'another approver exists'))).toBeTruthy();
});

it('never calls an unknown outcome a success or a failure, and closes it only when told twice', async () => {
  const stuck: Operation = { ...op, state: 'DISPATCHED', approval: undefined, progress: { phase: 'Running', step: 'Moving the services', attention: 'OperationMissing' } };
  const { posts } = await open({ operations: [stuck], post: () => Response.json({ ...stuck, state: 'FAILED' }) });
  expect(screen.getByText(en.changes.operationStates.DISPATCHED)).toBeTruthy();
  expect(screen.getByText('Moving the services')).toBeTruthy();
  expect(screen.getByRole('alert').textContent).toContain('OperationMissing');
  await click(en.changes.close);
  expect(posts).toHaveLength(0);
  await click(en.changes.closeConfirm);
  expect(posts).toEqual([{ path: '/operations/op-1/close', body: undefined }]);
  cleanup();
  await open({ operations: [{ ...stuck, state: 'FAILED', reason: 'ClosedUnknownOutcome', progress: undefined }] });
  expect(screen.getByText(en.changes.operationStates.UNKNOWN)).toBeTruthy();
  expect(screen.queryByText(en.changes.operationStates.FAILED)).toBeNull();
});

it('shows how a change ended, and stays read-only where changes are off', async () => {
  await open({ operations: [
    { ...op, state: 'FAILED', approval: undefined, reason: 'InterruptedBeforeChange' },
    { ...op, id: 'op-2', state: 'FAILED', approval: undefined, reason: 'NotManaged' },
    { ...op, id: 'op-0', action: 'AreaChange', areaChange: { enable: ['mcp'] }, state: 'SUCCEEDED', approval: undefined, reason: 'Completed' },
  ] });
  expect(screen.getByText(en.changes.reasons.InterruptedBeforeChange)).toBeTruthy();
  expect(screen.getByText(en.changes.problems.NotManaged)).toBeTruthy();
  expect(screen.getByText('Enable mcp')).toBeTruthy();
  expect(screen.getByText(en.changes.request)).toBeTruthy();
  cleanup();
  await open({ preflight: Response.json({ code: 'NotExecutableInThisBuild' }, { status: 501 }) });
  expect(screen.getByText(en.changes.off)).toBeTruthy();
  expect(screen.queryByText(en.changes.request)).toBeNull();
});

it('says that a provider without management runs no changes', async () => {
  const missing = new Response(null, { status: 404 });
  await expect(open({ management: missing, preflight: missing })).rejects.toThrow();
  expect(screen.getByRole('alert').textContent).toBe(en.error.disabled);
});
