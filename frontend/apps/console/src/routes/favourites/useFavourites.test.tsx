// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError } from '@devicechain/client';

const h = vi.hoisted(() => ({
  gql: vi.fn(),
  auth: { claims: { tenant: 'acme', username: 'dana@acme.test', authorities: ['device:read'], scopeAnchors: [] as string[] }, identityToken: 'one' },
}));
vi.mock('@devicechain/client', async (orig) => ({ ...(await orig<typeof import('@devicechain/client')>()), gql: h.gql }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => h.auth }));

import { NAV, navLeaves } from '@/routes/AppSidebar';
import { pageKey, useFavouritePins, useFavouriteRecords, type Favourite } from './useFavourites';

const HOME: Favourite = { kind: 'PAGE', key: 'home' };
const PUMP: Favourite = { kind: 'DEVICE', key: '12' };
const VALVE: Favourite = { kind: 'DEVICE', key: '13' };
const BOARD: Favourite = { kind: 'DASHBOARD', key: '7' };

const refused = (message: string, extensions?: Record<string, unknown>) => new GraphQLRequestError(message, 200, [{ message, extensions }]);
const FORBIDDEN = refused('forbidden: missing required authority', { code: 'FORBIDDEN' });
const LATER = 'This server does not offer this yet. It is available after the upgrade finishes.';

type Answer = unknown | ((variables: Record<string, unknown>) => unknown);
/** Answers each operation by the field it asks for. */
function serve(answers: Record<string, Answer>) {
  h.gql.mockImplementation(async (_area: string, doc: unknown, variables: Record<string, unknown>) => {
    const field = Object.keys(answers).find((name) => String(doc).includes(`${name}(`) || String(doc).includes(`${name} {`))!;
    const answer = answers[field];
    const value = typeof answer === 'function' ? await answer(variables) : answer;
    if (value instanceof Error) throw value;
    return { [field]: value };
  });
}
const calls = (area: string) => h.gql.mock.calls.filter(([to]) => to === area);

beforeEach(() => {
  h.gql.mockReset();
  h.auth = { ...h.auth, identityToken: 'one' };
});

describe('page keys', () => {
  it('gives every sidebar destination a key of its own that the server accepts', () => {
    const keys = navLeaves(NAV).map(({ href }) => pageKey(href));
    expect(keys).toContain('home');
    expect(keys).toContain('updates-artifacts');
    expect(new Set(keys).size).toBe(keys.length);
    expect(keys.filter((key) => !/^[a-zA-Z][a-zA-Z0-9_-]{0,63}$/.test(key))).toEqual([]);
  });
});

describe('the pins', () => {
  it('are read once, and follow the list the server answers to a change', async () => {
    serve({ myFavourites: [HOME], setFavourite: [PUMP, HOME] });
    const { result, rerender } = renderHook(useFavouritePins);
    await waitFor(() => expect(result.current.pins).toEqual([HOME]));
    await act(() => result.current.set(PUMP, true));
    rerender();
    expect(result.current.pins).toEqual([PUMP, HOME]);
    expect(calls('user-management').map(([, , variables]) => variables)).toEqual([undefined, { target: PUMP, pinned: true }]);
  });

  it('take one change at a time', async () => {
    let answer!: (pins: Favourite[]) => void;
    serve({ myFavourites: [HOME], setFavourite: () => new Promise((resolve) => { answer = resolve; }) });
    const { result } = renderHook(useFavouritePins);
    await waitFor(() => expect(result.current.pins).toBeDefined());
    let first!: Promise<void>;
    act(() => { first = result.current.set(PUMP, true); });
    await act(() => result.current.set(HOME, false));
    await waitFor(() => expect(calls('user-management')).toHaveLength(2));
    await act(async () => { answer([PUMP, HOME]); await first; });
    expect(result.current.pins).toEqual([PUMP, HOME]);
  });

  it('stay as they were when the server refuses a change', async () => {
    serve({ myFavourites: [HOME], setFavourite: refused('too many', { code: 'LIMIT_EXCEEDED' }) });
    const { result } = renderHook(useFavouritePins);
    await waitFor(() => expect(result.current.pins).toBeDefined());
    await act(() => expect(result.current.set(PUMP, true)).rejects.toThrow('too many'));
    expect(result.current.pins).toEqual([HOME]);
  });

  it('are unavailable, not failed, to a session that has no list', async () => {
    serve({ myFavourites: FORBIDDEN });
    const { result } = renderHook(useFavouritePins);
    expect(result.current.unavailable).toBe(false);
    await waitFor(() => expect(result.current.unavailable).toBe(true));
    expect(result.current).toMatchObject({ pins: undefined, error: null });
  });

  it('say that a service of the previous release has none yet, and can be read again', async () => {
    serve({ myFavourites: refused('Cannot query field "myFavourites" on type "Query".') });
    const { result } = renderHook(useFavouritePins);
    await waitFor(() => expect(result.current.error).toBe(LATER));
    serve({ myFavourites: [HOME], setFavourite: refused('Cannot query field "setFavourite" on type "Mutation".') });
    act(() => result.current.retry());
    await waitFor(() => expect(result.current.pins).toEqual([HOME]));
    // The next request can still reach an old pod.
    await act(() => expect(result.current.set(PUMP, true)).rejects.toThrow(LATER));
    expect(result.current.pins).toEqual([HOME]);
  });
});

