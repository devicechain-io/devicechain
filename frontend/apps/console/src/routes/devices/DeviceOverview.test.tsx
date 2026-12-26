// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { GraphQLRequestError } from '@devicechain/client';
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { ToastProvider } from '@/components/ui/toast';
import { resetAlarmNamesSupport } from '@/lib/api/alarms';
import DeviceDetailPage from './DeviceDetailPage';

const { request, auth } = vi.hoisted(() => ({
  request: vi.fn(),
  auth: { authorities: ['*'], scopeAnchors: [] as string[] },
}));

vi.mock('@devicechain/client', async (original) => ({
  ...await original<typeof import('@devicechain/client')>(),
  gql: (_service: string, doc: unknown, variables: unknown) =>
    request(/(?:query|mutation)\s+(\w+)/.exec(String(doc))?.[1], variables),
}));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: auth }) }));
vi.mock('@/lib/updateAuthority', () => ({
  useUpdateAccess: () => ({ present: auth.authorities.includes('*'), canRead: true, canWrite: false }),
}));
vi.mock('./DeviceOverviewMap', () => ({
  default: ({ latitude, longitude }: { latitude: number; longitude: number }) => (
    <div aria-label={`Map at ${latitude}, ${longitude}`} role="img" />
  ),
}));

const latest = '2026-12-19T12:00:00Z';
const oldest = '2026-12-19T08:00:00Z';
const device = { token: 'pump', name: 'Harbor pump', enabled: true, deviceType: { token: 'sensor', name: 'Pump sensor' } };
const alarm = {
  token: 'alarm-1', alarmKey: 'hot', alarmName: 'Motor overheating', metricKey: 'motorTemp', severity: 'MAJOR',
  state: 'ACTIVE', acknowledged: false, raisedTime: '2026-12-19T10:00:00Z',
};
const page = (results: unknown[], totalRecords = results.length) => ({ results, pagination: { totalRecords } });
const status = { active: false, presenceSource: 'INFERRED', lastActivityTime: oldest, lastDisconnectTime: '2026-12-19T08:10:00Z' };
const readings = [
  { name: 'motorTemp', value: 86.5, occurredTime: oldest },
  { name: 'battery', value: 0, occurredTime: oldest },
  { name: 'pressure', value: 2.8, occurredTime: oldest },
  { name: 'unavailable', value: null, occurredTime: oldest },
  ...Array.from({ length: 56 }, (_, i) => ({ name: `channel-${i + 1}`, value: i, occurredTime: oldest })),
];
let answers: Record<string, unknown>;

