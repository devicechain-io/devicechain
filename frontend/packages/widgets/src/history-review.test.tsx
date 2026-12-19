// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { DashboardHub, parseDashboardDefinition, type AlarmRow, type TimeRangeState } from '@devicechain/dashboards';
import { createWidgetRegistry } from '@devicechain/widget-sdk';
import { act, cleanup, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import { builtinWidgetDefinitions } from './builtin-registry';
import { DashboardRenderer } from './dashboard-renderer';
import { alarmTimelineWidget, presenceTransitionsWidget } from './widgets/incident-registration';

vi.mock('@devicechain/client', async (importOriginal) => ({
  ...await importOriginal<typeof import('@devicechain/client')>(), gql: vi.fn(), subscribe: vi.fn(),
}));

const registry = createWidgetRegistry([...builtinWidgetDefinitions, alarmTimelineWidget, presenceTransitionsWidget]);
const definition = parseDashboardDefinition({
  schemaVersion: 2,
  title: 'Incident review',
  canvas: { grid: { columns: 12, minCellSize: 56, gutter: 8, padding: 0 }, sizing: 'fill', breakpoints: { base: 0 } },
  slots: { selected: { type: 'device' } },
  widgets: [alarmTimelineWidget, presenceTransitionsWidget].map(({ descriptor }, i) => ({
    id: `widget-${i}`,
    type: descriptor.id,
    widget: { version: '1.0.0', optionsVersion: 1 },
    layout: { base: { mode: 'grid', col: 6 * i, row: 0, cols: 6, rows: 4 } },
    datasource: { kind: 'slot', slot: 'selected', measurements: [] },
  })),
}, { catalog: registry.catalog });

const iso = (minute: number) => new Date(Date.UTC(2026, 0, 1, 15, minute)).toISOString();
const range: TimeRangeState = { spanSeconds: 600, paused: true, pausedAt: Date.parse(iso(10)), absolute: { fromMs: Date.parse(iso(0)), toMs: Date.parse(iso(10)) } };
const hub = new DashboardHub({ resolver: { devicesForAnchor: async () => [], deviceExists: async () => true } });
const view = (deviceToken = 'pump', timeRange = range) => <DashboardRenderer
  definition={definition}
  registry={registry}
  hub={hub}
  timeRange={timeRange}
  timeZone="UTC"
  bindings={{ selected: { kind: 'device', deviceToken } }}
/>;

const alarm = (patch: Partial<AlarmRow> = {}): AlarmRow => ({
  token: 'alarm', originatorType: 'device', originatorToken: 'pump', alarmKey: 'low pressure', metricKey: 'pressure',
  state: 'CLEARED', acknowledged: true, severity: 'MAJOR', raisedTime: iso(-1), acknowledgedTime: iso(4),
  clearedTime: iso(8), acknowledgedBy: null, lastValue: null, ...patch,
});
const alarms = (results: AlarmRow[] = [], totalRecords = results.length) => ({ alarms: { results, pagination: { totalRecords } } });
const edge = (state: string, minute: number, deviceToken = 'pump') => ({ state, occurredTime: iso(minute), deviceToken });
const transitions = (results: ReturnType<typeof edge>[] = [], hasMore = false) => ({ stateChangeEvents: { results, pagination: { hasMore } } });
const g = vi.mocked(gql);
const alarmRegion = () => within(screen.getByRole('region', { name: 'Alarm timeline' }));
const presenceRegion = () => within(screen.getByRole('region', { name: 'Presence transitions' }));

beforeEach(() => { g.mockReset(); });
afterEach(cleanup);

it('reads the selected device and shared bounds, and draws only the current alarm cycle within them', async () => {
  g.mockImplementation(async (area) => area === 'device-management' ? alarms([
    alarm(),
    alarm({ token: 'next', alarmKey: 'overheat', raisedTime: iso(5), acknowledgedTime: iso(6), clearedTime: iso(12) }),
  ]) : transitions());
  const measurements = vi.spyOn(hub, 'subscribeWidget');
  try {
    render(view());
    await screen.findByText('overheat');
    const bounds = { startTime: iso(0), endTime: iso(10), pageNumber: 1, pageSize: 100 };
    expect(g.mock.calls).toEqual(expect.arrayContaining([
      ['device-management', expect.stringContaining('alarms(criteria:'), { criteria: { ...bounds, originatorType: 'device', originatorToken: 'pump' } }],
      ['event-management', expect.stringContaining('stateChangeEvents(criteria:'), { criteria: { ...bounds, includeTotal: false, deviceToken: 'pump' } }],
    ]));
    expect(g).toHaveBeenCalledTimes(2);
    expect(measurements).not.toHaveBeenCalled();
    expect(alarmRegion().getByText('Raised before this range')).toBeTruthy();
    const items = alarmRegion().getAllByRole('listitem');
    const milestones = items.filter((item) => item.querySelector(':scope > time'));
    expect(milestones.map((item) => [item.firstChild?.textContent, item.querySelector('time')?.dateTime])).toEqual([
      ['Acknowledged', iso(4)], ['Cleared', iso(8)], ['Raised', iso(5)], ['Acknowledged', iso(6)],
    ]);
  } finally {
    measurements.mockRestore();
  }
});

it('plots recorded connect and disconnect edges in time order without turning a demotion into an edge', async () => {
  g.mockImplementation(async (area) => area === 'device-management' ? alarms() : transitions([
    edge('DISCONNECTED', 9), edge('DEMOTED', 6), edge('CONNECTED', 2),
  ]));
  render(view());
  await screen.findByText('Connected');
  expect(presenceRegion().getAllByRole('listitem').map((item) => [item.firstChild?.textContent, item.querySelector('time')?.dateTime])).toEqual([
    ['Connected', iso(2)], ['Disconnected', iso(9)],
  ]);
});

it('shows both page limits even if the returned transition page contains no visible edges', async () => {
  g.mockImplementation(async (area) => area === 'device-management' ? alarms([alarm()], 101) : transitions([edge('DEMOTED', 5)], true));
  render(view());
  await screen.findByText('low pressure');
  expect(alarmRegion().getByRole('status').textContent).toContain('Only the newest page is shown');
  expect(presenceRegion().getByRole('status').textContent).toContain('Only the newest page is shown');
  expect(presenceRegion().queryByText(/No connect or disconnect events/)).toBeNull();
});

it.each(['device-management', 'event-management'] as const)('surfaces a failed %s read while the other widget renders', async (failure) => {
  g.mockImplementation(async (area) => {
    if (area === failure) throw new Error('denied upstream');
    return area === 'device-management' ? alarms([alarm()]) : transitions([edge('CONNECTED', 2)]);
  });
  render(view());
  const alarmFailed = failure === 'device-management';
  expect((await screen.findByRole('alert')).textContent).toContain('Could not load incident history');
  expect((alarmFailed ? alarmRegion() : presenceRegion()).getByRole('alert')).toBeTruthy();
  await screen.findByText(alarmFailed ? 'Connected' : 'low pressure');
  expect(screen.queryByText(/No alarm cycles|No connect or disconnect events/)).toBeNull();
});

it('ignores a late result after the bound device has changed', async () => {
  let finish: (value: ReturnType<typeof transitions>) => void = () => {};
  const old = new Promise<ReturnType<typeof transitions>>((resolve) => { finish = resolve; });
  g.mockImplementation(async (area, _doc, variables) => {
    if (area === 'device-management') return alarms();
    const { criteria } = variables as { criteria: { deviceToken: string } };
    return criteria.deviceToken === 'pump' ? old : transitions([edge('CONNECTED', 7, 'next')]);
  });
  const { rerender } = render(view());
  await screen.findByText('No alarm cycles overlap this range.');
  rerender(view('next'));
  await screen.findByText('Connected');
  await act(async () => { finish(transitions([edge('DISCONNECTED', 9)])); });
  expect(screen.getByText('Connected')).toBeTruthy();
  expect(screen.queryByText('Disconnected')).toBeNull();
});
