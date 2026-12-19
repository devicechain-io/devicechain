// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { BoardRefresh, parseDashboardDefinition, SyntheticDataSource, type AlarmRow, type AlarmStreamSink, type AlarmSubscription, type HubConnectionState } from '@devicechain/dashboards';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import BroadcastPlayer from '@devicechain/host-widgets/broadcast';

vi.mock('@devicechain/widgets', async (original) => ({
  ...(await original<typeof import('@devicechain/widgets')>()),
  DashboardRenderer: ({ definition }: { definition: ReturnType<typeof parseDashboardDefinition> }) =>
    <div>{definition.widgets.map((widget) => <span key={widget.id}>{widget.id}</span>)}</div>,
}));

class TestFeed extends SyntheticDataSource {
  readonly boardRefresh = new BoardRefresh();
  readonly freshness = this.boardRefresh.watch();
  connectionState: HubConnectionState = 'live';
  listeners = new Set<() => void>();
  sink: AlarmStreamSink | undefined;
  disposals = 0;

  onConnectionState(listener: () => void) {
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  }

  connection(value: HubConnectionState) {
    this.connectionState = value;
    this.listeners.forEach((listener) => listener());
  }

  override subscribeAlarms(sub: AlarmSubscription, sink: AlarmStreamSink) {
    expect(sub.datasource).toMatchObject({ kind: 'device', deviceToken: 'loop-a' });
    this.sink = sink;
    sink.next({ alarms: [], total: 0 });
    return () => { this.disposals++; this.sink = undefined; };
  }
}

const board = parseDashboardDefinition({
  schemaVersion: 3, title: 'Plant',
  widgets: [
    { id: 'overview', type: 'latest-card', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 2, rows: 2 } }, options: {} },
    { id: 'pressure', type: 'latest-card', layout: { base: { mode: 'grid', col: 2, row: 0, cols: 2, rows: 2 } },
      datasource: { kind: 'device', deviceToken: 'loop-a', measurements: ['pressure'] }, options: {} },
  ],
  broadcast: {
    scenes: [{ title: 'Overview', durationSeconds: 10, transition: 'push' },
      { title: 'Plant pressure', durationSeconds: 5, transition: 'pan', widgetIds: ['pressure'] }],
    alarm: { minimumSeverity: 'MAJOR', holdSeconds: 4 },
  },
});

function mount(feed: TestFeed) {
  return render(<BroadcastPlayer show={board.broadcast!} label={(key, values) => values ? `${key} ${values.count}` : key}
    renderer={{ definition: board, hub: feed }} locale="en" />);
}

function row(patch: Partial<AlarmRow> = {}): AlarmRow {
  return {
    token: 'pressure-alarm', originatorType: 'device', originatorToken: 'loop-a', alarmKey: 'High pressure',
    metricKey: 'pressure', state: 'ACTIVE', severity: 'CRITICAL', raisedTime: new Date().toISOString(), lastValue: 0,
    acknowledged: false, clearedTime: null, acknowledgedTime: null, acknowledgedBy: null, ...patch,
  };
}

