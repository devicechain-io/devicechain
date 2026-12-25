// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { AlarmRow, WidgetActions, WidgetInstance, WidgetType } from '@devicechain/dashboards';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

// No globals config, so register testing-library's DOM teardown ourselves —
// otherwise renders leak across tests and text matches find stale elements.
afterEach(cleanup);

import {
  type AlarmStreamState,
  type WidgetSelect,
  WidgetSelectProvider,
  WidgetTimeZoneProvider,
} from '@devicechain/widget-sdk';
import { AlarmCount } from './widgets/alarm-count';
import { AlarmTable } from './widgets/alarm-table';
import { OpenBoardContext } from './board-navigation';

const widget = (
  type: WidgetType,
  options: Record<string, unknown> = {},
): WidgetInstance => ({
  id: 'w',
  type,
  layout: { base: { mode: 'grid' as const, col: 0, row: 0, cols: 2, rows: 2 } },
  datasource: undefined,
  options,
});

const alarm = (over: Partial<AlarmRow> = {}): AlarmRow => ({
  token: 'a-1',
  originatorType: 'device',
  originatorToken: 'thermostat-01',
  alarmKey: 'over-temperature',
  metricKey: 'temperature',
  state: 'ACTIVE',
  acknowledged: false,
  severity: 'CRITICAL',
  raisedTime: '2026-07-05T12:00:00Z',
  clearedTime: null,
  acknowledgedTime: null,
  acknowledgedBy: null,
  lastValue: 87.4,
  ...over,
});

const state = (over: Partial<AlarmStreamState> = {}): AlarmStreamState => ({
  alarms: [],
  total: 0,
  loading: false,
  error: null,
  ...over,
});

