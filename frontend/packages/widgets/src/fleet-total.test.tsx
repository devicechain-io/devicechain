// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The fleet total as a component: what it prints for the state it is given. The feed that produces
// the state is covered in fleet-total-feed.test.tsx.

import type { FleetLatest, FleetRefusalCode, WidgetInstance } from '@devicechain/dashboards';
import { cleanup, render } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';

import type { FleetCardState } from './fleet-total-model';
import { fleetTotalStrings } from './fleet-total-strings';
import { FleetTotal } from './widgets/fleet-total';

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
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
    type: 'fleet-total',
    layout: { base: { mode: 'grid', col: 0, row: 0, cols: 3, rows: 3 } },
    datasource: { kind: 'fleet', target: { kind: 'group', token: 'tanks' }, measurements: ['fuel'] },
    options: { stat: 'sum', ...options },
  }) as unknown as WidgetInstance;

function show(state: FleetCardState | null, options: Record<string, unknown> = {}, size: [number, number] = [320, 220]) {
  vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2026-12-19T10:02:00Z'));
  sizedAt(...size);
  return render(<FleetTotal widget={widget(options)} state={state} />);
}
const text = () => document.body.textContent ?? '';
const readout = () => document.querySelector('[data-level-readout]');
const q = (selector: string) => document.querySelector(selector);

const none = total({ sum: null, average: null, min: null, max: null, count: 0, unit: null, coverage: { visibleMembers: 5, contributing: 0, stale: 5, missing: 0 } });
const strings = fleetTotalStrings('en');

