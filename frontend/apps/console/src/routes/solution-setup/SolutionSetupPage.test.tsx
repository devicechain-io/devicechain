// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The page end to end around the real form, dashboard builder and saved setup. Faked: the service
// calls, and the board's drawing (its definition is checked in recipe.test.ts).
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({
  authorities: ['*'], compile: vi.fn(), stage: vi.fn(), profile: vi.fn(), type: vi.fn(), get: vi.fn(), create: vi.fn(),
}));
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: { tenant: 'acme', username: 'ann', authorities: h.authorities } }),
}));
vi.mock('@/lib/api/solution-setup', async (original) => ({
  ...(await original<typeof import('@/lib/api/solution-setup')>()), compileSolution: h.compile,
}));
vi.mock('@/lib/api/device-management', () => ({ getDeviceProfile: h.profile, getDeviceType: h.type }));
vi.mock('@/lib/api/solution-devices', () => ({ stageSolutionDevices: h.stage }));
vi.mock('@/lib/api/dashboards', () => ({ getDashboard: h.get, createDashboard: h.create }));
vi.mock('@devicechain/widgets', async (original) => ({
  ...(await original<typeof import('@devicechain/widgets')>()), DashboardRenderer: () => <div>board preview</div>,
}));
vi.mock('@/components/ui/token-field', () => ({
  TokenField: (p: { value: string; onChange: (v: string) => void }) => (
    <input aria-label="ID" value={p.value} onChange={(e) => p.onChange(e.target.value)} />
  ),
}));

import { GraphQLRequestError } from '@devicechain/client';
import SolutionSetupPage from './SolutionSetupPage';

const page = () => render(<MemoryRouter><SolutionSetupPage /></MemoryRouter>);
const press = (name: string) => fireEvent.click(screen.getByRole('button', { name }));
const bundle = '{"version":1,"profile":{"token":"cold-1"}}';
const checks = [{ alarmKey: 'too-warm', expect: 'RAISES', value: 8.1, seconds: 600, passed: true }];

beforeEach(() => {
  vi.resetAllMocks();
  window.localStorage.clear();
  h.authorities = ['*'];
  h.compile.mockResolvedValue({ deviceBundleJson: bundle, checks, diagnostics: [] });
  for (const read of [h.profile, h.type, h.get]) read.mockResolvedValue(null);
});
afterEach(cleanup);

async function toReview() {
  page();
  press('Cold room');
  fireEvent.change(screen.getByLabelText('ID'), { target: { value: 'cold-1' } });
  press('Test and review');
  await screen.findByRole('button', { name: 'Approve and create' });
}

describe('setting up a solution', () => {
  it('creates nothing before approval, then exactly what was shown', async () => {
    await toReview();
    expect(JSON.parse(h.compile.mock.calls[0][0])).toMatchObject({ token: 'cold-1', dashboard: 'overview' });
    expect(screen.getByText('8.1 °C for 600 s: alarm raised')).toBeTruthy();
    expect(screen.getByText('board preview')).toBeTruthy();
    expect(h.stage).not.toHaveBeenCalled();
    expect(h.create).not.toHaveBeenCalled();

    press('Approve and create');
    await screen.findByText('Cold room is ready as a draft');
    expect(h.stage).toHaveBeenCalledWith(expect.any(String), bundle);
    expect(h.create).toHaveBeenCalledWith(expect.objectContaining({ token: 'cold-1', name: 'Cold room' }));
    expect(screen.getByRole('link', { name: /Publish the device profile/ }).getAttribute('href')).toBe('/device-profiles/cold-1');
  });

  it('finishes after a reload what was cut short, under the same request', async () => {
    h.create.mockRejectedValueOnce(new Error('connection lost'));
    await toReview();
    press('Approve and create');
    await screen.findByText('connection lost');
    cleanup();
    page();
    expect(screen.getByText(/You approved Cold room/)).toBeTruthy();
    press('Finish creating');
    await screen.findByText('Cold room is ready as a draft');
    expect(h.stage).toHaveBeenCalledTimes(1);
    expect(h.create.mock.calls[0]).toEqual(h.create.mock.calls[1]);
  });

  it('refuses to create when an alarm failed its test', async () => {
    h.compile.mockResolvedValue({ deviceBundleJson: bundle, checks: [{ ...checks[0], passed: false }], diagnostics: [] });
    await toReview();
    press('Approve and create');
    expect(h.stage).not.toHaveBeenCalled();
  });

  it('names the field a refused recipe must change', async () => {
    h.compile.mockResolvedValue({ deviceBundleJson: null, checks: [], diagnostics: [{ path: 'alarms[1].threshold', code: 'REQUIRED' }] });
    page();
    press('Cold room');
    press('Test and review');
    expect((await screen.findByRole('alert')).textContent).toContain('Alarm 2 · Limit: Fill this in.');
  });

  it('stops before approval when the ID is taken', async () => {
    h.type.mockResolvedValue({ token: 'cold-1' });
    page();
    press('Cold room');
    fireEvent.change(screen.getByLabelText('ID'), { target: { value: 'cold-1' } });
    press('Test and review');
    await screen.findByText(/cold-1 is already used/);
    expect(screen.queryByRole('button', { name: 'Approve and create' })).toBeNull();
  });

  it('says so while a service is still the previous release', async () => {
    const message = 'Cannot query field "compileSolution" on type "Query".';
    h.compile.mockRejectedValue(new GraphQLRequestError(message, 200, [{ message }]));
    page();
    press('Cold room');
    press('Test and review');
    await waitFor(() => expect(screen.getByText(/still being upgraded/)).toBeTruthy());
  });

  it('is not offered without both write permissions', () => {
    h.authorities = ['device:write'];
    page();
    expect(screen.getByText(/You need permission/)).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Cold room' })).toBeNull();
  });
});