describe('AlarmTable', () => {
  it('intersects severity and state with the authorized page and resets on remount', () => {
    const boardWidget = widget('alarm-table', { viewerFilters: true, acknowledged: 'false' });
    const original = JSON.stringify(boardWidget);
    const data = state({ total: 2, alarms: [
      alarm({ alarmKey: 'high-pressure' }),
      alarm({ token: 'a-2', state: 'CLEARED', severity: 'MAJOR', alarmKey: 'low-flow' }),
    ] });
    const first = render(<AlarmTable widget={boardWidget} data={data} />);
    const severity = within(screen.getByRole('group', { name: 'Severity' })).getByRole('button', { name: 'Critical' });
    const cleared = within(screen.getByRole('group', { name: 'Status' })).getByRole('button', { name: 'Cleared' });
    expect(screen.getByRole('status').textContent).toBe('2 alarms');
    fireEvent.click(severity);
    expect(severity.getAttribute('aria-pressed')).toBe('true');
    expect(JSON.stringify(boardWidget)).toBe(original);
    expect(screen.getByText('high-pressure')).toBeTruthy();
    expect(screen.queryByText('low-flow')).toBeNull();
    expect(screen.getByRole('status').textContent).toBe('1 alarm');
    fireEvent.click(cleared);
    expect(screen.getByText('No alarms match the filters')).toBeTruthy();
    expect(screen.getByRole('status').textContent).toBe('0 alarms');
    fireEvent.click(severity);
    expect(screen.getByText('low-flow')).toBeTruthy();
    expect(screen.queryByText('high-pressure')).toBeNull();
    expect(JSON.stringify(boardWidget)).toBe(original);
    first.unmount();
    render(<AlarmTable widget={boardWidget} data={data} />);
    expect(screen.getByRole('status').textContent).toBe('2 alarms');
  });

  it('identifies capped filter results and failed reads even when the filter matches no rows', () => {
    const boardWidget = widget('alarm-table', { viewerFilters: true });
    const page = state({ total: 12, alarms: [alarm()] });
    const { rerender } = render(<AlarmTable widget={boardWidget} data={page} />);
    fireEvent.click(screen.getByRole('button', { name: 'Major' }));
    expect(screen.getByRole('status').textContent).toBe('0 matching in 1 loaded of 12 alarms');
    expect(screen.getByText('No matching alarms in the loaded rows')).toBeTruthy();
    rerender(<AlarmTable widget={boardWidget} data={{ ...page, error: new Error('read failed') }} />);
    expect(screen.getByRole('status').textContent).toContain('The alarms could not be read.');
    expect(screen.queryByText('No alarms')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Major' }));
    expect(screen.queryByText('over-temperature')).toBeNull();
  });

  it.each([
    ['en', 'Alarms'],
    ['es', 'Alarmas'],
  ])('makes the read-only scroll region focusable and named in %s', (locale, name) => {
    const previousLang = document.documentElement.lang;
    document.documentElement.lang = locale;
    try {
      render(<AlarmTable widget={widget('alarm-table')} data={state({ alarms: [alarm()], total: 1 })} />);
      expect(screen.queryByRole('button')).toBeNull();
      const region = screen.getByRole('region', { name });
      expect(region).toBe(screen.getByRole('table').parentElement);
      expect(region.style.overflow).toBe('auto');
      expect(region.tabIndex).toBe(0);
      region.focus();
      expect(document.activeElement).toBe(region);
      // Focus is the prerequisite for native scrolling; jsdom cannot prove scroll movement.
    } finally {
      document.documentElement.lang = previousLang;
    }
  });

  it('renders a row per alarm with severity label, originator, key and value', () => {
    const alarms = [
      alarm({ token: 'a-1', severity: 'CRITICAL', alarmKey: 'over-temperature', originatorToken: 'thermostat-01', lastValue: 87.4 }),
      alarm({ token: 'a-2', severity: 'MAJOR', alarmKey: 'low-battery', originatorToken: 'sensor-14', lastValue: 12 }),
    ];
    render(<AlarmTable widget={widget('alarm-table')} data={state({ alarms, total: 2 })} />);

    expect(screen.getByText('Critical')).toBeTruthy();
    expect(screen.getByText('Major')).toBeTruthy();
    expect(screen.getByText('over-temperature')).toBeTruthy();
    expect(screen.getByText('low-battery')).toBeTruthy();
    expect(screen.getByText('thermostat-01')).toBeTruthy();
    expect(screen.getByText('sensor-14')).toBeTruthy();
    expect(screen.getByText('87.4')).toBeTruthy();
    expect(screen.getByText('12')).toBeTruthy();
  });

  it('rounds the value column to the configured precision', () => {
    const alarms = [alarm({ token: 'a-1', lastValue: 31.19073834583732 })];
    render(<AlarmTable widget={widget('alarm-table', { precision: 1 })} data={state({ alarms, total: 1 })} />);
    expect(screen.getByText('31.2')).toBeTruthy();
    expect(screen.queryByText('31.19073834583732')).toBeNull();
  });

  it('never prints a full-width float when no precision is configured', () => {
    const alarms = [alarm({ token: 'a-1', lastValue: 30.203057033956792 })];
    render(<AlarmTable widget={widget('alarm-table')} data={state({ alarms, total: 1 })} />);
    expect(screen.getByText('30.203')).toBeTruthy();
    expect(screen.queryByText('30.203057033956792')).toBeNull();
  });

  it('shows "No alarms" when the (loaded) list is empty', () => {
    render(<AlarmTable widget={widget('alarm-table')} data={state({ alarms: [], loading: false })} />);
    expect(screen.getByText('No alarms')).toBeTruthy();
  });

  it('shows "Loading…" while loading with no rows yet', () => {
    render(<AlarmTable widget={widget('alarm-table')} data={state({ alarms: [], loading: true })} />);
    expect(screen.getByText('Loading…')).toBeTruthy();
  });
});

// Originator drill (ADR-039 selection amendment): with a selectionTarget option AND a
// wired select callback, a device originator becomes a link that re-points the target
// slot; without either it stays plain text.
describe('AlarmTable originator drill', () => {
  it('opens the authored board only for rows with a device originator', () => {
    const openBoard = vi.fn();
    const alarms = [alarm({ token: 'a-1', originatorType: 'device', originatorToken: 'thermostat-07' }),
      alarm({ token: 'a-2', originatorType: 'asset', originatorToken: 'building-03' })];
    render(<OpenBoardContext.Provider value={openBoard}>
      <AlarmTable widget={widget('alarm-table', { openBoard: 'device-detail', openBoardSlot: 'device' })}
        data={state({ alarms, total: 2 })} />
    </OpenBoardContext.Provider>);
    expect(screen.queryByRole('button', { name: /building/ })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /thermostat/ }));
    expect(openBoard).toHaveBeenCalledWith({ boardToken: 'device-detail', slot: 'device', deviceToken: 'thermostat-07' });
  });

  const drillWidget = () => widget('alarm-table', { selectionTarget: 'selectedThermostat' });

  it('fires select({slot, device-binding}) when a device originator is clicked', () => {
    const select: WidgetSelect = vi.fn();
    const alarms = [alarm({ token: 'a-1', originatorType: 'device', originatorToken: 'thermostat-07' })];
    render(
      <WidgetSelectProvider select={select}>
        <AlarmTable widget={drillWidget()} data={state({ alarms, total: 1 })} />
      </WidgetSelectProvider>,
    );
    fireEvent.click(screen.getByText('thermostat-07'));
    expect(select).toHaveBeenCalledWith({
      slot: 'selectedThermostat',
      binding: { kind: 'device', deviceToken: 'thermostat-07' },
    });
  });

  it('renders a plain (non-clickable) originator when no select is wired', () => {
    const alarms = [alarm({ token: 'a-1', originatorType: 'device', originatorToken: 'thermostat-07' })];
    render(<AlarmTable widget={drillWidget()} data={state({ alarms, total: 1 })} />);
    // Present as text, but not as a button.
    expect(screen.getByText('thermostat-07')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /thermostat-07/i })).toBeNull();
  });

  it('does not make a non-device originator a drill link', () => {
    const select: WidgetSelect = vi.fn();
    const alarms = [alarm({ token: 'a-1', originatorType: 'asset', originatorToken: 'asset-3' })];
    render(
      <WidgetSelectProvider select={select}>
        <AlarmTable widget={drillWidget()} data={state({ alarms, total: 1 })} />
      </WidgetSelectProvider>,
    );
    fireEvent.click(screen.getByText('asset-3'));
    expect(select).not.toHaveBeenCalled();
  });
});

