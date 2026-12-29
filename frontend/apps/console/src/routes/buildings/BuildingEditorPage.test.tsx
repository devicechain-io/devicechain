// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The editor over a faked service, with the real client, API and document modules under it.
import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { setAuthTokenGetter } from '@devicechain/client';

const h = vi.hoisted(() => ({ claims: { username: 'ann', authorities: ['*'] as string[], scopeAnchors: [] as string[] } }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: h.claims, isAuthenticated: true }) }));

import { stopTenantWork } from '@/auth/tenantSession';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { uploadPicture, thisSession } from '@/lib/api/buildings';
import BuildingEditorPage from './BuildingEditorPage';
import { PictureImport } from './PictureImport';
import type { WorkerAnswer } from './picture.worker';
import { draft, plan } from './fixtures.testutil';

type Answer = (variables: Record<string, any>) => unknown;
let on: Record<string, Answer>;
let sent: { op: string; variables: Record<string, any> }[];
let puts: string[];
let put: () => Promise<Response>;
let workers: { onmessage?: (event: { data: WorkerAnswer }) => void; terminate: ReturnType<typeof vi.fn>; postMessage: ReturnType<typeof vi.fn> }[];
const stored = { token: 'pic-2', sha256: 'x', widthPx: 500, heightPx: 400 };
const cleaned = { png: new Blob(['png']), sha256: 'a'.repeat(64), widthPx: 500, heightPx: 400 };

beforeEach(() => {
  h.claims = { username: 'ann', authorities: ['*'], scopeAnchors: [] };
  sent = []; puts = []; workers = [];
  put = async () => Response.json(stored);
  on = {
    BuildingByToken: () => ({ buildingsByToken: [plan().building] }),
    BuildingDraft: () => ({ buildingDraft: JSON.stringify(draft()) }),
  };
  setAuthTokenGetter(async () => 'ann');
  vi.stubGlobal('Worker', class {
    terminate = vi.fn();
    postMessage = vi.fn();
    constructor() { workers.push(this as never); }
  });
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    if (init.method === 'PUT') { puts.push(url); return put(); }
    if (url.includes('/pictures/')) return new Response(new Blob(['png'], { type: 'image/png' }), { headers: { 'Content-Type': 'image/png' } });
    const { query, variables } = JSON.parse(init.body as string) as { query: string; variables: Record<string, unknown> };
    const op = /(?:query|mutation) (\w+)/.exec(query)![1];
    sent.push({ op, variables });
    const answer = (await on[op](variables)) as object;
    return Response.json('errors' in answer ? answer : { data: answer });
  }));
  URL.createObjectURL = vi.fn(() => 'blob:floor');
  URL.revokeObjectURL = vi.fn();
});
afterEach(() => { cleanup(); setAuthTokenGetter(null); vi.unstubAllGlobals(); vi.useRealTimers(); });

const show = () => render(
  <MemoryRouter initialEntries={['/buildings/hq/edit']}><ConfirmProvider><Routes><Route path="/buildings/:token/edit" element={<BuildingEditorPage />} /></Routes></ConfirmProvider></MemoryRouter>,
);
const tab = async (name: string) => { const to = await screen.findByRole('tab', { name }); fireEvent.mouseDown(to, { button: 0 }); };
const pick = () => fireEvent.change(document.querySelector('input[type=file]')!, { target: { files: [new File(['x'], 'floor.jpg')] } });
const answer = (data: WorkerAnswer) => act(async () => workers[workers.length - 1].onmessage!({ data }));

it('a chosen picture is cleaned in a worker, stored under its content, and waits for its scale', async () => {
  show();
  await tab('Picture and scale');
  pick();
  expect(screen.getByText('Preparing the picture…')).toBeTruthy();
  await answer({ picture: cleaned });
  expect(puts).toEqual([`/api/device-management/buildings/hq/pictures/${'a'.repeat(64)}`]);
  expect(workers[0].terminate).toHaveBeenCalled();
  expect(await screen.findByText('You have changes that are not saved.')).toBeTruthy();
});

it('a refused file says why and sends nothing', async () => {
  show();
  await tab('Picture and scale');
  pick();
  await answer({ problem: 'pixels' });
  expect(screen.getByText(/more than 20 million pixels/)).toBeTruthy();
  expect(puts).toEqual([]);
});

it('a picture stored after a tenant switch does not reach the next session', async () => {
  let release!: (response: Response) => void;
  put = () => new Promise((resolve) => { release = resolve; });
  const onStored = vi.fn();
  render(<PictureImport building="hq" session={thisSession()} replaces={false} onStored={onStored} />);
  pick();
  await answer({ picture: cleaned });
  await waitFor(() => expect(puts).toHaveLength(1));
  await act(async () => { stopTenantWork(); release(Response.json(stored)); });
  expect(onStored).not.toHaveBeenCalled();
});

it.each([
  ['a lost answer', [() => Promise.reject(new TypeError('network')), async () => Response.json(stored)], stored.token, 2],
  ['a busy server', [async () => new Response('', { status: 409 }), async () => new Response('', { status: 503 }), async () => Response.json(stored)], stored.token, 3],
  ['a refused picture', [async () => new Response('', { status: 422 })], 'refused', 1],
  ['no right', [async () => new Response('', { status: 403 })], 'forbidden', 1],
  ['no server at all', [() => Promise.reject(new TypeError('network'))], 'unreachable', 4],
] as [string, (() => Promise<Response>)[], string, number][])('sends the same picture again after %s', async (_, answers, want, times) => {
  put = () => (answers.length > 1 ? answers.shift()! : answers[0])();
  const got = await uploadPicture('hq', cleaned, thisSession(), new AbortController().signal, 1);
  expect(typeof got === 'string' ? got : got.token).toBe(want);
  expect(puts).toHaveLength(times);
  expect(new Set(puts).size).toBe(1);
});

it('without the right to change devices nothing is asked', async () => {
  h.claims = { username: 'ann', authorities: ['device:read'], scopeAnchors: [] };
  show();
  expect(screen.getByText(/You cannot change buildings/)).toBeTruthy();
  expect(sent).toEqual([]);
});

it('without the right to read positions the picture is not asked for, and corners can still be typed', async () => {
  h.claims = { username: 'ann', authorities: ['device:read', 'device:write'], scopeAnchors: [] };
  show();
  expect(await screen.findByText(/You cannot see the floor picture/)).toBeTruthy();
  fireEvent.click(await screen.findByRole('button', { name: /^Cold store/ }));
  expect(screen.getByRole('spinbutton', { name: 'Corner 1, metres to the right' })).toBeTruthy();
  expect(vi.mocked(fetch).mock.calls.filter(([url]) => String(url).includes('/pictures/'))).toEqual([]);
});
