// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { GraphQLRequestError } from '@devicechain/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { resetAlarmNamesSupport } from '@/lib/api/alarms';
import Home from './Home';

const mock = vi.hoisted(() => ({
  gql: vi.fn(),
  authorities: ['*'],
  scopeAnchors: [] as string[],
  updates: 'available',
  demoAreas: [] as string[],
}));
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: { tenant: 'home-test', username: 'ann', authorities: mock.authorities, scopeAnchors: mock.scopeAnchors } }),
}));
vi.mock('@/auth/CurrentUserProvider', () => ({ useCurrentUser: () => ({ displayName: 'Ann' }) }));
vi.mock('@/lib/capabilities', () => ({
  AREA: { updateManagement: 'update-management', commandDelivery: 'command-delivery' },
  useAreaStatus: (area: string) => area === 'update-management' ? mock.updates : 'available',
  useFunctionalAreaStatus: (area: string) => mock.demoAreas.includes(area) ? 'available' : 'unknown',
}));
vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql: (...args: unknown[]) => mock.gql(...args) };
});

const page = (results: unknown[], totalRecords: number | null = results.length) => ({
  results, pagination: { totalRecords, hasMore: false },
});
const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const forbidden = () => new GraphQLRequestError('Forbidden', 200, [{ message: 'Forbidden', extensions: { code: 'FORBIDDEN' } }]);
const renderHome = () => render(<MemoryRouter><ConfirmProvider><Home /></ConfirmProvider></MemoryRouter>);
type Args = { criteria?: Record<string, unknown>; deviceTokens?: string[]; tokens?: string[] };
let calls: { op: string; args: Args }[];
let answer: Record<string, (args: Args) => unknown>;

beforeEach(() => {
  resetAlarmNamesSupport();
  mock.authorities = ['*'];
  mock.scopeAnchors = [];
  mock.updates = 'available';
  mock.demoAreas = [];
  calls = [];
  const proposal = (token: string) => ({
    token, state: 'PROPOSED', kind: 'ALARM_ACK', proposerClient: token, proposerPrincipal: 'lee',
    expiresAt: ago(-20), approvals: [],
  });
  answer = {
    Devices: () => ({ devices: page([{ token: 'pump-1' }, { token: 'pump-2' }], 82) }),
    DeviceNames: () => ({ devicesByToken: [] }),
    DeviceTypes: () => ({ deviceTypes: page([{ token: 'pump' }]) }),
    AlarmsNamed: () => ({ alarms: page([{
      token: 'high-temp', alarmKey: 'High temperature', originatorType: 'DEVICE', originatorToken: 'pump-1',
      severity: 'CRITICAL', raisedTime: ago(12),
    }], 13) }),
    StateChangeEvents: () => ({ stateChangeEvents: page([
      { deviceToken: 'pump-1', state: 'DISCONNECTED' },
      { deviceToken: 'pump-2', state: 'DISCONNECTED' },
      { deviceToken: 'quiet-sensor', state: 'DISCONNECTED' },
      { deviceToken: 'pump-1', state: 'DISCONNECTED' },
    ]) }),
    DeviceStatesByDeviceToken: () => ({ deviceStatesByDeviceToken: [
      { deviceToken: 'pump-1', active: false, presenceSource: 'ASSERTED', presenceTime: ago(21) },
      { deviceToken: 'pump-2', active: true, presenceSource: 'ASSERTED', presenceTime: ago(4) },
      { deviceToken: 'quiet-sensor', active: false, presenceSource: 'INFERRED', presenceTime: ago(16) },
    ] }),
    BulkChanges: () => ({ bulkChanges: page([
      { token: 'bulk-1', name: 'Apply pump limits', dispatch: 'RUNNING' },
      { token: 'bulk-2', name: 'Finished bulk', dispatch: 'DISPATCHED', evidence: 'CLOSED' },
    ]) }),
    RolloutSummaries: ({ criteria }) => ({ updateRollouts: { results: [{
      token: `rollout-${criteria?.state}`, name: `Pump firmware ${criteria?.state}`, state: criteria?.state, createdAt: ago(7),
    }] } }),
    AgentApprovalAccess: () => ({ agentApprovalAccess: { instanceEnabled: true, canApprove: true } }),
    AgentProposals: () => ({ agentProposals: page([
      proposal('Pump review assistant'),
      { ...proposal('Expired proposal'), expiresAt: ago(1) },
      { ...proposal('Own proposal'), proposerPrincipal: 'ann', impact: 'DISRUPTIVE' },
      { ...proposal('Already reviewed'), approvals: [{ principal: 'ann' }] },
    ]) }),
    CommandAgentProposals: () => ({ agentProposals: page([
      { ...proposal('Fleet command assistant'), kind: 'COMMAND_SEND' },
      { ...proposal('Command past cutoff'), kind: 'COMMAND_SEND', commandCutoff: ago(1) },
    ]) }),
    Dashboards: () => ({ dashboards: page([{ token: 'fleet/north', name: 'North plant', publishedVersion: 1 }]) }),
    Events: () => ({ events: page([]) }),
    DeviceStateCount: ({ criteria }) => ({ deviceStates: { pagination: { totalRecords: criteria?.active ? 61 : 9 } } }),
  };
  mock.gql.mockReset().mockImplementation(async (_service: string, document: unknown, args: Args) => {
    const op = /query\s+(\w+)/.exec(String(document))?.[1] ?? '';
    calls.push({ op, args });
    if (!answer[op]) throw new Error(`Unexpected operation ${op}`);
    return answer[op](args);
  });
});
afterEach(cleanup);

