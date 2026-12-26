// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ stage: vi.fn(), get: vi.fn(), create: vi.fn() }));
vi.mock('@/lib/api/device-management', () => ({ getDeviceProfile: vi.fn(), getDeviceType: vi.fn() }));
vi.mock('@/lib/api/solution-devices', () => ({ stageSolutionDevices: h.stage }));
vi.mock('@/lib/api/dashboards', () => ({ getDashboard: h.get, createDashboard: h.create }));

import { approve, createSolution, DashboardDiffersError, loadSetup, saveSetup, setupKey, type ApprovedPlan } from './attempt';
import type { Recipe } from './recipe';

const plan = approve('cold', 'Cold', '', '{"version":1}', '{"title":"Cold","widgets":[{"id":"a","type":"x"}]}');
const owned = { ownsSession: expect.any(Function) };
const stored = { name: 'Cold', definition: '{ "widgets": [{"type":"x","id":"a"}], "title": "Cold" }' };

beforeEach(() => {
  vi.resetAllMocks();
  window.localStorage.clear();
});

describe('creating an approved plan', () => {
  it('creates the devices, then the dashboard, and saves after each', async () => {
    h.get.mockResolvedValue(null);
    const saved: ApprovedPlan[] = [];
    await createSolution(plan, (p) => saved.push(p));
    expect(h.stage).toHaveBeenCalledWith(plan.requestId, '{"version":1}', owned);
    expect(h.create).toHaveBeenCalledWith(plan.dashboard, owned);
    expect(saved.map((p) => [p.devicesDone, p.dashboardDone])).toEqual([[true, undefined], [true, true]]);
  });

  it('sends the same request again when the first answer was lost', async () => {
    h.stage.mockRejectedValueOnce(new Error('network'));
    h.get.mockResolvedValue(null);
    await expect(createSolution(plan, () => {})).rejects.toThrow('network');
    expect(h.create).not.toHaveBeenCalled();
    await createSolution(plan, () => {});
    expect(h.stage.mock.calls[0].slice(0, 2)).toEqual(h.stage.mock.calls[1].slice(0, 2));
  });

  it('takes an identical dashboard as created, after asking again whether the devices are still there', async () => {
    h.get.mockResolvedValue(stored);
    const done = await createSolution({ ...plan, devicesDone: true }, () => {});
    expect(done.dashboardDone).toBe(true);
    expect(h.stage).toHaveBeenCalledTimes(1);
    expect(h.create).not.toHaveBeenCalled();
  });

  it.each([{ definition: '{"title":"Other"}' }, { description: 'Mine' }, { publishedVersion: 1 }])('leaves a different dashboard alone and says so: %o', async (other) => {
    h.get.mockResolvedValue({ ...stored, ...other });
    await expect(createSolution({ ...plan, devicesDone: true }, () => {})).rejects.toBeInstanceOf(DashboardDiffersError);
    expect(h.create).not.toHaveBeenCalled();
  });
});

describe('what the browser remembers', () => {
  const recipe: Recipe = { version: 1, token: 'cold', name: 'Cold', metrics: [], alarms: [], dashboard: 'overview' };

  it('is kept per tenant and person', () => {
    const claims = { tenant: 'a', username: 'ann', roles: [], authorities: [], typ: 'access' };
    saveSetup(setupKey(claims), { recipe, approved: plan });
    expect(loadSetup(setupKey(claims))?.approved).toEqual(plan);
    expect(loadSetup(setupKey({ ...claims, tenant: 'b' }))).toBeNull();
    expect(loadSetup(setupKey({ ...claims, username: 'bob' }))).toBeNull();
    saveSetup(setupKey(claims), null, plan.requestId);
    expect(loadSetup(setupKey(claims))).toBeNull();
  });

  it.each(['{', '7', '{"recipe":{"version":2}}', JSON.stringify({ recipe, approved: { requestId: 'x' } })])(
    'starts afresh over a damaged record: %s', (raw) => {
      window.localStorage.setItem('k', raw);
      expect(loadSetup('k')).toBeNull();
    });
});