describe('broadcast presentation', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-06-09T00:00:00Z'));
    vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener() {}, removeEventListener() {} }));
  });
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('preloads the next scene inert, honors reduced motion and handles presenter keys', () => {
    const { container, unmount } = mount(new TestFeed());
    expect(container.querySelector('.broadcast')?.getAttribute('data-effects')).toBe('calm');
    const preload = container.querySelector('.broadcast-frame[aria-hidden="true"]')!;
    expect(preload.hasAttribute('inert')).toBe(true);
    expect(within(preload as HTMLElement).getByText('pressure')).toBeTruthy();
    fireEvent.keyDown(window, { key: 'ArrowRight' });
    expect(screen.getByRole('heading', { name: 'Plant pressure' })).toBeTruthy();
    fireEvent.keyDown(window, { key: 'p' });
    act(() => { vi.advanceTimersByTime(9000); });
    expect(screen.getByRole('heading', { name: 'Plant pressure' })).toBeTruthy();
    expect(screen.getByText('paused')).toBeTruthy();
    fireEvent.keyDown(window, { key: 'ArrowLeft' });
    expect(screen.getByRole('heading', { name: 'Overview' })).toBeTruthy();
    unmount();
    expect(vi.getTimerCount()).toBe(0);
  });

  describe('on-screen controls', () => {
    const controls = (container: HTMLElement) => container.querySelector('.broadcast-controls') as HTMLElement;
    const idle = (container: HTMLElement) => controls(container).hasAttribute('data-idle');

    it('fade after a few quiet seconds and return on pointer or keyboard activity', () => {
      const { container } = mount(new TestFeed());
      expect(idle(container)).toBe(false);
      act(() => { vi.advanceTimersByTime(3900); });
      expect(idle(container)).toBe(false);
      act(() => { vi.advanceTimersByTime(200); });
      expect(idle(container)).toBe(true);
      fireEvent.pointerMove(window);
      expect(idle(container)).toBe(false);
      act(() => { vi.advanceTimersByTime(4100); });
      expect(idle(container)).toBe(true);
      fireEvent.keyDown(window, { key: 'x' });
      expect(idle(container)).toBe(false);
      // Activity restarts the countdown rather than only clearing it.
      act(() => { vi.advanceTimersByTime(3000); });
      fireEvent.pointerMove(window);
      act(() => { vi.advanceTimersByTime(3000); });
      expect(idle(container)).toBe(false);
    });

    it('stay in the tab order while faded, come back on focus and never fade under focus', () => {
      const { container } = mount(new TestFeed());
      act(() => { vi.advanceTimersByTime(5000); });
      expect(idle(container)).toBe(true);
      const buttons = Array.from(container.querySelectorAll<HTMLButtonElement>('.broadcast-controls button'));
      expect(buttons).toHaveLength(3);
      expect(buttons.every((button) => !button.disabled && button.tabIndex === 0 && !button.hidden)).toBe(true);
      act(() => { buttons[1].focus(); });
      expect(idle(container)).toBe(false);
      act(() => { vi.advanceTimersByTime(30_000); });
      expect(idle(container)).toBe(false);
      act(() => { buttons[1].blur(); });
      act(() => { vi.advanceTimersByTime(4100); });
      expect(idle(container)).toBe(true);
    });

    it('keep the paused notice outside the fading controls and clean up their timer', () => {
      const { container, unmount } = mount(new TestFeed());
      fireEvent.keyDown(window, { key: 'p' });
      act(() => { vi.advanceTimersByTime(5000); });
      expect(idle(container)).toBe(true);
      const notice = screen.getByText('paused');
      expect(notice.closest('button')).toBeNull();
      unmount();
      expect(vi.getTimerCount()).toBe(0);
    });
  });

  it('cuts immediately to the focused scene, displays exact zero or unknown and removes clears', () => {
    const feed = new TestFeed();
    const { container } = mount(feed);
    const alarm = row();
    act(() => feed.sink?.next({ alarms: [alarm], total: 1 }));
    const cut = screen.getByRole('alert');
    expect(within(cut).getByRole('heading', { name: 'High pressure' })).toBeTruthy();
    expect(within(cut).getByText('0')).toBeTruthy();
    expect(container.querySelector('.broadcast-frame[data-on-air]')?.textContent).toBe('pressure');
    act(() => feed.sink?.next({ alarms: [{ ...alarm, lastValue: null }], total: 1 }));
    expect(within(screen.getByRole('alert')).getByText('unknown')).toBeTruthy();
    act(() => feed.sink?.next({ alarms: [{ ...alarm, state: 'CLEARED' }], total: 1 }));
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.getByRole('heading', { name: 'Overview' })).toBeTruthy();
  });

  it('drops to lighter effects after sustained slow frames', () => {
    let nextFrame: FrameRequestCallback | undefined;
    vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => { nextFrame = callback; return 1; });
    vi.stubGlobal('cancelAnimationFrame', () => { nextFrame = undefined; });
    const { container } = mount(new TestFeed());
    expect(container.querySelector('.broadcast')?.getAttribute('data-effects')).toBe('full');
    const start = performance.now();
    for (let tick = 1; tick <= 36; tick++) act(() => nextFrame?.(start + tick * 40));
    expect(container.querySelector('.broadcast')?.getAttribute('data-effects')).toBe('lite');
    expect(screen.getByRole('heading', { name: 'Overview' })).toBeTruthy();
  });

  it('shows feed trouble immediately and reconciles again on reconnect', () => {
    const feed = new TestFeed();
    const { unmount } = mount(feed);
    act(() => feed.freshness.settle('failed'));
    expect(screen.getByRole('alert').textContent).toBe('stale');
    act(() => feed.freshness.settle('ready'));
    const alarm = row();
    act(() => feed.sink?.next({ alarms: [alarm], total: 1 }));
    act(() => feed.connection('offline'));
    expect(screen.getByRole('alert').textContent).toBe('offline');
    expect(screen.getByRole('heading', { name: 'Overview' })).toBeTruthy();
    expect(feed.disposals).toBe(0);
    act(() => feed.connection('live'));
    act(() => feed.sink?.next({ alarms: [alarm], total: 1 }));
    expect(screen.queryByRole('alert')).toBeNull();
    unmount();
    expect(feed.disposals).toBe(1);
  });
});

