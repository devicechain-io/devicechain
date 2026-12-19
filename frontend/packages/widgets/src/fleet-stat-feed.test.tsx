// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The feed of a fleet stat card: when it asks, what it keeps while a refresh fails, and when it
// stops asking. The hub's own shaping (one question once, one at a time, FLEET_BUSY waited out) is
// covered in dashboards/fleet-latest.test.ts; here the hub is a stand-in that answers as told.

import { FLEET_REFRESH_MS, type DashboardHub, type FleetLatest, type FleetLatestOutcome, type WidgetInstance } from '@devicechain/dashboards';
import { act, cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';

import { ConnectedWidget } from './connected-widget';
import { fleetStatStrings } from './fleet-stat-strings';
import { loadAggregateWidgets } from './widgets/aggregate-lazy';

const total = (sum: number, over: Partial<FleetLatest> = {}): FleetLatest => ({
  sum,
  average: sum / 48,
  min: 1,
  max: 9,
  count: 48,
  unit: 'L',
  asOf: '2026-12-19T10:00:00Z',
  coverage: { visibleMembers: 50, contributing: 48, stale: 2, missing: 0 },
  ...over,
});
const ok = (sum: number): FleetLatestOutcome => ({ ok: true, value: total(sum) });
const no = (code: FleetLatestOutcome extends infer O ? (O extends { ok: false; code: infer C } ? C : never) : never, retry: 'later' | 'never'): FleetLatestOutcome => ({ ok: false, code, retry });

const widget = (token = 'tanks', options: Record<string, unknown> = {}): WidgetInstance =>
  ({
    id: 'w',
    type: 'stat-card',
    layout: { base: { mode: 'grid', col: 0, row: 0, cols: 3, rows: 3 } },
    datasource: { kind: 'fleet', target: { kind: 'group', token }, measurements: ['fuel'] },
    options: { stat: 'sum', ...options },
  }) as unknown as WidgetInstance;

function hub(answers: FleetLatestOutcome[], withFleet = true) {
  const queue = [...answers];
  const fleetLatest = vi.fn(async () => queue.length > 1 ? queue.shift()! : queue[0]!);
  const streams = { subscribeWidget: vi.fn(() => () => {}), bucketMeasurements: vi.fn(async () => []) };
  return { fleetLatest, streams, hub: { ...streams, ...(withFleet ? { fleetLatest } : {}), isDatasourceAvailable: async () => true } as unknown as DashboardHub };
}

beforeAll(async () => {
  document.documentElement.lang = 'en';
  await loadAggregateWidgets();
  await import('./fleet-stat-feed');
}, 30_000);
beforeEach(() => vi.stubGlobal('ResizeObserver', class { constructor(private cb: (e: unknown[]) => void) {} observe() { this.cb([{ contentRect: { width: 320, height: 220 } }]); } disconnect() {} }));
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const settle = () => act(async () => void (await Promise.resolve()));
const readout = () => document.querySelector('[data-level-readout]')?.textContent;
const strings = fleetStatStrings('en');

// Mount with the refresh clock under the test's control (the lazy chunks arrive on their own).
async function mount(w: WidgetInstance, h: DashboardHub) {
  // Only the feed's own clock is faked, from before it first sets its timer.
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  const view = render(<ConnectedWidget widget={w} hub={h} />);
  await vi.waitFor(() => expect(document.querySelector('[data-fleet-state]')).not.toBeNull(), { timeout: 20_000 });
  return view;
}

describe('the feed of a fleet stat card', () => {
  it('reads once, shows the total, and reads again every refresh interval', async () => {
    const f = hub([ok(480), ok(500)]);
    await mount(widget(), f.hub);
    await vi.waitFor(() => expect(readout()).toBe('480L'));
    expect(f.fleetLatest).toHaveBeenCalledTimes(1);
    expect(f.fleetLatest).toHaveBeenCalledWith({ target: { kind: 'group', token: 'tanks' }, name: 'fuel', maxAgeSeconds: 3600 });
    // (the wait above moved the faked clock a little; the margins are a second either way)
    await act(async () => void (await vi.advanceTimersByTimeAsync(FLEET_REFRESH_MS - 1_000)));
    expect(f.fleetLatest).toHaveBeenCalledTimes(1);
    await act(async () => void (await vi.advanceTimersByTimeAsync(2_000)));
    expect(f.fleetLatest).toHaveBeenCalledTimes(2);
    expect(readout()).toBe('500L');
    // A fleet is never streamed or read as one device's buckets.
    expect(f.streams.subscribeWidget).not.toHaveBeenCalled();
    expect(f.streams.bucketMeasurements).not.toHaveBeenCalled();
  }, 40_000);

  it('asks with the card’s own maximum age', async () => {
    const f = hub([ok(1)]);
    await mount(widget('tanks', { fleetMaxAgeSeconds: 120 }), f.hub);
    await vi.waitFor(() => expect(f.fleetLatest).toHaveBeenCalledWith(expect.objectContaining({ maxAgeSeconds: 120 })));
  }, 40_000);

  it('keeps the last total, says it could not be refreshed, and recovers', async () => {
    const f = hub([ok(480), no('FLEET_BUSY', 'later'), ok(510)]);
    await mount(widget(), f.hub);
    await vi.waitFor(() => expect(readout()).toBe('480L'));
    await act(async () => void (await vi.advanceTimersByTimeAsync(FLEET_REFRESH_MS + 1)));
    expect(readout()).toBe('480L');
    expect(document.querySelector('[data-fleet-refresh-failed="FLEET_BUSY"]')?.textContent).toBe(strings.keptTotal);
    await act(async () => void (await vi.advanceTimersByTimeAsync(FLEET_REFRESH_MS)));
    expect(readout()).toBe('510L');
    expect(document.querySelector('[data-fleet-refresh-failed]')).toBeNull();
  }, 40_000);

  it('takes the total down, and stops asking, on a refusal that cannot change', async () => {
    const f = hub([ok(480), no('FLEET_MIXED_UNITS', 'never')]);
    await mount(widget(), f.hub);
    await vi.waitFor(() => expect(readout()).toBe('480L'));
    await act(async () => void (await vi.advanceTimersByTimeAsync(FLEET_REFRESH_MS + 1)));
    expect(readout()).toBeUndefined();
    expect(document.body.textContent).toContain(strings.refusal.FLEET_MIXED_UNITS);
    await act(async () => void (await vi.advanceTimersByTimeAsync(10 * FLEET_REFRESH_MS)));
    expect(f.fleetLatest).toHaveBeenCalledTimes(2);
  }, 40_000);

  it('shows no figure when the first read is refused, and keeps asking only if it may pass', async () => {
    const f = hub([no('FLEET_READ_UNAVAILABLE', 'later'), ok(3)]);
    await mount(widget(), f.hub);
    await vi.waitFor(() => expect(document.body.textContent).toContain(strings.refusal.FLEET_READ_UNAVAILABLE));
    expect(readout()).toBeUndefined();
    await act(async () => void (await vi.advanceTimersByTimeAsync(FLEET_REFRESH_MS + 1)));
    expect(readout()).toBe('3L');
  }, 40_000);

  it('does not show one target’s total under another', async () => {
    let release: (o: FleetLatestOutcome) => void = () => {};
    const f = hub([ok(480)]);
    f.fleetLatest.mockImplementationOnce(async () => ok(480)).mockImplementationOnce(() => new Promise<FleetLatestOutcome>((resolve) => (release = resolve)));
    const view = await mount(widget('tanks'), f.hub);
    await vi.waitFor(() => expect(readout()).toBe('480L'));
    view.rerender(<ConnectedWidget widget={widget('pumps')} hub={f.hub} />);
    await settle();
    expect(readout()).toBeUndefined();
    expect(screen.queryByText(/480/)).toBeNull();
    await act(async () => release(ok(7)));
    await vi.waitFor(() => expect(readout()).toBe('7L'));
  }, 40_000);

  it('says so, and reads nothing, when the data source cannot total a fleet', async () => {
    const f = hub([ok(1)], false);
    await mount(widget(), f.hub);
    await vi.waitFor(() => expect(document.body.textContent).toContain(strings.unsupportedSource));
    expect(readout()).toBeUndefined();
    expect(f.streams.subscribeWidget).not.toHaveBeenCalled();
  }, 40_000);

  it('asks nothing until the card has a target and a measurement', async () => {
    const f = hub([ok(1)]);
    await mount({ ...widget(''), } as WidgetInstance, f.hub);
    await vi.waitFor(() => expect(document.body.textContent).toContain(strings.incomplete));
    expect(f.fleetLatest).not.toHaveBeenCalled();
  }, 40_000);
});
