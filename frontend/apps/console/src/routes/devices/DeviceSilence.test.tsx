// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

const { credentials, failed, auth } = vi.hoisted(() => ({
  credentials: vi.fn(), failed: vi.fn(),
  auth: { claims: { authorities: ['*'], scopeAnchors: [] as string[] } },
}));
vi.mock('@/lib/api/credentials', () => ({ listDeviceCredentials: credentials }));
vi.mock('@/lib/api/ingest-failures', () => ({ listFailedEvents: failed }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => auth }));

import type { DeviceDetail } from '@/lib/api/device-management';
import type { DeviceState, DroppedMeasurement } from '@/lib/api/device-state';
import { DeviceSilence } from './DeviceSilence';

const HOUR = 3600_000;
const ago = (ms: number) => new Date(Date.now() - ms).toISOString();
const CREATED = ago(48 * HOUR);
const device = (over = {}) => ({ token: 'd1', name: 'Pump', enabled: true, createdAt: CREATED, gateway: null, aliases: [], ...over }) as unknown as DeviceDetail;
const state = (over = {}) => ({
  active: false, presenceSource: 'ASSERTED', lastActivityTime: ago(2 * HOUR), lastConnectTime: ago(3 * HOUR), lastDisconnectTime: ago(HOUR), ...over,
}) as unknown as DeviceState;
const TOKEN = { credentialType: 'ACCESS_TOKEN', enabled: true, expiresAt: null, certificate: null };
const refused = (n: number) => failed.mockResolvedValue({ results: n ? [{ reason: 'DECODE_FAILED' }] : [], pagination: { totalRecords: n } });

const openTab = vi.fn();
const show = (d: DeviceDetail, s: DeviceState | null, dropped: DroppedMeasurement[] | null = []) =>
  render(<MemoryRouter><DeviceSilence device={d} state={s} dropped={dropped} openTab={openTab} /></MemoryRouter>);
const steps = () => screen.getAllByRole('listitem').map((li) => li.querySelector('p')!.textContent);

beforeEach(() => {
  vi.clearAllMocks();
  auth.claims.authorities = ['*'];
  credentials.mockResolvedValue([TOKEN]);
  refused(0);
});
afterEach(cleanup);

it('stops at the first problem and offers the place that solves it', async () => {
  credentials.mockResolvedValue([{ ...TOKEN, expiresAt: ago(HOUR) }]);
  refused(4);
  show(device(), state());
  expect(await screen.findByText('All of them are disabled or expired.')).toBeTruthy();
  expect(steps()).toEqual(['It is enabled', 'It has no valid credential', 'Its connection', 'Rejected events', 'Its metric keys']);
  expect(screen.getAllByText('Not checked: solve the problem above first.')).toHaveLength(3);
  fireEvent.click(screen.getByRole('button', { name: 'Show the credentials' }));
  expect(openTab).toHaveBeenCalledWith('credentials');
});

it('says so when nothing is wrong on this side', async () => {
  show(device(), state({ presenceSource: 'INFERRED' }));
  await waitFor(() => expect(steps()).toEqual([
    'It is enabled', 'It has a valid credential', 'Its connection', 'No event of it was rejected', 'Its metric keys are stored',
  ]));
  expect(screen.getByText(/No problem was found on this side/)).toBeTruthy();
});

it('shows a connected device only when its events are rejected since its last report', async () => {
  const lastActivityTime = ago(HOUR);
  const online = state({ active: true, lastActivityTime });
  const { unmount } = show(device(), online);
  await waitFor(() => expect(failed).toHaveBeenCalled());
  expect(failed.mock.calls[0][0].since).toBe(lastActivityTime);
  expect(screen.queryByText('Why is this device silent?')).toBeNull();
  unmount();
  refused(4);
  show(device(), online);
  expect(await screen.findByText('Its events are rejected')).toBeTruthy();
  expect(screen.getByRole('link', { name: 'Show the rejected events' }).getAttribute('href')).toBe('/ingest-failures?device=d1');
});

it('asks nothing about a device that reported just now', () => {
  show(device(), state({ active: true, lastActivityTime: ago(1000) }));
  expect(credentials).not.toHaveBeenCalled();
  expect(failed).not.toHaveBeenCalled();
});

it('never counts the refused events of an earlier device with the same ID', async () => {
  const createdAt = ago(HOUR);
  show(device({ createdAt }), null);
  await waitFor(() => expect(failed).toHaveBeenCalled());
  expect(failed.mock.calls[0][0].since).toBe(createdAt);
});

it('does not blame the credential of a device that sends through a gateway', async () => {
  show(device({ gateway: { token: 'gw', name: 'Gateway' } }), state({ presenceSource: 'INFERRED' }));
  expect(await screen.findByText(/it sends through Gateway/)).toBeTruthy();
  expect(credentials).not.toHaveBeenCalled();
});

it('tells a reader what was not checked, without asking for it', () => {
  auth.claims.authorities = ['device:read', 'state:read'];
  show(device(), state({ presenceSource: 'INFERRED' }));
  expect(screen.getAllByText('Not checked: your role may not change devices.')).toHaveLength(2);
  expect(credentials).not.toHaveBeenCalled();
  expect(failed).not.toHaveBeenCalled();
});

it('does not call a check good when it could not be made', async () => {
  credentials.mockRejectedValue(new Error('down'));
  failed.mockRejectedValue(new Error('down'));
  show(device(), state({ presenceSource: 'INFERRED' }), null);
  await waitFor(() => expect(screen.getAllByText('Not checked: it could not be read.')).toHaveLength(3));
});
