// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The creation against the real client: only the network is faked, so what is asserted is which
// tenant's credential each request would carry.
import { setAuthTokenGetter } from '@devicechain/client';
import { afterEach, expect, it, vi } from 'vitest';
import { invalidateTenantSession } from '@/auth/tenantSession';
import { approve, createSolution, type ApprovedPlan } from './attempt';

afterEach(() => {
  setAuthTokenGetter(null);
  vi.unstubAllGlobals();
});

it('sends nothing to the tenant entered while the devices were being created', async () => {
  let tenant = 'a';
  setAuthTokenGetter(async () => tenant);
  const sent: [string, string][] = [];
  let answer = (_: Response) => {};
  vi.stubGlobal('fetch', vi.fn((_url: string, init: RequestInit) => {
    const { query } = JSON.parse(init.body as string) as { query: string };
    sent.push([/(?:query|mutation) (\w+)/.exec(query)![1], (init.headers as Record<string, string>).Authorization]);
    if (query.includes('stageSolutionDevices')) return new Promise<Response>((resolve) => { answer = resolve; });
    return Promise.resolve(Response.json({ data: { dashboard: null, createDashboard: { token: 'cold' } } }));
  }));

  const saved: ApprovedPlan[] = [];
  const creation = createSolution(approve('cold', 'Cold', '', '{}', '{}'), (p) => saved.push(p));
  await vi.waitFor(() => expect(sent).toHaveLength(1));
  tenant = 'b';
  invalidateTenantSession();
  answer(Response.json({ data: { stageSolutionDevices: { profileToken: 'cold', deviceTypeToken: 'cold', replayed: false } } }));

  await expect(creation).rejects.toThrow('session changed');
  expect(sent).toEqual([['StageSolutionDevices', 'Bearer a']]);
  expect(saved).toHaveLength(1); // The first tenant's record knows its devices exist.
});
