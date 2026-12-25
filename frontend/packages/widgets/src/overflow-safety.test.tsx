// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// jsdom cannot lay anything out, so these pin the STYLES and CONDITIONS that keep a widget
// inside its slot: the measured size is injected through a stubbed ResizeObserver, and the
// assertions read what the widget decided to render at that size.

import type { AlarmRow, MeasurementSample, WidgetInstance, WidgetType } from '@devicechain/dashboards';
import type { AlarmStreamState, MeasurementStreamState } from '@devicechain/widget-sdk';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { ALARM_COUNT_CAPTION_ROOM_PX, AlarmCount } from './widgets/alarm-count';
import { ALARM_TABLE_NARROW_PX, AlarmTable } from './widgets/alarm-table';
import { LatestCard } from './widgets/latest-card';

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

// Every observed element reports this content-box size on observe().
function stubElementSize(width: number, height: number, captionHeight = 14) {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(private cb: (entries: unknown[]) => void) {}
      observe(target: Element) {
        this.cb([{ contentRect: { width, height: target.hasAttribute('data-alarm-count-caption') ? captionHeight : height } }]);
      }
      disconnect() {}
    },
  );
}

const widget = (type: WidgetType, options: Record<string, unknown> = {}): WidgetInstance => ({
  id: 'w',
  type,
  layout: { base: { mode: 'grid' as const, col: 0, row: 0, cols: 2, rows: 2 } },
  datasource: undefined,
  options,
});

const sample: MeasurementSample = {
  id: 's',
  deviceToken: 'd',
  eventType: 0,
  occurredTime: '2026-07-05T12:00:00Z',
  name: 'fuel',
  value: 42.5,
  classifier: null,
};
const measurements: MeasurementStreamState = { latest: { fuel: sample }, samples: [sample], error: null };

const alarm: AlarmRow = {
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
};
const alarms: AlarmStreamState = { alarms: [alarm], total: 1, loading: false, error: null };

// The widget's own column: the first child of the frame's content column.
const columnOf = (container: HTMLElement) =>
  container.querySelector('[data-widget-content]')!.firstElementChild as HTMLElement;

describe('latest-card', () => {
  it('hides the timestamp when the measured box has no room for it (sitepulse card)', () => {
    stubElementSize(119, 32);
    render(<LatestCard widget={widget('latest-card')} data={measurements} />);
    expect(screen.getByText('42.5')).toBeTruthy();
    expect(screen.queryByText(/\d:\d\d/)).toBeNull();
  });

  it('shows the timestamp in a box that has room', () => {
    stubElementSize(400, 300);
    render(<LatestCard widget={widget('latest-card')} data={measurements} />);
    expect(screen.queryByText(/\d:\d\d/)).not.toBeNull();
  });

  it('shows the timestamp before the first measure', () => {
    render(<LatestCard widget={widget('latest-card')} data={measurements} />);
    expect(screen.queryByText(/\d:\d\d/)).not.toBeNull();
  });

  it('centres its column with safe alignment so excess is cut at one end, not both', () => {
    const { container } = render(<LatestCard widget={widget('latest-card')} data={measurements} />);
    expect(columnOf(container).style.justifyContent).toBe('safe center');
    expect(columnOf(container).style.overflow).toBe('hidden');
  });

  it('grows the value past the old 44 px cap in a large box', () => {
    stubElementSize(900, 600);
    render(<LatestCard widget={widget('latest-card')} data={measurements} />);
    expect(parseInt(screen.getByText('42.5').style.fontSize, 10)).toBeGreaterThan(44);
  });
});

