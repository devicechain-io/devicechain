// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

const { credentials, failed, count, auth } = vi.hoisted(() => ({
  credentials: vi.fn(), failed: vi.fn(), count: vi.fn(),
  auth: { claims: { authorities: ['*'], scopeAnchors: [] as string[] } },
}));
vi.mock('@/lib/api/credentials', () => ({ listDeviceCredentials: credentials }));
vi.mock('@/lib/api/ingest-failures', () => ({ listFailedEvents: failed, getFailedEventCount: count }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => auth }));

import type { DeviceDetail } from '@/lib/api/device-management';
import type { DeviceState, DroppedMeasurement, LatestMeasurements } from '@/lib/api/device-state';
import type { OverviewQuery } from './device-overview-data';
import { DeviceSilence } from './DeviceSilence';

const HOUR = 3600_000;
const ago = (ms: number) => new Date(Date.now() - ms).toISOString();
const CREATED = ago(48 * HOUR);
const device = (over = {}) => ({ token: 'd1', name: 'Pump', enabled: true, createdAt: CREATED, gateway: null, aliases: [], ...over }) as unknown as DeviceDetail;
const state = (over = {}) => ({
  active: false, presenceSource: 'ASSERTED', lastActivityTime: ago(2 * HOUR), lastConnectTime: ago(3 * HOUR), lastDisconnectTime: ago(HOUR), ...over,
}) as unknown as DeviceState;
const TOKEN = { credentialType: 'ACCESS_TOKEN', enabled: true, expiresAt: null, certificate: null };
// The list holds at most a few records of a repeated failure; the count holds all of them.
const refused = (n: number) => {
  count.mockResolvedValue(n);
  failed.mockResolvedValue({ results: n ? [{ reason: 'DECODE_FAILED' }] : [], pagination: { totalRecords: Math.min(n, 1) } });
};
const refetch = vi.fn();
const read = <T,>(value: T): OverviewQuery<T> => ({ data: { value }, current: { value }, loading: false, error: null, refreshError: null, status: 'success', refetch });
/** A read that failed, after an earlier answer when one is given. */
const broken = <T,>(value?: T): OverviewQuery<T> => ({
  data: value === undefined ? null : { value }, current: undefined, loading: false, error: 'down',
  refreshError: value === undefined ? null : 'down', status: value === undefined ? 'error' : 'success', refetch,
});

const openTab = vi.fn();
const LAST = ago(2 * HOUR);
const lastReading = (time: string | null) => read({ readings: time ? [{ name: 'temp', occurredTime: time }] : [], textServed: true } as unknown as LatestMeasurements);
interface Reads { deviceQuery?: OverviewQuery<unknown>; presence?: OverviewQuery<DeviceState | null>; readings?: OverviewQuery<LatestMeasurements>; dropped?: OverviewQuery<DroppedMeasurement[]> }
const page = (d: DeviceDetail, s: DeviceState | null, over: Reads = {}) => (
  <MemoryRouter>
    <DeviceSilence device={d} deviceQuery={read(d)} presence={read(s)} readings={lastReading(s && LAST)} dropped={read([])} openTab={openTab} {...over} />
  </MemoryRouter>
);
const show = (...args: Parameters<typeof page>) => render(page(...args));
const steps = () => screen.getAllByRole('listitem').map((li) => li.querySelector('p')!.textContent);

beforeEach(() => {
  vi.clearAllMocks();
  auth.claims.authorities = ['*'];
  credentials.mockResolvedValue([TOKEN]);
  refused(0);
});
afterEach(cleanup);

it('stops at the first problem and offers the place that solves it', async () => {
  refused(4);
  show(device(), state({ presenceSource: 'INFERRED' }), { dropped: read([{ lastTime: ago(HOUR) }] as DroppedMeasurement[]) });
  expect(await screen.findByText(/^4 since the last reading/)).toBeTruthy();
  expect(steps()).toEqual(['It is enabled', 'It has a valid credential', 'Its connection', 'Its events are rejected', 'Its metric keys']);
  expect(screen.getAllByText('Not checked: solve the problem above first.')).toHaveLength(1);
});

