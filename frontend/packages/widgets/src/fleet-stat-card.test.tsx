// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The fleet mode of the stat card as a component: what it prints for the state it is given. The
// feed that produces the state is covered in fleet-stat-feed.test.tsx.

import type { FleetLatest, FleetRefusalCode, WidgetInstance } from '@devicechain/dashboards';
import { cleanup, render } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';

import type { FleetCardState } from './fleet-stat-model';
import { fleetStatStrings } from './fleet-stat-strings';
import { StatCard } from './widgets/stat-card';

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  document.documentElement.lang = 'en';
});
beforeAll(() => {
  document.documentElement.lang = 'en';
});

function sizedAt(width: number, height: number) {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(private cb: (entries: unknown[]) => void) {}
      observe() {
        this.cb([{ contentRect: { width, height } }]);
      }
      disconnect() {}
    },
  );
}

const total = (over: Partial<FleetLatest> = {}): FleetLatest => ({
  sum: 480,
  average: 10,
  min: 2,
  max: 40,
  count: 48,
  unit: 'L',
  asOf: '2026-12-19T10:00:00Z',
  coverage: { visibleMembers: 50, contributing: 48, stale: 2, missing: 0 },
  ...over,
});
const ready = (value: FleetLatest = total(), extra: Partial<Extract<FleetCardState, { status: 'ready' }>> = {}): FleetCardState => ({
  status: 'ready',
  value,
  readAt: Date.parse('2026-12-19T10:00:01Z'),
  ...extra,
});

const widget = (options: Record<string, unknown> = {}): WidgetInstance =>
  ({
    id: 'w',
    type: 'stat-card',
    layout: { base: { mode: 'grid', col: 0, row: 0, cols: 3, rows: 3 } },
    datasource: { kind: 'fleet', target: { kind: 'group', token: 'tanks' }, measurements: ['fuel'] },
    options: { stat: 'sum', ...options },
  }) as unknown as WidgetInstance;

function show(state: FleetCardState | null, options: Record<string, unknown> = {}, size: [number, number] = [320, 220]) {
  sizedAt(...size);
  const data = { fleet: state, aggregates: { status: 'loading' }, latest: {}, samples: [], error: null };
  return render(<StatCard widget={widget(options)} data={data as never} />);
}
const text = () => document.body.textContent ?? '';
const readout = () => document.querySelector('[data-level-readout]');