describe('the names of pinned records', () => {
  const open = (pins: Favourite[]) => renderHook(() => useFavouriteRecords(pins));
  const settled = async (result: { current: ReturnType<typeof useFavouriteRecords> }) => {
    await waitFor(() => expect(result.current.current).toBeDefined());
    return result.current.current!;
  };

  it('take one request for each kind that has a pin, however many there are', async () => {
    serve({
      devicesById: [{ id: '12', token: 'pump-12', name: 'North pump' }, { id: '13', token: 'valve-13', name: null }],
      dashboards: { results: [{ id: '7', token: 'ops', name: 'Operations' }] },
    });
    const { DEVICE, DASHBOARD } = await settled(open([HOME, PUMP, BOARD, VALVE]).result);
    expect(DEVICE.records.get('12')).toEqual({ token: 'pump-12', name: 'North pump' });
    expect(DEVICE.records.get('13')).toEqual({ token: 'valve-13', name: null });
    expect(DASHBOARD.records.get('7')).toEqual({ token: 'ops', name: 'Operations' });
    expect(calls('device-management').map(([, , variables]) => variables)).toEqual([{ ids: ['12', '13'] }]);
    expect(calls('dashboard-management').map(([, , { criteria }]) => criteria)).toEqual([{ ids: ['7'], pageNumber: 1, pageSize: 1, name: null }]);
  });

  it('ask nothing when only pages are pinned', async () => {
    await settled(open([HOME]).result);
    expect(h.gql).not.toHaveBeenCalled();
  });

  it('never belong to another record that took over the token', async () => {
    // Dashboard 7 was deleted, and 9 was created under its token.
    serve({ dashboards: { results: [{ id: '9', token: 'ops', name: 'Someone else' }] } });
    expect((await settled(open([BOARD]).result)).DASHBOARD.records.size).toBe(0);
  });

  it('are missing, not failed, for a kind this person may not read', async () => {
    serve({ devicesById: FORBIDDEN });
    const { DEVICE } = await settled(open([PUMP]).result);
    expect(DEVICE).toEqual({ records: new Map() });
  });

  it('of one kind stay readable when the other service fails or is of the previous release', async () => {
    serve({
      devicesById: [{ id: '12', token: 'pump-12', name: 'North pump' }],
      dashboards: refused('Field "ids" is not defined by type "DashboardSearchCriteria".'),
    });
    const { DEVICE, DASHBOARD } = await settled(open([PUMP, BOARD]).result);
    expect(DEVICE.records.size).toBe(1);
    expect(DASHBOARD.records.size).toBe(0);
    expect((DASHBOARD.error as Error).message).toBe(LATER);
  });

  it('go at once when the session changes, and a late answer to the old one is dropped', async () => {
    const answers: ((devices: unknown[]) => void)[] = [];
    serve({ devicesById: () => new Promise((resolve) => { answers.push(resolve); }) });
    const { result, rerender } = open([PUMP]);
    await waitFor(() => expect(answers).toHaveLength(1));
    h.auth = { ...h.auth, claims: { ...h.auth.claims, scopeAnchors: ['customer:north'] } };
    rerender();
    await waitFor(() => expect(answers).toHaveLength(2));
    await act(async () => answers[1]([]));
    await act(async () => answers[0]([{ id: '12', token: 'pump-12', name: 'North pump' }]));
    expect((await settled(result)).DEVICE.records.size).toBe(0);

    await act(async () => { result.current.refetch(); });
    await waitFor(() => expect(answers).toHaveLength(3));
    await act(async () => answers[2]([{ id: '12', token: 'pump-12', name: 'North pump' }]));
    expect((await settled(result)).DEVICE.records.size).toBe(1);
    h.auth = { ...h.auth, identityToken: 'two' };
    rerender();
    expect(result.current).toMatchObject({ data: null, current: undefined });
  });
});