describe('a fleet total', () => {
  it('counts one stale device in the singular in Spanish', () => {
    const es = fleetTotalStrings('es');
    expect(es.coverage(1, 3, 1, 1)).toBe('1 de 3 dispositivos, 1 desactualizado, 1 sin lectura');
    expect(es.coverage(1, 3, 2, 0)).toBe('1 de 3 dispositivos, 2 desactualizados');
  });

  it('displays a code from the server without changing the total', () => {
    show(ready(total({ unit: 'Cel' })));
    expect(readout()?.textContent).toBe('480°C');
  });

  it('shows the total in the server\'s unit and says how many devices stand behind it, once', () => {
    show(ready(total({ coverage: { visibleMembers: 48, contributing: 48, stale: 0, missing: 0 } })));
    expect(readout()?.textContent).toBe('480L');
    expect(q('[data-fleet-coverage]')?.textContent).toBe('48 devices');
    // Said once: not again in the caption.
    expect(text().match(/48 devices/g)).toHaveLength(1);
    expect(q('[data-fleet-caption]')?.textContent).toBe('Sum');
  });

  it('says how many devices it covers, once, whenever that is not all of them', () => {
    show(ready());
    expect(q('[data-fleet-coverage]')?.textContent).toBe('48 of 50 devices, 2 stale');
    expect(q('[data-fleet-coverage]')?.getAttribute('data-fleet-coverage')).toBe('partial');
    expect(text().match(/devices/g)).toHaveLength(1);
    cleanup();
    show(ready(total({ coverage: { visibleMembers: 50, contributing: 47, stale: 1, missing: 2 } })));
    expect(q('[data-fleet-coverage]')?.textContent).toBe('47 of 50 devices, 1 stale, 2 with no reading');
  });

  it.each([
    ['sum', '480'],
    ['avg', '10'],
    ['min', '2'],
    ['max', '40'],
  ])('shows the %s the server computed, in the server\'s unit', (stat, shown) => {
    show(ready(), { stat });
    expect(readout()?.textContent).toBe(`${shown}L`);
  });

  it('shows a count without a unit: devices are not litres', () => {
    show(ready(), { stat: 'count', precision: 2 });
    expect(readout()?.textContent).toBe('48');
  });

  it('never relabels the server\'s unit with one of its own', () => {
    show(ready(), { unit: 'kg' });
    expect(readout()?.textContent).toBe('480L');
    expect(text()).not.toContain('kg');
  });

  it('shows a unitless total as a bare figure, not with a guess', () => {
    show(ready(total({ unit: null })));
    expect(readout()?.textContent).toBe('480');
  });

  it('shows "No data", never a zero, when no device contributes, with what it looked at and how old', () => {
    for (const stat of ['sum', 'avg', 'min', 'max', 'count']) {
      show(ready(none), { stat });
      expect(text()).toContain('No data');
      expect(readout()).toBeNull();
      expect(q('[data-fleet-coverage]')?.textContent).toBe('0 of 5 devices, 5 stale');
      expect(q('[data-fleet-age] time')?.textContent).toBeTruthy();
      cleanup();
    }
  });

  it('keeps the failed-refresh notice in the no-data state', () => {
    show(ready(none, { refreshFailed: { code: 'FLEET_BUSY', retry: 'later' } }));
    expect(q('[data-fleet-refresh-failed="FLEET_BUSY"]')?.textContent).toBe(strings.refusal.FLEET_BUSY);
    expect(q('[data-fleet-age] time')?.textContent).toBe('Calculated 2 min. ago');
    expect(q('[data-fleet-age]')).not.toBeNull();
  });

  it('says there are no devices to total when the viewer may see none', () => {
    show(ready(total({ sum: null, average: null, min: null, max: null, count: 0, unit: null, coverage: { visibleMembers: 0, contributing: 0, stale: 0, missing: 0 } })));
    expect(text()).toContain('No devices you can see here');
    expect(readout()).toBeNull();
  });

  it.each(Object.keys(strings.refusal) as FleetRefusalCode[])('says its own words for %s and shows no figure', (code) => {
    show({ status: 'failed', code, retry: 'never' });
    expect(text()).toContain(strings.refusal[code]);
    expect(readout()).toBeNull();
    expect(q(`[data-fleet-state="${code}"]`)).not.toBeNull();
    // A refusal is not a success of any kind.
    expect(q('[data-fleet-state="value"]')).toBeNull();
    cleanup();
  });

  it('has a different sentence for every refusal', () => {
    expect(new Set(Object.values(strings.refusal)).size).toBe(Object.keys(strings.refusal).length);
  });

  it('keeps the last total, its age and a notice while a refresh that may pass fails', () => {
    show(ready(total(), { refreshFailed: { code: 'FLEET_BUSY', retry: 'later' } }));
    expect(readout()?.textContent).toBe('480L');
    expect(q('[data-fleet-refresh-failed="FLEET_BUSY"]')?.textContent).toBe(strings.refusal.FLEET_BUSY);
    expect(q('[data-fleet-age] time')?.textContent).toBeTruthy();
  });

  it('shows how old the reading is on a card too small for the frame\'s own footer', () => {
    show(ready(), {}, [150, 90]);
    expect(q('[data-fleet-age] time')?.textContent).toBeTruthy();
    expect(q('[data-fleet-coverage]')).not.toBeNull();
  });

  it('is explained while loading, unsupported, unset and set to a statistic a fleet has none of', () => {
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
    expect(q('[data-stat-trend]')).toBeNull();
    expect(q('svg')).toBeNull();
    expect(q('[data-device-drill], a, button')).toBeNull();
  });

  it('takes the colour of its threshold band, and centres the band label with the rest', () => {
    show(ready(), { thresholds: [{ value: 0, level: 'normal' }, { value: 400, level: 'critical', label: 'High' }], showBandLabel: true });
    expect(q('[data-threshold-level]')?.getAttribute('data-threshold-level')).toBe('critical');
    const label = q('[data-band-label]') as HTMLElement;
    expect(label.textContent).toBe('High');
    expect((label.parentElement as HTMLElement).style.textAlign).toBe('center');
  });

  it('groups the digits of a long number the way the viewer reads them', () => {
    show(ready(total({ sum: 123456789012.3456 })), { precision: 2 }, [320, 220]);
    expect(readout()?.textContent).toBe('123,456,789,012.35L');
    cleanup();
    document.documentElement.lang = 'de';
    show(ready(total({ sum: 123456789012.3456 })), { precision: 2 }, [320, 220]);
    expect(readout()?.textContent).toBe('123.456.789.012,35L');
    cleanup();
    show(ready(total({ sum: 1234567 })), {}, [320, 220]);
    expect(readout()?.textContent).toBe('1.234.567L');
  });

  describe('what it says about its coverage', () => {
    const lines = () => Array.from(document.querySelectorAll<HTMLElement>('[data-fleet-caption], [data-fleet-coverage], [data-fleet-age], [data-fleet-refresh-failed]'));

    it('wraps, and is never cut to an ellipsis or held to one line', () => {
      show(ready(total({ coverage: { visibleMembers: 50, contributing: 47, stale: 1, missing: 2 } }), { refreshFailed: { code: 'FLEET_BUSY', retry: 'later' } }), {}, [260, 300]);
      expect(lines().length).toBe(4);
      for (const el of lines()) {
        expect(el.style.whiteSpace, el.outerHTML).not.toBe('nowrap');
        expect(el.style.textOverflow, el.outerHTML).toBe('');
        expect(el.style.overflowWrap, el.outerHTML).toBe('anywhere');
        expect(el.style.overflow, el.outerHTML).not.toBe('hidden');
      }
    });

    const partialFailed = ready(total({ coverage: { visibleMembers: 50, contributing: 47, stale: 1, missing: 2 } }), { refreshFailed: { code: 'FLEET_BUSY', retry: 'later' } });

    it('gives up the caption in a short card and keeps each status line', () => {
      show(partialFailed, {}, [320, 100]);
      expect(q('[data-fleet-caption]')).toBeNull();
      expect(q('[data-fleet-coverage]')?.textContent).toBe('47 of 50 devices, 1 stale, 2 with no reading');
      expect(q('[data-fleet-age] time')?.textContent).toBe('Calculated 2 min. ago');
      expect(q('[data-fleet-refresh-failed]')?.textContent).toBe(strings.refusal.FLEET_BUSY);
      expect(readout()?.textContent).toBe('480L');
    });

    it('keeps every line, whole, on the smallest card, and in German, whose sentences are longer', () => {
      document.documentElement.lang = 'de';
      show(partialFailed, {}, [150, 150]);
      expect(q('[data-fleet-coverage]')?.textContent).toContain('47 von 50 Geräten, 1 veraltet, 2 ohne Messwert');
      expect(q('[data-fleet-age] time')?.textContent).toBe('Vor 2 Min. berechnet');
      expect(q('[data-fleet-refresh-failed]')?.textContent).toBe(fleetTotalStrings('de').refusal.FLEET_BUSY);
      expect(readout()?.textContent).toBe('480L');
    });
  });

  it.each([['de', 'Vor 2 Min. berechnet'], ['es', 'Calculado hace 2 min'], ['zh-CN', '2分钟前计算']])('speaks %s', (lang, age) => {
    document.documentElement.lang = lang;
    show(ready());
    const s = fleetTotalStrings(lang);
    expect(q('[data-fleet-age] time')?.textContent).toBe(age);
    expect(q('[data-fleet-coverage]')?.textContent).toBe(s.coverage(48, 50, 2, 0));
    expect(s.coverage(48, 50, 2, 0)).not.toBe(strings.coverage(48, 50, 2, 0));
  });
});