describe('alarm-count', () => {
  it('centres its column safely and clips', () => {
    const { container } = render(<AlarmCount widget={widget('alarm-count')} data={alarms} />);
    expect(columnOf(container).style.justifyContent).toBe('safe center');
    expect(columnOf(container).style.overflow).toBe('hidden');
  });

  it('fits the count to the room the caption leaves in a short box', () => {
    stubElementSize(200, 40);
    render(<AlarmCount widget={widget('alarm-count')} data={alarms} />);
    const font = parseInt(screen.getByText('1').style.fontSize, 10);
    // lineHeight is 1, so the count's line is its font size; the caption sits under it.
    expect(font + ALARM_COUNT_CAPTION_ROOM_PX).toBeLessThanOrEqual(40);
  });

  it('reserves space for the measured caption when it wraps', () => {
    stubElementSize(100, 72, 32);
    render(<AlarmCount widget={widget('alarm-count')} data={alarms} />);
    expect(parseInt(screen.getByText('1').style.fontSize, 10)).toBeLessThanOrEqual(72 - 32);
  });

  it('grows the count past the old 56 px cap in a large box', () => {
    stubElementSize(900, 600);
    render(<AlarmCount widget={widget('alarm-count')} data={alarms} />);
    expect(parseInt(screen.getByText('1').style.fontSize, 10)).toBeGreaterThan(56);
  });
});

describe('alarm-table', () => {
  it('drops Status and Raised when narrow, keeping the columns an operator reads first', () => {
    stubElementSize(ALARM_TABLE_NARROW_PX - 1, 300);
    render(<AlarmTable widget={widget('alarm-table')} data={alarms} />);
    expect(screen.queryByRole('columnheader', { name: 'Status' })).toBeNull();
    expect(screen.queryByRole('columnheader', { name: 'Raised' })).toBeNull();
    for (const name of ['Severity', 'Originator', 'Alarm', 'Value']) {
      expect(screen.getByRole('columnheader', { name })).toBeTruthy();
    }
    // Header and body stay in step: the stripe plus four data cells per row.
    expect(screen.getByText('over-temperature').closest('tr')!.querySelectorAll('td')).toHaveLength(5);
  });

  it('wraps alarm keys at hyphens, never mid-word (action column squeezing the alarm column)', () => {
    stubElementSize(ALARM_TABLE_NARROW_PX - 1, 300);
    const long: AlarmRow = { ...alarm, token: 'a-2', alarmKey: 'tyre-pressure-low', originatorToken: 'haul-truck-07' };
    render(<AlarmTable widget={widget('alarm-table')} data={{ ...alarms, alarms: [long] }} />);
    const cellOf = (text: string) => screen.getByText(text).closest('td')!;
    for (const td of [cellOf('tyre-pressure-low'), cellOf('haul-truck-07')]) {
      // `anywhere` would split mid-word; break-word only does so as a last resort.
      expect(td.style.overflowWrap).toBe('break-word');
      expect(td.style.wordBreak).toBe('normal');
    }
    // One break opportunity after each hyphen, and none inside a word.
    const key = cellOf('tyre-pressure-low');
    expect(key.querySelectorAll('wbr')).toHaveLength(2);
    expect(key.innerHTML).toBe('tyre-<wbr>pressure-<wbr>low');
    expect(key.textContent).toBe('tyre-pressure-low');
  });

  it('keeps every column at the threshold width', () => {
    stubElementSize(ALARM_TABLE_NARROW_PX, 300);
    render(<AlarmTable widget={widget('alarm-table')} data={alarms} />);
    expect(screen.getByRole('columnheader', { name: 'Status' })).toBeTruthy();
    expect(screen.getByRole('columnheader', { name: 'Raised' })).toBeTruthy();
  });

  it('keeps every column before it is measured', () => {
    render(<AlarmTable widget={widget('alarm-table')} data={alarms} />);
    expect(screen.getByRole('columnheader', { name: 'Status' })).toBeTruthy();
  });
});