// A fake action seam: records ack/clear calls and gates on a fixed authority.
function fakeActions(can: boolean): WidgetActions {
  return {
    acknowledgeAlarm: vi.fn().mockResolvedValue(undefined),
    clearAlarm: vi.fn().mockResolvedValue(undefined),
    can: () => can,
  };
}

describe('AlarmTable actions', () => {
  it('renders no Actions column without an action seam (read-only default)', () => {
    render(<AlarmTable widget={widget('alarm-table')} data={state({ alarms: [alarm()], total: 1 })} />);
    expect(screen.queryByText('Actions')).toBeNull();
    expect(screen.queryByText('Ack')).toBeNull();
  });

  it('hides actions when the viewer lacks alarm:write', () => {
    render(
      <AlarmTable
        widget={widget('alarm-table')}
        data={state({ alarms: [alarm()], total: 1 })}
        actions={fakeActions(false)}
      />,
    );
    expect(screen.queryByText('Actions')).toBeNull();
    expect(screen.queryByText('Ack')).toBeNull();
  });

  it('keeps the actions at the right edge while the other columns scroll', () => {
    render(
      <AlarmTable
        widget={widget('alarm-table')}
        data={state({ alarms: [alarm({ state: 'ACTIVE' })], total: 1 })}
        actions={fakeActions(true)}
      />,
    );
    for (const box of [screen.getByText('Actions'), screen.getByText('Clear').closest('td')!]) {
      expect(box.style.position).toBe('sticky');
      expect(box.style.right).toBe('0px');
    }
  });

  it('an active unacknowledged alarm gets Ack + Clear, and clicking Ack calls the seam', () => {
    const actions = fakeActions(true);
    render(
      <AlarmTable
        widget={widget('alarm-table')}
        data={state({ alarms: [alarm({ token: 'a-1', acknowledged: false, state: 'ACTIVE' })], total: 1 })}
        actions={actions}
      />,
    );
    expect(screen.getByText('Actions')).toBeTruthy();
    expect(screen.getByText('Clear')).toBeTruthy();
    fireEvent.click(screen.getByText('Ack'));
    expect(actions.acknowledgeAlarm).toHaveBeenCalledWith('a-1');
  });

  it('an acknowledged active alarm shows Clear but not Ack, and clicking Clear calls the seam', () => {
    const actions = fakeActions(true);
    render(
      <AlarmTable
        widget={widget('alarm-table')}
        data={state({ alarms: [alarm({ token: 'a-2', acknowledged: true, state: 'ACTIVE' })], total: 1 })}
        actions={actions}
      />,
    );
    expect(screen.queryByText('Ack')).toBeNull();
    fireEvent.click(screen.getByText('Clear'));
    expect(actions.clearAlarm).toHaveBeenCalledWith('a-2');
  });

  it('a cleared alarm is terminal — no action buttons', () => {
    render(
      <AlarmTable
        widget={widget('alarm-table')}
        data={state({ alarms: [alarm({ state: 'CLEARED', acknowledged: true })], total: 1 })}
        actions={fakeActions(true)}
      />,
    );
    expect(screen.queryByText('Ack')).toBeNull();
    expect(screen.queryByText('Clear')).toBeNull();
  });
});

describe('AlarmCount', () => {
  it('shows the server total', () => {
    render(
      <AlarmCount
        widget={widget('alarm-count')}
        data={state({ alarms: [alarm({ severity: 'MAJOR' })], total: 7 })}
      />,
    );
    expect(screen.getByText('7')).toBeTruthy();
    expect(screen.getByText(/worst in loaded alarms: Major/)).toBeTruthy();
  });

  it('shows a read error when a count refresh failed', () => {
    render(<AlarmCount widget={widget('alarm-count')} data={state({ total: 7, alarms: [alarm()], error: new Error('failed') })} />);
    expect(screen.getByText('The alarm counts could not be read.')).toBeTruthy();
    expect(screen.queryByText('7')).toBeNull();
  });

  it('pluralizes the label: "alarm" at one, "alarms" otherwise', () => {
    const { rerender } = render(
      <AlarmCount widget={widget('alarm-count')} data={state({ alarms: [alarm()], total: 1 })} />,
    );
    expect(screen.getByText('alarm')).toBeTruthy();

    rerender(<AlarmCount widget={widget('alarm-count')} data={state({ alarms: [], total: 2 })} />);
    expect(screen.getByText('alarms')).toBeTruthy();
  });

  it('shows an em dash while loading before any total is known', () => {
    render(<AlarmCount widget={widget('alarm-count')} data={state({ total: 0, loading: true })} />);
    expect(screen.getByText('—')).toBeTruthy();
  });
});

