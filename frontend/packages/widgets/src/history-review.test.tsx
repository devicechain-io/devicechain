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
const view = (deviceToken = 'pump', timeRange = range, source = hub) => <DashboardRenderer
  definition={definition}
  registry={registry}
  hub={source}
  timeRange={timeRange}
  timeZone="UTC"
  bindings={{ selected: { kind: 'device', deviceToken } }}
/>;

const alarm = (patch: Partial<AlarmRow> = {}): AlarmRow => ({
  token: 'alarm', originatorType: 'device', originatorToken: 'pump', alarmKey: 'low pressure', metricKey: 'pressure',
  state: 'CLEARED', acknowledged: true, severity: 'MAJOR', raisedTime: iso(-1), acknowledgedTime: iso(4),
  clearedTime: iso(8), acknowledgedBy: null, lastValue: null, ...patch,
});
const alarms = (results: AlarmRow[] = [], endCursor: string | null = null, hasMore = endCursor !== null, total = results.length) =>
  ({ alarms: { results, endCursor, pagination: { hasMore, totalRecords: total } } });
const edge = (state: string, minute: number, deviceToken = 'pump') => ({ state, occurredTime: iso(minute), deviceToken, sessionId: 's1' });
const transitions = (results: ReturnType<typeof edge>[] = [], endCursor: string | null = null, hasMore = endCursor !== null, total = results.length) =>
  ({ stateChangeEvents: { results, endCursor, pagination: { hasMore, totalRecords: total } } });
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
    const bounds = { startTime: iso(0), endTime: iso(10), pageNumber: 1, pageSize: 200 };
    expect(g.mock.calls).toEqual(expect.arrayContaining([
      ['device-management', expect.stringContaining('alarms(criteria:'), { after: '', criteria: { ...bounds, originatorType: 'device', originatorToken: 'pump' } }],
      ['event-management', expect.stringContaining('stateChangeEvents(criteria:'), { after: '', criteria: { ...bounds, includeTotal: false, deviceToken: 'pump' } }],
    ]));
    // One page and one total read per feed: the total is how a finished walk proves it saw every row.
    expect(g).toHaveBeenCalledTimes(4);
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
  g.mockImplementation(async (area, _doc, variables) => {
    const { after } = variables as { after: string };
    const next = after + 'more';
    return area === 'device-management' ? alarms([alarm()], next) : transitions([edge('DEMOTED', 5)], next);
  });
  render(view());
  await screen.findByText('low pressure');
  expect(alarmRegion().getByRole('status').textContent).toContain('Only the newest are shown');
  expect(presenceRegion().getByRole('status').textContent).toContain('Only the newest are shown');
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
  expect(screen.queryByText(/No alarm's latest cycle|No connect or disconnect events/)).toBeNull();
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
  await screen.findByText(/No alarm's latest cycle overlaps this range/);
  rerender(view('next'));
  await screen.findByText('Connected');
  await act(async () => { finish(transitions([edge('DISCONNECTED', 9)])); });
  expect(screen.getByText('Connected')).toBeTruthy();
  expect(screen.queryByText('Disconnected')).toBeNull();
});

it('says the alarm timeline holds only each alarm\'s latest cycle, so an empty range is not proof of no alarm', async () => {
  g.mockImplementation(async (area) => area === 'device-management' ? alarms() : transitions());
  render(view());
  const empty = await alarmRegion().findByText(/No alarm's latest cycle overlaps this range/);
  expect(empty.textContent).toMatch(/raised again keeps only its newest cycle/);
});

it('lists an oldest-first host page in time order too', async () => {
  g.mockImplementation(async (area) => area === 'device-management' ? alarms() : transitions([
    edge('CONNECTED', 2), edge('DISCONNECTED', 9),
  ]));
  render(view());
  await screen.findByText('Connected');
  expect(presenceRegion().getAllByRole('listitem').map((item) => item.firstChild?.textContent)).toEqual(['Connected', 'Disconnected']);
});

it('reads past the first page, so rows beyond it are shown rather than hidden behind a narrowing hint', async () => {
  // 250 alarms active through the whole range: every narrower window overlaps all of them, so
  // only paging can reach the oldest.
  const all = Array.from({ length: 250 }, (_, i) => alarm({ token: `alarm-${i}`, alarmKey: `alarm ${i}`, clearedTime: null, state: 'ACTIVE' }));
  const edges = Array.from({ length: 250 }, (_, i) => ({
    ...edge(i % 2 ? 'DISCONNECTED' : 'CONNECTED', 0), occurredTime: new Date(Date.parse(iso(10)) - (i + 1) * 2000).toISOString(),
  }));
  g.mockImplementation(async (area, _doc, variables) => {
    const { after, criteria: { pageSize } } = variables as { after: string; criteria: { pageSize: number } };
    const from = Number(after);
    const end = from + pageSize;
    return area === 'device-management'
      ? alarms(all.slice(from, end), String(end), end < all.length, all.length)
      : transitions(edges.slice(from, end), String(end), end < edges.length, edges.length);
  });
  render(view());
  await alarmRegion().findByText('alarm 249');
  expect(alarmRegion().queryByRole('status')).toBeNull();
  await screen.findAllByText('Connected');
  expect(presenceRegion().getAllByRole('listitem')).toHaveLength(250);
  expect(presenceRegion().queryByRole('status')).toBeNull();
});

it.each([1_000, 1_001])('reads at most five pages and warns only when more than 1,000 rows are available (%i rows)', async (total) => {
  const alarmsInRange = Array.from({ length: total }, (_, i) => alarm({
    token: `cycle-${i}`, alarmKey: `Cycle ${i}`, raisedTime: iso(1), acknowledgedTime: null, clearedTime: null, state: 'ACTIVE',
  }));
  const edgesInRange = Array.from({ length: total }, (_, i) => ({
    ...edge(i % 2 ? 'DISCONNECTED' : 'CONNECTED', 0),
    occurredTime: new Date(Date.parse(iso(10)) - (i + 1) * 500).toISOString(),
  }));
  g.mockImplementation(async (area, _doc, variables) => {
    const { after, criteria: { pageSize } } = variables as { after: string; criteria: { pageSize: number } };
    const from = after === '' ? 0 : Number(after);
    const to = from + pageSize;
    const endCursor = to < total ? String(to) : null;
    return area === 'device-management'
      ? alarms(alarmsInRange.slice(from, to), endCursor, endCursor !== null, total)
      : transitions(edgesInRange.slice(from, to), endCursor, endCursor !== null, total);
  });

  render(view());
  await screen.findByText('Cycle 0');
  await screen.findAllByText('Connected');

  for (const area of ['device-management', 'event-management']) {
    // The single-row total reads are not pages.
    const pages = g.mock.calls.filter(([calledArea, , variables]) => calledArea === area
      && (variables as { criteria: { pageSize: number } }).criteria.pageSize !== 1).map(([, , variables]) => {
      const { after, criteria: { pageSize } } = variables as { after: string; criteria: { pageSize: number } };
      return [after, pageSize];
    });
    expect(pages, area).toEqual([['', 200], ['200', 200], ['400', 200], ['600', 200], ['800', 200]]);
  }
  expect(alarmRegion().getAllByText(/^Cycle \d+$/).map((heading) => heading.textContent))
    .toEqual(alarmsInRange.slice(0, 1_000).map(({ alarmKey }) => alarmKey));
  const listedEdges = [...presenceRegion().getByRole('list').children].map((item) => [
    item.firstChild?.textContent, item.querySelector('time')?.dateTime,
  ]);
  expect(listedEdges).toEqual(edgesInRange.slice(0, 1_000).reverse().map(({ state, occurredTime }) => [
    state === 'CONNECTED' ? 'Connected' : 'Disconnected', occurredTime,
  ]));
  for (const region of [alarmRegion(), presenceRegion()]) {
    if (total === 1_001) {
      expect(region.getByRole('status').textContent).toBe('This range holds more results than can be listed. Only the newest are shown.');
    } else {
      expect(region.queryByRole('status')).toBeNull();
    }
  }
}, 15_000);

it('lists overlapping alarm cycles and presence edges once when pages shift', async () => {
  const boundary = alarm({ token: 'boundary', alarmKey: 'First boundary cycle' });
  const firstAlarms = [
    ...Array.from({ length: 199 }, (_, i) => alarm({ token: `cycle-${i}` })),
    boundary,
  ];
  const repeated = edge('CONNECTED', 4);
  const firstEdges = [
    ...Array.from({ length: 199 }, (_, i) => ({
      ...edge('CONNECTED', 10), occurredTime: new Date(Date.parse(iso(10)) - i * 1000).toISOString(),
    })),
    repeated,
  ];
  g.mockImplementation(async (area, _doc, variables) => {
    const { after } = variables as { after: string };
    const first = after === '';
    if (area === 'device-management') {
      return alarms(first ? firstAlarms : [
        { ...boundary, alarmKey: 'Repeated boundary cycle' },
        alarm({ token: 'fresh', alarmKey: 'Fresh cycle' }),
      ], first ? 'next' : null);
    }
    return first
      ? transitions(firstEdges, 'next')
      : transitions([{ ...repeated }, edge('DISCONNECTED', 4), edge('CONNECTED', 3)]);
  });

  render(view());
  await screen.findByText('Fresh cycle');
  await screen.findAllByText('Connected');

  // A later page's version of an alarm seen twice is its newer one; it is listed once.
  expect(alarmRegion().getAllByText('Repeated boundary cycle')).toHaveLength(1);
  expect(alarmRegion().queryByText('First boundary cycle')).toBeNull();
  expect(alarmRegion().getByText('Fresh cycle')).toBeTruthy();
  const edges = presenceRegion().getAllByRole('listitem')
    .map((item) => [item.firstChild?.textContent, item.querySelector('time')?.dateTime]);
  expect(edges).toHaveLength(202);
  expect(edges.filter(([, time]) => time === iso(3) || time === iso(4))).toEqual([
    ['Connected', iso(3)], ['Connected', iso(4)], ['Disconnected', iso(4)],
  ]);
});

it('reads a fixed window again on the board refresh after a failed read', async () => {
  const refresh = hub.enableBoardRefresh();
  let down = true;
  g.mockImplementation(async (area) => {
    if (down) throw new Error('unavailable');
    return area === 'device-management' ? alarms([alarm()]) : transitions([edge('CONNECTED', 2)]);
  });
  render(view());
  await vi.waitFor(() => expect(screen.getAllByRole('alert')).toHaveLength(2));
  expect(refresh.snapshot().stale).toBe(true);
  down = false;
  await act(async () => { refresh.refresh(); });
  await alarmRegion().findByText('low pressure');
  await presenceRegion().findByText('Connected');
  expect(screen.queryByRole('alert')).toBeNull();
  expect(refresh.snapshot().stale).toBe(false);
});

it('unregisters both incident readers from board refresh on unmount', async () => {
  const freshHub = new DashboardHub({ resolver: { devicesForAnchor: async () => [], deviceExists: async () => true } });
  const refresh = freshHub.enableBoardRefresh();
  g.mockImplementation(async (area) => {
    if (area === 'event-management') throw new Error('unavailable');
    return alarms([alarm()]);
  });
  const { unmount } = render(view('pump', range, freshHub));
  await screen.findByText('low pressure');
  await screen.findByRole('alert');
  expect(presenceRegion().getByRole('alert')).toBeTruthy();
  expect(refresh.snapshot()).toEqual({ lastUpdated: expect.any(Number), stale: true, canRefresh: true });
  expect(g).toHaveBeenCalledTimes(3);

  unmount();
  expect(refresh.snapshot()).toEqual({ lastUpdated: null, stale: false, canRefresh: false });
  await act(async () => { refresh.refresh(); });
  expect(g).toHaveBeenCalledTimes(3);
});