// Above the narrow threshold the table fits its columns to what they ask for. jsdom lays nothing
// out, so the geometry the table reads is supplied: the scroll box is `available` wide, each
// optional column is as wide as OPTIONAL says, and the table is as wide as the columns it
// currently renders ask for (`core` for the ones it always has), as an overflowing table is.
describe('alarm-table column fit', () => {
  const OPTIONAL = { type: 120, status: 110, raised: 170 } as const;
  let restore: (() => void) | undefined;

  afterEach(() => {
    restore?.();
    restore = undefined;
  });

  function stubGeometry(available: number, core: number) {
    stubElementSize(available, 300);
    const columnOfHead = (el: Element) => el.getAttribute('data-column') as keyof typeof OPTIONAL | null;
    const rect = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (this: Element) {
      let width = 0;
      if (this.tagName === 'TABLE') {
        width = core;
        for (const head of this.querySelectorAll('th[data-column]')) width += OPTIONAL[columnOfHead(head)!];
      } else if (this.tagName === 'TH' && columnOfHead(this)) {
        width = OPTIONAL[columnOfHead(this)!];
      }
      return { width, height: 0, top: 0, left: 0, right: width, bottom: 0, x: 0, y: 0, toJSON: () => ({}) } as DOMRect;
    });
    Object.defineProperty(HTMLElement.prototype, 'clientWidth', {
      configurable: true,
      get(this: HTMLElement) {
        return this.querySelector(':scope > table') ? available : 0;
      },
    });
    restore = () => {
      rect.mockRestore();
      delete (HTMLElement.prototype as { clientWidth?: number }).clientWidth;
    };
  }

  const headers = () => screen.getAllByRole('columnheader').map((th) => th.textContent);
  const grouped: AlarmStreamState = {
    ...alarms,
    alarms: [{ ...alarm, deviceType: { token: 'thermostat', name: 'Thermostat' } } as AlarmRow],
    typeTabs: {
      tabs: [{ token: 'thermostat', name: 'Thermostat', active: 1, worstSeverity: 'CRITICAL' }],
      selected: null,
      select: () => undefined,
    },
  } as unknown as AlarmStreamState;

  it('keeps every column when the row fits', () => {
    stubGeometry(700, 400); // 400 + status 110 + raised 170 = 680
    render(<AlarmTable widget={widget('alarm-table')} data={alarms} />);
    expect(headers()).toEqual(['Severity', 'Status', 'Originator', 'Alarm', 'Value', 'Raised']);
  });

  it('gives up Status before Raised, and only what it must', () => {
    stubGeometry(600, 400); // 680 does not fit; without status, 570 does
    render(<AlarmTable widget={widget('alarm-table')} data={alarms} />);
    expect(headers()).toEqual(['Severity', 'Originator', 'Alarm', 'Value', 'Raised']);
    // Header and body stay in step: the stripe plus five data cells.
    expect(screen.getByText('over-temperature').closest('tr')!.querySelectorAll('td')).toHaveLength(6);
    // The columns that are left still sit on one line.
    expect(screen.getByText('over-temperature').closest('td')!.style.whiteSpace).toBe('nowrap');
  });

  it('gives up the device type first in a grouped table', () => {
    stubGeometry(700, 400); // 400 + 120 + 110 + 170 = 800; without the type, 680 fits
    render(<AlarmTable widget={widget('alarm-table')} data={grouped} />);
    expect(headers()).toEqual(['Severity', 'Status', 'Originator', 'Alarm', 'Value', 'Raised']);
  });

  it('gives up Raised as well when Status alone is not enough', () => {
    stubGeometry(500, 400); // 680, then 570, then 400
    render(<AlarmTable widget={widget('alarm-table')} data={alarms} />);
    expect(headers()).toEqual(['Severity', 'Originator', 'Alarm', 'Value']);
    expect(screen.getByText('over-temperature').closest('td')!.style.whiteSpace).toBe('nowrap');
  });

  it('wraps the text columns when even the core columns are too wide', () => {
    stubGeometry(500, 520);
    render(<AlarmTable widget={widget('alarm-table')} data={alarms} />);
    expect(headers()).toEqual(['Severity', 'Originator', 'Alarm', 'Value']);
    expect(screen.getByText('over-temperature').closest('td')!.style.whiteSpace).toBe('normal');
  });

  it('measures afresh when the rows change, with every column back', () => {
    stubGeometry(600, 400);
    const view = render(<AlarmTable widget={widget('alarm-table')} data={alarms} />);
    expect(headers()).not.toContain('Status');
    // The same table with more room for the new rows: a decision made for the old ones must not
    // outlive them.
    restore?.();
    stubGeometry(700, 400);
    view.rerender(<AlarmTable widget={widget('alarm-table')} data={{ ...alarms, alarms: [{ ...alarm, lastValue: 1 }] }} />);
    expect(headers()).toEqual(['Severity', 'Status', 'Originator', 'Alarm', 'Value', 'Raised']);
  });
});
