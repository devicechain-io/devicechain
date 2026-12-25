// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The hub's fleet total, through its real reader and the real token decode: the question reaches the
// network once with an abort signal, and what it answers belongs to whoever the access token says is
// signed in -- a second person on the same hub is asked afresh, never handed the first one's total.

import { beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({
  token: null as string | null,
  sums: [] as number[],
  gql: vi.fn(),
}));

vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, resolveAuthToken: async () => h.token, gql: (...args: unknown[]) => h.gql(...args) };
});

import { invalidateAuthSession } from '@devicechain/client';
import { DashboardHub } from './hub';

const b64 = (o: unknown) => btoa(JSON.stringify(o)).replace(/=+$/, '').replace(/\+/g, '-').replace(/\//g, '_');
const jwt = (username: string, authorities: string[] = ['state:read'], tenant = 'acme') =>
  `${b64({ alg: 'none' })}.${b64({ tenant, username, roles: [], authorities, typ: 'access' })}.sig`;

const answer = (sum: number) => ({
  fleetLatestMeasurement: {
    sum,
    average: sum,
    min: sum,
    max: sum,
    count: 1,
    unit: 'L',
    asOf: '2026-12-19T10:00:00Z',
    coverage: { visibleMembers: 1, contributing: 1, stale: 0, missing: 0 },
  },
});
const request = { target: { kind: 'group' as const, token: 'tanks' }, name: 'fuel', maxAgeSeconds: 3600 };
const hub = () => new DashboardHub({ resolver: { devicesForAnchor: vi.fn(), deviceExists: vi.fn() } as never });

beforeEach(() => {
  h.gql.mockReset();
  h.token = jwt('alice');
  h.gql.mockImplementation(async () => answer(h.gql.mock.calls.length * 100));
});

describe("the hub's fleet total", () => {
  it('asks the device-state area once, with an abort signal, for the target the card names', async () => {
    const out = await hub().fleetLatest(request);
    expect(out.ok && out.value.sum).toBe(100);
    expect(h.gql).toHaveBeenCalledTimes(1);
    const [, , variables, options] = h.gql.mock.calls[0]!;
    expect(variables).toEqual({ target: { groupToken: 'tanks' }, name: 'fuel', maxAgeSeconds: 3600 });
    expect(options.signal).toBeInstanceOf(AbortSignal);
  });

  it("does not hand one signed-in person's total to the next, inside the refresh floor", async () => {
    const shared = hub();
    const a = await shared.fleetLatest(request);
    expect((await shared.fleetLatest(request)).ok).toBe(true);
    expect(h.gql).toHaveBeenCalledTimes(1);
    h.token = jwt('bob');
    const b = await shared.fleetLatest(request);
    expect(h.gql).toHaveBeenCalledTimes(2);
    expect(a.ok && a.value.sum).toBe(100);
    expect(b.ok && b.value.sum).toBe(200);
  });

  it('clears a cached total on a new sign-in with identical claims', async () => {
    const shared = hub();
    await shared.fleetLatest(request);
    invalidateAuthSession();
    const fresh = await shared.fleetLatest(request);
    expect(fresh.ok && fresh.value.sum).toBe(200);
  });

  it('treats a change in what the same person may see as another viewer', async () => {
    const shared = hub();
    await shared.fleetLatest(request);
    h.token = jwt('alice', ['state:read', 'device:read']);
    await shared.fleetLatest(request);
    expect(h.gql).toHaveBeenCalledTimes(2);
  });

  it('asks nothing for a signed-out viewer', async () => {
    const shared = hub();
    h.token = null;
    expect(await shared.fleetLatest(request)).toEqual({ ok: false, code: 'CANCELLED', retry: 'later' });
    expect(h.gql).not.toHaveBeenCalled();
  });
});