describe('a fleet stat card', () => {
  it('shows the total with its unit and what it totals', () => {
    show(ready(total({ coverage: { visibleMembers: 48, contributing: 48, stale: 0, missing: 0 } })));
    expect(readout()?.textContent).toBe('480L');
    expect(text()).toContain('Sum · 48 devices');
    // Complete coverage needs no coverage line.
    expect(document.querySelector('[data-fleet-coverage]')).toBeNull();
  });

  it('says how many devices it covers whenever that is not all of them', () => {
    show(ready());
    expect(readout()?.textContent).toBe('480L');
    expect(document.querySelector('[data-fleet-coverage]')?.textContent).toBe('48 of 50 devices, 2 stale');
    cleanup();
    show(ready(total({ coverage: { visibleMembers: 50, contributing: 47, stale: 1, missing: 2 } })));
    expect(document.querySelector('[data-fleet-coverage]')?.textContent).toBe('47 of 50 devices, 1 stale, 2 with no reading');
  });

  it.each([
    ['sum', '480'],
    ['avg', '10'],
    ['min', '2'],
    ['max', '40'],
    ['count', '48'],
  ])('shows the %s the server computed', (stat, shown) => {
    show(ready(), { stat });
    expect(readout()?.textContent?.replace('L', '')).toBe(shown);
  });

  it('shows "No data", never a zero, when no device contributes', () => {
    const none = total({ sum: null, average: null, min: null, max: null, count: 0, unit: null, coverage: { visibleMembers: 5, contributing: 0, stale: 5, missing: 0 } });
    for (const stat of ['sum', 'avg', 'min', 'max', 'count']) {
      show(ready(none), { stat });
      expect(text()).toContain('No data');
      expect(readout()).toBeNull();
      expect(document.querySelector('[data-fleet-coverage]')?.textContent).toBe('0 of 5 devices, 5 stale');
      cleanup();
    }
  });

  it('says there are no devices to total when the viewer may see none', () => {
    show(ready(total({ sum: null, average: null, min: null, max: null, count: 0, unit: null, coverage: { visibleMembers: 0, contributing: 0, stale: 0, missing: 0 } })));
    expect(text()).toContain('No devices you can see here');
    expect(readout()).toBeNull();
  });

  const strings = fleetStatStrings('en');
  it.each(Object.keys(strings.refusal) as FleetRefusalCode[])('says its own words for %s and shows no figure', (code) => {
    show({ status: 'failed', code, retry: 'never' });
    expect(text()).toContain(strings.refusal[code]);
    expect(readout()).toBeNull();
    expect(document.querySelector(`[data-fleet-state="${code}"]`)).not.toBeNull();
    // A refusal is not a success of any kind.
    expect(document.querySelector('[data-fleet-state="value"]')).toBeNull();
    cleanup();
  });

  it('has a different sentence for every refusal', () => {
    expect(new Set(Object.values(strings.refusal)).size).toBe(Object.keys(strings.refusal).length);
  });

  it('keeps the last total while a refresh that may pass fails, and says so', () => {
    show(ready(total(), { refreshFailed: { code: 'FLEET_BUSY', retry: 'later' } }));
    expect(readout()?.textContent).toBe('480L');
    expect(document.querySelector('[data-fleet-refresh-failed="FLEET_BUSY"]')?.textContent).toBe(strings.keptTotal);
  });

  it('is explained while loading, unsupported, unset and set to the latest reading', () => {
    show({ status: 'loading' });
    expect(text()).toContain('Loading');
    cleanup();
    show({ status: 'unsupported' });
    expect(text()).toContain(strings.unsupportedSource);
    cleanup();
    show(null);
    expect(text()).toContain(strings.incomplete);
    cleanup();
    show(ready(), { stat: 'last' });
    expect(text()).toContain(strings.statNotForFleet);
    expect(readout()).toBeNull();
  });

  it('draws none of the single-device features, whatever their options say', () => {
    show(ready(), { sparkline: true, previousPeriodDelta: true, openBoard: 'b', openBoardSlot: 's', windowSeconds: 600 });
    expect(document.querySelector('[data-stat-trend]')).toBeNull();
    expect(document.querySelector('svg')).toBeNull();
    expect(document.querySelector('[data-device-drill], a, button')).toBeNull();
  });

  it('takes the colour of its threshold band', () => {
    show(ready(), { thresholds: [{ value: 0, level: 'normal' }, { value: 400, level: 'critical', label: 'High' }], showBandLabel: true });
    expect(document.querySelector('[data-threshold-level]')?.getAttribute('data-threshold-level')).toBe('critical');
    expect(text()).toContain('High');
  });

  it('keeps a long number and a narrow card readable', () => {
    show(ready(total({ sum: 123456789012.3456 })), { precision: 2 }, [120, 120]);
    expect(readout()?.textContent).toContain('123456789012.35');
    expect(document.querySelector('[data-fleet-coverage]')).not.toBeNull();
  });

  it('puts the lines beside the figure in the smallest card, and still says what it covers', () => {
    show(ready(total({ coverage: { visibleMembers: 50, contributing: 47, stale: 1, missing: 2 } })), {}, [230, 40]);
    expect(document.querySelector('[data-fleet-layout]')?.getAttribute('data-fleet-layout')).toBe('beside');
    expect(document.querySelector('[data-fleet-coverage]')?.textContent).toBe('Sum · 47 of 50 devices, 1 stale, 2 with no reading');
    expect(readout()?.textContent).toBe('480L');
  });

  it('keeps the refresh notice in a small card, beside the coverage', () => {
    show(ready(total(), { refreshFailed: { code: 'FLEET_BUSY', retry: 'later' } }), {}, [230, 40]);
    expect(document.querySelector('[data-fleet-refresh-failed]')?.textContent).toBe(strings.keptTotal);
    expect(document.querySelector('[data-fleet-coverage]')?.textContent).toContain('48 of 50 devices, 2 stale');
  });

  it.each(['de', 'es', 'zh-CN'])('speaks %s', (lang) => {
    document.documentElement.lang = lang;
    show(ready());
    const s = fleetStatStrings(lang);
    expect(document.querySelector('[data-fleet-coverage]')?.textContent).toBe(s.coverage(48, 50, 2, 0));
    expect(s.coverage(48, 50, 2, 0)).not.toBe(fleetStatStrings('en').coverage(48, 50, 2, 0));
  });
});