beforeEach(() => {
  auth.authorities = ['*'];
  auth.scopeAnchors = [];
  resetAlarmNamesSupport();
  answers = {
    DeviceByToken: { devicesByToken: [device] },
    DeviceStatesByDeviceToken: { deviceStatesByDeviceToken: [status] },
    DroppedMeasurements: { droppedMeasurements: [] },
    LatestMeasurements: { latestMeasurements: readings },
    DeviceMetricVocabulary: { deviceMetricVocabulary: { metrics: [
      { metricKey: 'battery', unit: '%' }, { metricKey: 'pressure', unit: 'bar' },
      { metricKey: 'unavailable', unit: 'V' }, { metricKey: 'motorTemp', unit: '°C', minValue: 0, maxValue: 120 },
    ] } },
    DeviceReadingTrends: { bucketedMeasurements: [
      { name: 'motorTemp', bucketStart: oldest, avg: 80 },
      { name: 'motorTemp', bucketStart: latest, avg: 86.5 },
    ] },
    LatestLocation: { latestLocation: { latitude: 0, longitude: 11, occurredTime: oldest } },
    DeviceInstalledPosition: { devicesByToken: [{ installedPosition: { latitude: 40, longitude: -74 } }] },
    EntityRelationships: { entityRelationships: page([{ targetType: 'area', target: { token: 'quay' } }]) },
    AreaByToken: { areasByToken: [{ name: 'East quay' }] },
    Alarms: { alarms: page([alarm]) },
    AlarmsNamed: { alarms: page([alarm]) },
    DeviceConfigurationSummary: { deviceConfiguration: { pending: true, desired: { revision: 3, createdAt: oldest } } },
    DeviceUpdateAssignments: { updateAssignments: page([{
      token: 'ota-1', component: 'controller', artifact: { name: 'Harbor firmware' }, attempt: { state: 'DOWNLOADING', lastReportAt: oldest },
    }]) },
    Commands: { commands: page([{ deviceToken: 'pump', token: 'cmd 1', name: 'Read diagnostics', status: 'QUEUED', queuedTime: latest }], 9) },
    Events: { events: page([{ id: 'e1', occurredTime: '2026-12-19T11:00:00Z', eventType: 2 }]) },
    AcknowledgeAlarm: { acknowledgeAlarm: { id: '1' } },
  };
  request.mockReset().mockImplementation(async (operation: string) => answers[operation] ?? {});
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

function LocationControls() {
  const location = useLocation();
  const navigate = useNavigate();
  return <>
    <output aria-label="Current URL">{location.pathname}{location.search}{location.hash}</output>
    <button onClick={() => navigate('/devices/pump?tab=events&keep=yes')}>Open events link</button>
    <button onClick={() => navigate(-1)}>Browser back</button>
  </>;
}

function open(url = '/devices/pump?keep=yes') {
  render(<MemoryRouter initialEntries={[url]}>
    <ConfirmProvider><ToastProvider>
      <LocationControls />
      <Routes><Route path="/devices/:token" element={<DeviceDetailPage />} /></Routes>
    </ToastProvider></ConfirmProvider>
  </MemoryRouter>);
}

describe('device Overview', () => {
  it('shows four useful readings first, keeps zero, and expands all sixty with one trend read', async () => {
    open();
    expect((await screen.findByRole('tab', { name: 'Overview' })).getAttribute('aria-selected')).toBe('true');
    const region = (await screen.findByRole('heading', { name: 'Current readings' })).closest('section')!;
    const showAll = await within(region).findByRole('button', { name: 'Show all 60 readings' });
    await within(region).findByText('°C');
    expect(within(region).getAllByRole('heading', { level: 3 }).map((x) => x.textContent))
      .toEqual(['motorTemp', 'battery', 'pressure', 'unavailable']);
    expect(within(region).getByText('0')).toBeTruthy();
    expect(within(region).getByText('Unknown')).toBeTruthy();
    expect(within(region).queryByText(/alarm band/i)).toBeNull();
    expect(await within(region).findByRole('img', { name: 'motorTemp trend over the last 6 hours' })).toBeTruthy();
    fireEvent.click(showAll);
    expect(showAll.getAttribute('aria-expanded')).toBe('true');
    expect(within(region).getAllByRole('heading', { level: 3 })).toHaveLength(60);
    const calls = request.mock.calls.filter(([op]) => op === 'DeviceReadingTrends');
    expect(calls).toHaveLength(1);
    const { deviceToken, startTime, endTime, intervalSeconds } = calls[0][1].criteria;
    expect([deviceToken, intervalSeconds, Date.parse(endTime) - Date.parse(startTime)]).toEqual(['pump', 900, 21600000]);
  });

  it('uses asserted and inferred state correctly, and never treats no report as offline', async () => {
    open();
    expect(await screen.findByText('Offline')).toBeTruthy();
    expect(screen.getByText(/since/)).toBeTruthy();
    expect(screen.getByText('Last report')).toBeTruthy();
    // Let each mount's trend request be made before it is unmounted: one issued after the
    // clear below would be counted against the third mount.
    await screen.findByRole('img', { name: 'motorTemp trend over the last 6 hours' });
    cleanup();
    answers.DeviceStatesByDeviceToken = { deviceStatesByDeviceToken: [{ ...status, presenceSource: 'ASSERTED' }] };
    open();
    expect(await screen.findByText('Disconnected')).toBeTruthy();
    await screen.findByRole('img', { name: 'motorTemp trend over the last 6 hours' });
    cleanup();
    // A trend request from a previous mount can still reach the transport.
    const unreportedToken = 'unreported-pump';
    answers.DeviceByToken = { devicesByToken: [{ ...device, token: unreportedToken }] };
    answers.DeviceStatesByDeviceToken = { deviceStatesByDeviceToken: [] };
    answers.LatestMeasurements = { latestMeasurements: [] };
    open(`/devices/${unreportedToken}?keep=yes`);
    expect(await screen.findByText('Unknown status')).toBeTruthy();
    expect(screen.getByText('No report recorded')).toBeTruthy();
    expect(await screen.findByText('No readings recorded.')).toBeTruthy();
    expect(screen.queryByText('Offline')).toBeNull();
    expect(request.mock.calls.filter(([op, vars]) =>
      op === 'DeviceReadingTrends' && vars.criteria.deviceToken === unreportedToken,
    )).toHaveLength(0);
  });

  it('shows named active alarms and refreshes them after acknowledging', async () => {
    open();
    const button = await screen.findByRole('button', { name: 'Acknowledge Motor overheating' });
    answers.AlarmsNamed = { alarms: page([{ ...alarm, acknowledged: true }]) };
    fireEvent.click(button);
    expect(request).toHaveBeenCalledWith('AcknowledgeAlarm', { token: 'alarm-1' });
    const active = (await screen.findByRole('heading', { name: 'Active alarms' })).closest('section')!;
    expect(await within(active).findByText('Acknowledged')).toBeTruthy();
    expect(within(active).queryByRole('button', { name: /Acknowledge Motor/ })).toBeNull();
    expect(request).toHaveBeenCalledWith('AlarmsNamed', { criteria: {
      originatorType: 'device', originatorToken: 'pump', pageNumber: 1, pageSize: 6, state: 'ACTIVE',
    } });
  });

  it('keeps alarm actions available on a service without display names', async () => {
    const message = 'Cannot query field "alarmName" on type "Alarm".';
    answers.Alarms = { alarms: page([{ ...alarm, alarmName: undefined }]) };
    request.mockImplementation(async (op: string) => {
      if (op === 'AlarmsNamed') throw new GraphQLRequestError(message, 200, [{ message }]);
      return answers[op] ?? {};
    });
    open();
    expect(await screen.findByRole('button', { name: 'Acknowledge hot' })).toBeTruthy();
    expect(request.mock.calls.some(([op, vars]) => op === 'Alarms' && vars.criteria.originatorToken === 'pump')).toBe(true);
  });

  it('falls back to the installed fix, then the assigned area', async () => {
    open();
    expect(await screen.findByRole('img', { name: 'Map at 0, 11' })).toBeTruthy();
    cleanup();
    answers.LatestLocation = { latestLocation: null };
    open();
    expect(await screen.findByRole('img', { name: 'Map at 40, -74' })).toBeTruthy();
    cleanup();
    answers.DeviceInstalledPosition = { devicesByToken: [{ installedPosition: null }] };
    open();
    const location = (await screen.findByRole('heading', { name: 'Location' })).closest('section')!;
    expect(await within(location).findByText('East quay')).toBeTruthy();
    expect(within(location).queryByRole('img')).toBeNull();
  });

  it('reads only permitted areas and quietly handles a server refusal', async () => {
    auth.authorities = ['device:read', 'state:read', 'alarm:read'];
    auth.scopeAnchors = ['customer:harbor'];
    request.mockImplementation(async (op: string) => {
      if (op === 'LatestMeasurements') throw new GraphQLRequestError('Forbidden', 403, []);
      return answers[op] ?? {};
    });
    open();
    await screen.findByText('Motor overheating');
    expect(screen.queryByRole('heading', { name: 'Current readings' })).toBeNull();
    expect(screen.queryByText(/Data unavailable|Forbidden/)).toBeNull();
    expect(screen.queryByRole('button', { name: /Acknowledge/ })).toBeNull();
    for (const name of ['EntityRelationships', 'DeviceReadingTrends', 'Events', 'Commands', 'DeviceConfigurationSummary', 'LatestLocation', 'DeviceInstalledPosition', 'DeviceUpdateAssignments']) {
      expect(request.mock.calls.map(([op]) => op)).not.toContain(name);
    }
  });

  it('summarizes pending work and orders mixed recent activity, then opens the linked command', async () => {
    open();
    expect(await screen.findByRole('button', { name: '9 commands waiting' })).toBeTruthy();
    expect(request).toHaveBeenCalledWith('Commands', { criteria: {
      deviceToken: 'pump', pageNumber: 1, pageSize: 6, statuses: ['QUEUED', 'HELD', 'PARKED'],
    } });
    expect(await screen.findByRole('button', { name: 'Configuration awaiting confirmation' })).toBeTruthy();
    expect(await screen.findAllByRole('button', { name: /Harbor firmware.*Downloading/i })).toHaveLength(2);
    const activity = (await screen.findByRole('heading', { name: 'Recent activity' })).closest('section')!;
    await within(activity).findByRole('button', { name: /Measurement/ });
    const items = within(activity).getAllByRole('listitem');
    expect(items[0].textContent).toMatch(/Read diagnostics/);
    expect(items[1].textContent).toMatch(/Measurement/);
    fireEvent.click(within(activity).getByRole('button', { name: /Read diagnostics/ }));
    expect(screen.getByRole('status', { name: 'Current URL' }).textContent).toBe('/devices/pump?keep=yes&tab=commands#command-cmd%201');
    expect(screen.getByRole('tab', { name: 'Commands' }).getAttribute('aria-selected')).toBe('true');
  });

  it('follows a same-device deep link and restores Overview on back', async () => {
    open();
    await screen.findByRole('heading', { name: 'Current readings' });
    fireEvent.click(screen.getByRole('button', { name: 'Open events link' }));
    expect(screen.getByRole('tab', { name: 'Readings and events' }).getAttribute('aria-selected')).toBe('true');
    fireEvent.click(screen.getByRole('button', { name: 'Browser back' }));
    expect(screen.getByRole('tab', { name: 'Overview' }).getAttribute('aria-selected')).toBe('true');
  });

  it('reconciles presence and readings while Overview is open', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    open();
    await vi.waitFor(() => expect(request).toHaveBeenCalledWith('LatestMeasurements', { deviceToken: 'pump' }));
    await act(async () => {});
    answers.DeviceStatesByDeviceToken = { deviceStatesByDeviceToken: [{ ...status, active: true }] };
    answers.LatestMeasurements = { latestMeasurements: [{ name: 'motorTemp', value: 92, occurredTime: latest }] };
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    expect(screen.getByText('Online')).toBeTruthy();
    expect(screen.getByText('92')).toBeTruthy();
  });
});
