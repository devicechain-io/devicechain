// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { BoardRefresh, type FleetHistory, type FleetHistoryRequest, type WidgetDataSource, type WidgetInstance } from '@devicechain/dashboards';
import { act, cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import { WidgetDataSourceContext } from '../widget-data-source';
import { FleetHistoryChart, historyCoverage, historyLine } from './fleet-history';

vi.mock('@devicechain/widget-sdk/echarts', async (original) => ({
  ...await original<typeof import('@devicechain/widget-sdk/echarts')>(),
  EChart: ({ option }: { option: { series: { data: { value: number[] }[] }[] } }) =>
    <span data-testid="plot">{option.series[0].data[0].value[1]}</span>,
}));

beforeEach(() => {
  document.documentElement.lang = 'en';
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} });
});
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const point = (minute: number, sum: number | null, count = 2) => ({
  at: new Date(minute * 60000).toISOString(), expected: 2, count, stale: 0, missing: 2 - count, partial: count < 2,
  statistics: sum == null ? null : { sum, avg: sum / count, min: 0, max: sum },
});
const answer = (sum: number): FleetHistory => ({
  emptyGroup: false, calculatedAt: new Date(0).toISOString(), points: [point(1, sum)],
});

it('keeps a gap between two readings for every statistic, including count', () => {
  for (const stat of ['avg', 'sum', 'min', 'max', 'count'] as const) {
    const line = historyLine([point(1, 0), point(2, null, 0), point(3, 8, 1)], stat);
    expect(line.connectNulls).toBe(false);
    expect(line.emphasis).toEqual({ disabled: true });
    expect(line.data.map((d) => d.value[1])).toEqual([stat === 'count' ? 2 : 0, null, stat === 'count' ? 1 : stat === 'min' ? 0 : 8]);
    expect(line.data[2].symbol).toBe('diamond');
  }
});

it('shows coverage with the number missing', () => {
  expect(historyCoverage(point(1, 8, 1))).toBe('1 of 2 devices, 1 with no reading');
});

function mount() {
  let viewer = 0;
  const listeners = new Set<() => void>();
  const changeViewer = () => act(() => {
    viewer++;
    for (const listener of listeners) listener();
  });
  const readFleetHistory = vi.fn<(request: FleetHistoryRequest) => Promise<FleetHistory | null>>();
  const boardRefresh = new BoardRefresh();
  const hub = {
    boardRefresh, readFleetHistory, fleetSession: {
      getSnapshot: () => viewer,
      subscribe: (listener: () => void) => {
        listeners.add(listener);
        return () => { listeners.delete(listener); };
      },
    },
  } as unknown as WidgetDataSource;
  const chart = (groupToken = 'north', unit = 'W') => {
    const options = { groupToken, unit, measurement: 'power', stat: 'sum', interval: '300', maxAgeSeconds: 300 };
    return <WidgetDataSourceContext.Provider value={hub}>
      <FleetHistoryChart data={null} widget={{ options } as unknown as WidgetInstance} />
    </WidgetDataSourceContext.Provider>;
  };
  return { readFleetHistory, chart, changeViewer, boardRefresh };
}

it.each(['viewer', 'group', 'unit'])('clears immediately and drops late points after a %s change', async (change) => {
  const { readFleetHistory, chart, changeViewer, boardRefresh } = mount();
  let finish!: (series: FleetHistory) => void;
  readFleetHistory.mockResolvedValueOnce(answer(11))
    .mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }))
    .mockImplementationOnce(() => new Promise(() => {}));
  const view = render(chart());
  expect((await screen.findByTestId('plot')).textContent).toBe('11');
  act(() => boardRefresh.refresh());
  expect(readFleetHistory).toHaveBeenCalledTimes(2);
  if (change === 'viewer') changeViewer();
  else view.rerender(change === 'unit' ? chart('north', 'kW') : chart('south'));
  expect(screen.queryByTestId('plot')).toBeNull();
  await act(async () => { finish(answer(12)); });
  expect(screen.queryByTestId('plot')).toBeNull();
  expect(readFleetHistory.mock.calls[2][0]).toMatchObject({
    groupToken: change === 'group' ? 'south' : 'north', unit: change === 'unit' ? 'kW' : 'W', name: 'power',
  });
});

it('replaces a point with the corrected result on refresh', async () => {
  const { readFleetHistory, chart, boardRefresh } = mount();
  readFleetHistory.mockResolvedValueOnce(answer(4)).mockResolvedValueOnce(answer(9));
  render(chart());
  expect((await screen.findByTestId('plot')).textContent).toBe('4');
  await act(async () => boardRefresh.refresh());
  expect(screen.getByTestId('plot').textContent).toBe('9');
});

it('shows plain text without a signed-in data source', () => {
  render(<FleetHistoryChart data={null} widget={{ options: {} } as unknown as WidgetInstance} />);
  expect(screen.getByText(/fleet history is unavailable/i)).toBeTruthy();
});