it('calls a missing or expired credential a possible reason and goes on with the later checks', async () => {
  credentials.mockResolvedValue([{ ...TOKEN, expiresAt: ago(HOUR) }]);
  refused(4);
  show(device(), state({ presenceSource: 'INFERRED' }));
  expect(await screen.findByText('Its events are rejected')).toBeTruthy();
  expect(steps().slice(1, 4)).toEqual(['Possible reason: it has no valid credential', 'Its connection', 'Its events are rejected']);
  expect(screen.queryByText(/No problem was found/)).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Show the credentials' }));
  expect(openTab).toHaveBeenCalledWith('credentials');
});

it('limits the conclusion to the checks that could be made, and names the others', async () => {
  show(device({ gateway: { token: 'gw', name: 'Gateway' } }), state({ presenceSource: 'INFERRED' }));
  expect(await screen.findByText(/No problem was found in the checks that could be made\..*Not everything could be checked: Its credential, Its connection\./)).toBeTruthy();
  expect(steps()).toEqual(['It is enabled', 'Its credential', 'Its connection', 'No event of it was rejected', 'Its metric keys are stored']);
  // Nothing failed, so there is nothing to retry.
  expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull();
});

it('waits for the count since a new reading instead of showing the one since the reading before', async () => {
  refused(4);
  const s = state({ presenceSource: 'INFERRED' });
  const { rerender } = show(device(), s);
  expect(await screen.findByText(/^4 since the last reading/)).toBeTruthy();
  let answer = (_: number) => {};
  count.mockReturnValue(new Promise<number>((resolve) => { answer = resolve; }));
  rerender(page(device(), s, { readings: lastReading(ago(HOUR)) }));
  expect(steps()[3]).toBe('Rejected events');
  expect(screen.getByText('Checking…')).toBeTruthy();
  expect(screen.queryByText(/No problem was found/)).toBeNull();
  answer(0);
  expect(await screen.findByText('No event of it was rejected')).toBeTruthy();
});

it('looks back 7 days at most, says so, and links to a list of the same days', async () => {
  refused(4);
  show(device({ createdAt: ago(900 * HOUR) }), state({ presenceSource: 'INFERRED' }), { readings: lastReading(ago(800 * HOUR)) });
  expect(await screen.findByText(/^4 in the last 7 days/)).toBeTruthy();
  expect(Math.abs(Date.parse(count.mock.calls[0][1]) - (Date.now() - 168 * HOUR))).toBeLessThan(60_000);
  expect(screen.getByRole('link', { name: 'Show the rejected events' }).getAttribute('href')).toBe('/ingest-failures?device=d1&range=168');
});

it('shows a connected device only when its events are rejected since its last reading', async () => {
  const online = state({ active: true, lastActivityTime: ago(HOUR) });
  const { unmount } = show(device(), online);
  await waitFor(() => expect(count).toHaveBeenCalled());
  expect(screen.queryByText('Why is this device silent?')).toBeNull();
  unmount();
  refused(4);
  show(device(), online);
  expect(await screen.findByText('Its events are rejected')).toBeTruthy();
  expect(screen.getByRole('link', { name: 'Show the rejected events' }).getAttribute('href')).toBe('/ingest-failures?device=d1&range=24');
});

it('does not call a recently active device silent when it has never had a stored reading', async () => {
  refused(4);
  for (const over of [{ active: true }, {}]) {
    const { unmount } = show(device(), state({ lastActivityTime: ago(1000), ...over }), { readings: lastReading(null) });
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(screen.queryByText('Why is this device silent?')).toBeNull();
    unmount();
  }
  expect(count).not.toHaveBeenCalled();
});