describe('AlarmTable raised time zone', () => {
  const alarms = [alarm({ raisedTime: '2026-10-07T02:08:54Z' })];

  it('is the viewer-local rendering when no zone is provided (unchanged default)', () => {
    render(<AlarmTable widget={widget('alarm-table')} data={state({ alarms, total: 1 })} />);
    expect(screen.getByText(new Date('2026-10-07T02:08:54Z').toLocaleString())).toBeTruthy();
  });

  it('is the pinned zone’s clock, with its name, when a host provides one', () => {
    render(
      <WidgetTimeZoneProvider timeZone="UTC">
        <AlarmTable widget={widget('alarm-table')} data={state({ alarms, total: 1 })} />
      </WidgetTimeZoneProvider>,
    );
    const want = new Date('2026-10-07T02:08:54Z').toLocaleString(undefined, { timeZone: 'UTC', timeZoneName: 'short' });
    expect(screen.getByText(want)).toBeTruthy();
    expect(want).toContain('UTC');
  });
});

describe('alarm severity colours', () => {
  // One palette: the stripe an alarm row paints is the SDK severity token (here the light
  // fallback, as jsdom has no host tokens), the same colour a threshold band uses.
  it('paints a row in the SDK severity token colour, and INDETERMINATE in the muted foreground', () => {
    const { container } = render(
      <AlarmTable
        widget={widget('alarm-table')}
        data={state({
          alarms: [
            alarm({ token: 'a-1', severity: 'CRITICAL' }),
            alarm({ token: 'a-2', severity: 'INDETERMINATE', alarmKey: 'k2' }),
          ],
          total: 2,
        })}
      />,
    );
    const stripes = Array.from(container.querySelectorAll('tbody td[aria-hidden="true"]')) as HTMLElement[];
    // jsdom normalises colours to rgb(), so compare against the same value set the same way.
    const reference = document.createElement('div');
    reference.style.background = 'hsl(0, 72%, 46%)';
    expect(stripes[0].style.background).toBe(reference.style.background);
    expect(stripes[1].style.background).toBe('hsl(var(--muted-foreground))');
  });
});

it('shows loaded alarm names and keeps originator tokens and alarm keys in tooltips', () => {
  const data = state({ total: 2, alarms: [
    alarm({ originatorName: 'Meeting room 3', alarmName: 'Poor air quality' }),
    alarm({ token: 'a-2', originatorToken: 'kitchen', alarmKey: 'room-too-hot' }),
  ] });
  render(<AlarmTable widget={widget('alarm-table')} data={data} />);
  expect(screen.getByText('Meeting room 3').closest('[aria-description]')?.getAttribute('aria-description')).toContain('thermostat-01');
  expect(screen.getByText('Poor air quality').closest('[aria-description]')?.getAttribute('aria-description')).toContain('over-temperature');
  expect(screen.getByText('kitchen').closest('[aria-description]')?.getAttribute('aria-description')).toBe('kitchen');
  expect(screen.getByText('room-too-hot').closest('[aria-description]')?.getAttribute('aria-description')).toBe('room-too-hot');
});

it('shows known alarm units in the four-column layout and keeps a missing value bare', () => {
  vi.stubGlobal('ResizeObserver', class {
    constructor(private readonly callback: ResizeObserverCallback) {}
    observe() {
      this.callback([{ contentRect: { width: 390, height: 240 } } as ResizeObserverEntry], this as unknown as ResizeObserver);
    }
    disconnect() {}
  });
  try {
    const data = state({ total: 3, alarms: [
      alarm({ lastValue: 1364, unit: 'ppm' }),
      alarm({ token: 'a-2', lastValue: 28 }),
      alarm({ token: 'a-3', lastValue: null, unit: 'ppm' }),
    ] });
    render(<AlarmTable widget={widget('alarm-table')} data={data} />);
    expect(screen.getAllByRole('columnheader').map((head) => head.textContent)).toEqual(['Severity', 'Originator', 'Alarm', 'Value']);
    expect(screen.getByText('1364 ppm')).toBeTruthy();
    expect(screen.getByText('28')).toBeTruthy();
    expect(screen.getByText('—')).toBeTruthy();
  } finally {
    vi.unstubAllGlobals();
  }
});