describe('Console home', () => {
  it('offers the live demo only with a whole-tenant grant, every required authority and all five areas', async () => {
    const authorities = ['device:read', 'device:write', 'dashboard:read', 'dashboard:write', 'event:read', 'alarm:read'];
    const areas = ['device-management', 'event-sources', 'event-management', 'event-processing', 'dashboard-management'];
    answer.Devices = () => ({ devices: page([]) });
    mock.authorities = authorities;
    mock.demoAreas = areas;
    renderHome();
    expect(await screen.findByRole('button', { name: 'Start live demo' })).toBeTruthy();
    cleanup();

    for (const missing of authorities) {
      mock.authorities = authorities.filter((authority) => authority !== missing);
      renderHome();
      await screen.findByRole('heading', { name: missing === 'device:read' ? 'Welcome, Ann' : 'Get started' });
      expect(screen.queryByRole('button', { name: 'Start live demo' })).toBeNull();
      cleanup();
    }
    mock.authorities = authorities;
    for (const missing of areas) {
      mock.demoAreas = areas.filter((area) => area !== missing);
      renderHome();
      await screen.findByRole('heading', { name: 'Get started' });
      expect(screen.queryByRole('button', { name: 'Start live demo' })).toBeNull();
      cleanup();
    }
    mock.demoAreas = areas;
    mock.scopeAnchors = ['customer:north'];
    renderHome();
    await screen.findByRole('heading', { name: 'Welcome, Ann' });
    expect(screen.queryByRole('button', { name: 'Start live demo' })).toBeNull();
  });

  it('shows latest active alarms, current disconnects, running work and dashboard links with bounded reads', async () => {
    renderHome();
    expect((await screen.findByRole('link', { name: 'High temperature on pump-1' })).getAttribute('href')).toBe('/devices/pump-1?tab=alarms');
    expect(screen.getByText('Showing 1 of 13, newest first')).toBeTruthy();
    expect(screen.getByText(/12 minutes ago|13 minutes ago/)).toBeTruthy();
    expect((await screen.findByRole('link', { name: 'pump-1' })).getAttribute('href')).toBe('/devices/pump-1?tab=connectivity');
    expect(screen.queryByText('pump-2')).toBeNull();
    expect(screen.queryByText('quiet-sensor')).toBeNull();
    expect(await screen.findByRole('link', { name: 'Apply pump limits' })).toBeTruthy();
    expect(screen.queryByText('Finished bulk')).toBeNull();
    expect(await screen.findByRole('link', { name: 'Pump firmware PAUSED' })).toBeTruthy();
    expect(await screen.findByRole('link', { name: 'Pump firmware RUNNING' })).toBeTruthy();
    expect((await screen.findByRole('link', { name: 'North plant' })).getAttribute('href')).toBe('/dashboards/fleet%2Fnorth');
    expect(calls.find(({ op }) => op === 'AlarmsNamed')?.args.criteria)
      .toMatchObject({ pageNumber: 1, pageSize: 5, state: 'ACTIVE' });
    expect(calls.find(({ op }) => op === 'DeviceStatesByDeviceToken')?.args.deviceTokens).toEqual(['pump-1', 'pump-2', 'quiet-sensor']);
    const transitions = calls.find(({ op }) => op === 'StateChangeEvents')?.args.criteria;
    expect(transitions).toMatchObject({ pageNumber: 1, pageSize: 40, includeTotal: false });
    expect(Date.parse(String(transitions?.endTime)) - Date.parse(String(transitions?.startTime))).toBe(86_400_000);
  });

  it('keeps the device and alarm totals in one row that links to the filtered lists', async () => {
    answer.Alarms = ({ criteria }) => ({ alarms: page([], criteria?.severity === 'MAJOR' ? 4 : 13) });
    renderHome();
    const totals = await screen.findByRole('navigation', { name: 'Totals' });
    const tile = (name: string) => within(totals).findByRole('link', { name });
    expect((await tile('Devices: 82')).getAttribute('href')).toBe('/devices');
    expect((await tile('Online: 61')).getAttribute('href')).toBe('/devices');
    expect((await tile('Offline: 9')).getAttribute('href')).toBe('/devices');
    expect((await tile('Major: 4')).getAttribute('href')).toBe('/alarms?state=ACTIVE&severity=MAJOR');
    expect((await tile('Critical: 13')).getAttribute('href')).toBe('/alarms?state=ACTIVE&severity=CRITICAL');
    expect(calls.filter(({ op, args }) => op === 'Alarms' && args.criteria?.pageSize === 1)).toHaveLength(5);
  });

  it('requests names once for every displayed disconnect and keeps the token visible', async () => {
    answer.StateChangeEvents = () => ({ stateChangeEvents: page(
      ['pump-1', 'pump-2', 'pump-3', 'pump-4', 'pump-5', 'pump-6', 'pump-1']
        .map((deviceToken) => ({ deviceToken, state: 'DISCONNECTED' })),
    ) });
    answer.DeviceStatesByDeviceToken = ({ deviceTokens = [] }) => ({ deviceStatesByDeviceToken:
      deviceTokens.map((deviceToken, index) => ({
        deviceToken, active: false, presenceSource: 'ASSERTED', presenceTime: ago(index + 1),
      })),
    });
    answer.DeviceNames = () => ({ devicesByToken: [
      { token: 'pump-2', name: '  ' },
      { token: 'pump-1', name: 'Intake pump' },
    ] });
    renderHome();
    const panel = within((await screen.findByRole('heading', { name: 'Recent disconnects' })).closest('section')!);
    const named = await panel.findByRole('link', { name: 'Intake pump' });
    expect(named.getAttribute('href')).toBe('/devices/pump-1?tab=connectivity');
    expect(within(named.closest('li')!).getByText('pump-1')).toBeTruthy();
    expect(panel.getByRole('link', { name: 'pump-2' })).toBeTruthy();
    expect(panel.getByRole('link', { name: 'pump-3' })).toBeTruthy();
    expect(panel.queryByText('pump-6')).toBeNull();
    expect(calls.filter(({ op }) => op === 'DeviceNames').map(({ args }) => args.tokens))
      .toEqual([['pump-1', 'pump-2', 'pump-3', 'pump-4', 'pump-5']]);
  });

  it('keeps the token link when the device-name batch fails', async () => {
    answer.DeviceNames = () => { throw new Error('registry unavailable'); };
    renderHome();
    expect((await screen.findByRole('link', { name: 'pump-1' })).getAttribute('href'))
      .toBe('/devices/pump-1?tab=connectivity');
    expect(calls.filter(({ op }) => op === 'DeviceNames')).toHaveLength(1);
  });

  it('shows the plain token without querying the registry for a caller without device read', async () => {
    mock.authorities = ['state:read', 'event:read'];
    renderHome();
    expect(await screen.findByText('pump-1')).toBeTruthy();
    expect(screen.queryByRole('link', { name: 'pump-1' })).toBeNull();
    expect(calls.some(({ op }) => op === 'DeviceNames')).toBe(false);
  });

  it('hides a refused total, shows a failed one as unknown and never as zero, and reads only what the caller may', async () => {
    answer.AlarmsNamed = () => ({ alarms: page([]) });
    answer.Alarms = ({ criteria }) => {
      if (criteria?.severity === 'MAJOR') throw forbidden();
      if (criteria?.severity === 'MINOR') throw new Error('unavailable');
      return { alarms: page([], 2) };
    };
    answer.DeviceStateCount = () => { throw new Error('unavailable'); };
    renderHome();
    const totals = await screen.findByRole('navigation', { name: 'Totals' });
    await within(totals).findByRole('link', { name: 'Critical: 2' });
    await waitFor(() => expect(within(totals).getByRole('link', { name: 'Minor: —' })).toBeTruthy());
    expect(within(totals).getByRole('link', { name: 'Online: —' })).toBeTruthy();
    expect(within(totals).queryByRole('link', { name: /^Major/ })).toBeNull();
    cleanup();
    calls.length = 0;
    mock.authorities = ['alarm:read'];
    renderHome();
    await screen.findByRole('link', { name: 'Critical: 2' });
    expect(calls.some(({ op }) => ['Devices', 'DeviceStateCount'].includes(op))).toBe(false);
    expect(screen.queryByRole('link', { name: /^Devices/ })).toBeNull();
  });

  it('shows a missing presence count as unknown and a reported zero as zero', async () => {
    answer.DeviceStateCount = ({ criteria }) => ({
      deviceStates: { pagination: { totalRecords: criteria?.active ? 0 : null } },
    });
    renderHome();
    const totals = await screen.findByRole('navigation', { name: 'Totals' });
    expect(await within(totals).findByRole('link', { name: 'Online: 0' })).toBeTruthy();
    expect(within(totals).getByRole('link', { name: 'Offline: —' })).toBeTruthy();
  });

  it('names the alarm and its device when the service has the names, and falls back to key and token when it has none', async () => {
    answer.AlarmsNamed = () => ({ alarms: page([
      { token: 'a1', alarmKey: 'high-temp', alarmName: 'High temperature', originatorType: 'DEVICE',
        originatorToken: 'pump-1', originatorName: 'Pump 1', severity: 'CRITICAL', raisedTime: ago(12) },
      { token: 'a2', alarmKey: 'low-flow', alarmName: null, originatorType: 'DEVICE',
        originatorToken: 'pump-2', originatorName: null, severity: 'MAJOR', raisedTime: ago(14) },
    ]) });
    renderHome();
    expect((await screen.findByRole('link', { name: 'High temperature on Pump 1' })).getAttribute('href')).toBe('/devices/pump-1?tab=alarms');
    expect((await screen.findByRole('link', { name: 'low-flow on pump-2' })).getAttribute('href')).toBe('/devices/pump-2?tab=alarms');
  });

  it('shows key and token during cooldown and recovers names after the upgrade', async () => {
    const clock = vi.spyOn(Date, 'now');
    const start = Date.now();
    clock.mockReturnValue(start);
    const refusal = () => new GraphQLRequestError('Request failed', 200, [
      { message: 'Cannot query field "alarmName" on type "Alarm".' }]);
    answer.AlarmsNamed = () => { throw refusal(); };
    answer.Alarms = () => ({ alarms: page([{
      token: 'a1', alarmKey: 'high-temp', originatorType: 'DEVICE', originatorToken: 'pump-1', severity: 'CRITICAL', raisedTime: ago(12),
    }]) });
    renderHome();
    expect((await screen.findByRole('link', { name: 'high-temp on pump-1' })).getAttribute('href')).toBe('/devices/pump-1?tab=alarms');
    cleanup();
    calls.length = 0;
    renderHome();
    await screen.findByRole('link', { name: 'high-temp on pump-1' });
    expect(calls.some(({ op }) => op === 'AlarmsNamed')).toBe(false);
    cleanup();

    clock.mockReturnValue(start + 65_000);
    answer.AlarmsNamed = () => ({ alarms: page([{
      token: 'a1', alarmKey: 'high-temp', alarmName: 'High temperature', originatorType: 'DEVICE',
      originatorToken: 'pump-1', originatorName: 'Pump 1', severity: 'CRITICAL', raisedTime: ago(12),
    }]) });
    renderHome();
    await screen.findByRole('link', { name: 'High temperature on Pump 1' });
    clock.mockRestore();
  });

  it('shows approvals the caller can review and excludes expired, self-proposed and already-reviewed rows', async () => {
    renderHome();
    expect(await screen.findByText('Pump review assistant')).toBeTruthy();
    expect(await screen.findByText('Fleet command assistant')).toBeTruthy();
    expect(screen.queryByText('Expired proposal')).toBeNull();
    expect(screen.queryByText('Own proposal')).toBeNull();
    expect(screen.queryByText('Already reviewed')).toBeNull();
    expect(screen.queryByText('Command past cutoff')).toBeNull();
    expect(calls.find(({ op }) => op === 'AgentProposals')?.args.criteria).toMatchObject({ state: 'PROPOSED', pageSize: 12 });
  });

  it('does not query for missing authorities, deployment, or ungranted approval standing', async () => {
    mock.authorities = ['device:read', 'alarm:read', 'alarm:write', 'state:read', 'artifact:read', 'command:read'];
    mock.updates = 'absent';
    answer.AgentApprovalAccess = () => ({ agentApprovalAccess: { instanceEnabled: true, canApprove: false } });
    renderHome();
    await screen.findByRole('link', { name: 'High temperature on pump-1' });
    await waitFor(() => expect(calls.some(({ op }) => op === 'AgentApprovalAccess')).toBe(true));
    for (const op of ['Dashboards', 'StateChangeEvents', 'RolloutSummaries', 'AgentProposals', 'CommandAgentProposals']) {
      expect(calls.some((call) => call.op === op)).toBe(false);
    }
  });

  it('never treats scoped visibility as an empty tenant or reads work above that scope', async () => {
    mock.scopeAnchors = ['customer:north'];
    renderHome();
    await screen.findByRole('link', { name: 'High temperature on pump-1' });
    expect(screen.queryByRole('heading', { name: 'Get started' })).toBeNull();
    expect(calls.some(({ op }) => ['Devices', 'DeviceStateCount', 'BulkChanges', 'AgentApprovalAccess', 'RolloutSummaries'].includes(op))).toBe(false);
  });

  it('offers only published dashboards to a viewer who cannot open drafts', async () => {
    mock.authorities = ['dashboard:read'];
    answer.Dashboards = () => ({ dashboards: page([
      { token: 'draft', name: 'Unpublished board', publishedVersion: null },
      { token: 'published', name: 'Published board', publishedVersion: 1 },
    ]) });
    renderHome();
    expect((await screen.findByRole('link', { name: 'Published board' })).getAttribute('href')).toBe('/dashboards/published');
    expect(screen.queryByText('Unpublished board')).toBeNull();
  });

  it('hides a server refusal and lets a failed panel retry without refetching its neighbors', async () => {
    answer.AlarmsNamed = () => { throw new Error('unavailable'); };
    answer.BulkChanges = () => { throw forbidden(); };
    renderHome();
    await screen.findByRole('link', { name: 'North plant' });
    const error = await screen.findByText('Could not load Active alarms.');
    expect(screen.queryByRole('heading', { name: 'Bulk changes in progress' })).toBeNull();
    expect(screen.queryByText('No active alarms.')).toBeNull();
    answer.AlarmsNamed = () => ({ alarms: page([]) });
    fireEvent.click(within(error.closest('[role="alert"]')!).getByRole('button', { name: 'Retry' }));
    await screen.findByText('No active alarms.');
    expect(calls.filter(({ op }) => op === 'Dashboards')).toHaveLength(1);
    expect(calls.filter(({ op }) => op === 'AlarmsNamed')).toHaveLength(2);
  });

  it('replaces the overview for an empty registry and checks off only recorded steps', async () => {
    answer.Devices = () => ({ devices: page([]) });
    renderHome();
    await screen.findByRole('heading', { name: 'Get started' });
    const step = (label: string) => within(screen.getByRole('heading', { name: label }).closest('li')!);
    await waitFor(() => expect(step('Create a device type').getByText('Done')).toBeTruthy());
    expect(step('Add a device').getByText('To do')).toBeTruthy();
    expect(step('Send a reading').getByText('Add a device first')).toBeTruthy();
    const dashboard = step('Open a dashboard');
    expect(dashboard.getByText('Ready to open')).toBeTruthy();
    expect(dashboard.queryByText('Done')).toBeNull();
    expect(dashboard.getByRole('link', { name: 'Open dashboard' }).getAttribute('href')).toBe('/dashboards/fleet%2Fnorth');
    expect(calls.some(({ op }) => ['Alarms', 'StateChangeEvents', 'BulkChanges', 'Events'].includes(op))).toBe(false);
  });

  it('proves the reading from a bounded measurement search and does not count a dashboard as opened', async () => {
    answer.Devices = () => ({ devices: page([{ token: 'pump-1' }]) });
    answer.Dashboards = () => ({ dashboards: page([]) });
    answer.Events = () => ({ events: page([{ id: 'reading' }]) });
    renderHome();
    const reading = await screen.findByRole('heading', { name: 'Send a reading' });
    await waitFor(() => expect(within(reading.closest('li')!).getByText('Done')).toBeTruthy());
    expect(calls.find(({ op }) => op === 'Events')?.args.criteria).toMatchObject({
      deviceToken: 'pump-1', eventTypes: [2], pageSize: 1, includeTotal: false,
    });
    const board = screen.getByRole('heading', { name: 'Open a dashboard' });
    expect(within(board.closest('li')!).queryByText('Done')).toBeNull();
  });

  it('does not turn an unknown alarm total or failed setup check into zero', async () => {
    const active = answer.AlarmsNamed;
    answer.AlarmsNamed = (args) => {
      const result = active(args) as { alarms: ReturnType<typeof page> };
      return { alarms: page(result.alarms.results, null) };
    };
    answer.Devices = () => ({ devices: page([{ token: 'pump-1' }]) });
    answer.Events = () => { throw new Error('unavailable'); };
    renderHome();
    await screen.findByText('Newest active alarms');
    const reading = screen.getByRole('heading', { name: 'Send a reading' });
    await waitFor(() => expect(within(reading.closest('li')!).getByText('Unknown')).toBeTruthy());
    expect(screen.queryByText(/Showing 1 of 0/)).toBeNull();
  });
});