it('keeps an active device with an older reading, and looks for rejections from that reading, not from the reconnect', async () => {
  refused(4);
  // It reconnected a second ago: that is activity, but no reading.
  show(device(), state({ active: true, lastActivityTime: ago(1000) }));
  expect(await screen.findByText('Its events are rejected')).toBeTruthy();
  expect(count).toHaveBeenCalledWith('d1', LAST);
});

it('looks back 24 hours when no reading is stored', async () => {
  refused(4);
  show(device(), state(), { readings: lastReading(null), presence: read(state({ presenceSource: 'INFERRED' })) });
  expect(await screen.findByText(/^4 in the last 24 hours/)).toBeTruthy();
  expect(Math.abs(Date.parse(count.mock.calls[0][1]) - (Date.now() - 24 * HOUR))).toBeLessThan(60_000);
});

it('counts the repeats the list of rejected events folds into one', async () => {
  refused(100);
  show(device(), state({ presenceSource: 'INFERRED' }));
  expect(await screen.findByText(/^100 since the last reading/)).toBeTruthy();
});

it('does not blame a key discarded before the last stored reading', async () => {
  const s = state({ presenceSource: 'INFERRED' });
  const { rerender } = show(device(), s, { dropped: read([{ lastTime: ago(3 * HOUR) }, { lastTime: LAST }] as DroppedMeasurement[]) });
  expect(await screen.findByText(/No problem was found/)).toBeTruthy();
  expect(steps()[4]).toBe('Its metric keys are stored');
  rerender(page(device(), s, { dropped: read([{ lastTime: ago(3 * HOUR) }, { lastTime: ago(HOUR) }] as DroppedMeasurement[]) }));
  expect(steps()[4]).toBe('Some of its metric keys are discarded');
  expect(screen.getByText(/^1 key is not in the profile/)).toBeTruthy();
});

it('asks nothing about a device that reported just now', () => {
  show(device(), state({ active: true, lastActivityTime: ago(1000) }), { readings: lastReading(ago(1000)) });
  expect(credentials).not.toHaveBeenCalled();
  expect(failed).not.toHaveBeenCalled();
});

it('never counts the refused events of an earlier device with the same ID', async () => {
  const createdAt = ago(HOUR);
  show(device({ createdAt }), null);
  await waitFor(() => expect(count).toHaveBeenCalledWith('d1', createdAt));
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

it('names the checks that could not be read, and offers Retry', async () => {
  credentials.mockRejectedValue(new Error('down'));
  count.mockRejectedValue(new Error('down'));
  show(device(), state({ presenceSource: 'INFERRED' }), { dropped: broken() });
  expect(await screen.findByText(/Not everything could be checked: Its credential, Its connection, Rejected events, Its metric keys\./)).toBeTruthy();
  expect(screen.getAllByText('Not checked: it could not be read.')).toHaveLength(3);
  refused(0);
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  expect(refetch).toHaveBeenCalledTimes(1);
  expect(await screen.findByText('No event of it was rejected')).toBeTruthy();
});

it('withdraws an earlier answer when its refresh fails, also while it is read again', async () => {
  const s = state({ presenceSource: 'INFERRED' });
  const { rerender } = show(device(), s);
  expect(await screen.findByText(/No problem was found/)).toBeTruthy();
  const old = [] as DroppedMeasurement[];
  rerender(page(device(), s, { dropped: broken(old) }));
  expect(screen.getByText(/Not everything could be checked: Its connection, Its metric keys\./)).toBeTruthy();
  rerender(page(device(), s, { dropped: { ...broken(old), loading: true, error: null, refreshError: null } }));
  expect(steps()[4]).toBe('Its metric keys');
  expect(screen.queryByText(/No problem was found/)).toBeNull();
  rerender(page(device(), s, { presence: broken<DeviceState | null>(s), readings: broken(lastReading(LAST).data!.value), deviceQuery: broken<unknown>(device()) }));
  expect(screen.getByText(/Whether it is enabled, Its connection, Rejected events, Its metric keys/)).toBeTruthy();
});