describe('a whole-board scene on a wall display', () => {
  const sizes = vi.fn<(element: HTMLElement) => { height?: number }>();
  beforeEach(() => {
    vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} unobserve() {} });
    vi.stubGlobal('requestAnimationFrame', () => 0);
    vi.stubGlobal('cancelAnimationFrame', () => {});
    const native = window.getComputedStyle.bind(window);
    vi.spyOn(window, 'getComputedStyle').mockImplementation((element: Element, pseudo?: string | null) => {
      const style = native(element, pseudo);
      return element.classList.contains('broadcast-frame')
        ? new Proxy(style, { get: (target, key) => key === 'paddingTop' || key === 'paddingBottom' ? '30px' : Reflect.get(target, key) })
        : style;
    });
    vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockImplementation(function (this: HTMLElement) { return sizes(this).height ?? 0; });
    vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockImplementation(function (this: HTMLElement) { return sizes(this).height ?? 0; });
  });
  afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.unstubAllGlobals(); });

  function fitted(width: number, stage: number, boardHeight: number, board = parseWhole()) {
    vi.stubGlobal('innerWidth', width);
    sizes.mockImplementation((element) => element.classList.contains('broadcast-frame') ? { height: stage }
      : element.classList.contains('broadcast-board') ? { height: boardHeight } : {});
    const { container } = render(<BroadcastPlayer show={board.broadcast!} label={(key) => key}
      renderer={{ definition: board, hub: new TestFeed() }} locale="en" />);
    const frame = container.querySelector<HTMLElement>('.broadcast-frame:not([data-focus])')!;
    return frame.querySelector<HTMLElement>('.broadcast-board')!;
  }
  const parseWhole = () => parseDashboardDefinition({
    schemaVersion: 3, title: 'Plant',
    widgets: [{ id: 'a', type: 'latest-card', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 2, rows: 2 } }, options: {} }],
    broadcast: { scenes: [{ title: 'Everything', durationSeconds: 10, transition: 'push' }] },
  });
  const scaleOf = (el: HTMLElement) => Number(/scale\(([\d.]+)\)/.exec(el.style.transform)?.[1] ?? 1);

  it.each([
    [1440, 900, 640, 1000],
    [1920, 1080, 800, 1000],
  ])('ends a taller board inside the stage at %i x %i', (width, _height, stage, boardHeight) => {
    const element = fitted(width, stage, boardHeight);
    const scale = scaleOf(element);
    expect(scale).toBeLessThan(1);
    expect(scale).toBeGreaterThanOrEqual(0.5);
    const offset = Number(/translateY\(([\d.]+)px\)/.exec(element.style.transform)?.[1] ?? 0);
    expect(offset + boardHeight * scale).toBeLessThanOrEqual(stage - 60 + 0.5);
  });

  it('leaves a board that already fits, a phone, and an enormous board to the plain layout', () => {
    expect(fitted(1440, 900, 400).style.transform).toBe('');
    cleanup();
    expect(fitted(390, 400, 1000).style.transform).toBe('');
    cleanup();
    expect(scaleOf(fitted(1440, 640, 4000))).toBe(0.5);
  });
});
