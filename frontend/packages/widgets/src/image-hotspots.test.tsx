// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { DatasourceSelector, MeasurementSample, ResolvedWidgetInstance, TimeRangeState, WidgetDataSource, WidgetStreamSink } from '@devicechain/dashboards';
import { css, SEVERITY_TOKENS, WidgetTimeRangeProvider } from '@devicechain/widget-sdk';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { ConnectedWidget } from './connected-widget';
import { DashboardRenderer } from './dashboard-renderer';
import { defaultWidgetRegistry } from './default-registry';
import { preloadWidgets } from './preload';
import { ImageHotspotActionsProvider } from './widgets/image-hotspots';

const layout = { base: { mode: 'grid' as const, col: 0, row: 0, cols: 4, rows: 2 } };
const hotspot = { x: 0.4, y: 0.75, label: 'Air handler', deviceToken: 'hvac-1', measurement: 'temp', warningAt: 30 };
const boardHotspot = {
  x: 0.6, y: 0.2, label: 'Extract fan', deviceToken: 'fan-2', measurement: 'state', warningState: 'Fault',
  action: 'board', boardToken: 'ventilation',
};
const widget = (options: Record<string, unknown>): ResolvedWidgetInstance => ({
  id: 'plan', type: 'image', layout, options: { url: 'https://example.test/plan.jpg', alt: 'Office plan', ...options },
});

function source() {
  const streams: { selector: DatasourceSelector; sink: WidgetStreamSink; stop: ReturnType<typeof vi.fn> }[] = [];
  const hub: WidgetDataSource = {
    subscribeWidget: (selector, sink) => {
      const stop = vi.fn();
      streams.push({ selector, sink, stop });
      return stop;
    },
    subscribeAlarms: vi.fn(),
    subscribeCommands: vi.fn(),
    subscribeLocations: vi.fn(),
    isDatasourceAvailable: vi.fn(),
  };
  return { hub, streams };
}

const observers = new Map<Element, ResizeObserverCallback>();
beforeEach(() => {
  vi.stubGlobal('ResizeObserver', class {
    private node?: Element;
    constructor(private readonly callback: ResizeObserverCallback) {}
    observe(node: Element) {
      this.node = node;
      observers.set(node, this.callback);
    }
    disconnect() {
      if (this.node) observers.delete(this.node);
    }
  });
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  observers.clear();
});

function resize(img: HTMLElement, width: number, height: number) {
  const callback = observers.get(img.parentElement!)!;
  act(() => callback([{ contentRect: { width, height } } as ResizeObserverEntry], {} as ResizeObserver));
}

function load(width = 360, height = 300) {
  const img = screen.getByAltText('Office plan');
  Object.defineProperties(img, { naturalWidth: { value: 800 }, naturalHeight: { value: 400 } });
  fireEvent.load(img);
  resize(img, width, height);
  return img;
}

function send(sink: WidgetStreamSink, sample: Partial<MeasurementSample>) {
  act(() => sink.next({
    id: String(sample.value ?? sample.textValue), eventType: 1, occurredTime: null, classifier: null,
    deviceToken: 'hvac-1', name: 'temp', value: null, ...sample,
  }));
}

describe('floor-plan hotspots', () => {
  it('routes floor-plan actions through the renderer only when the host supports them', async () => {
    const select = vi.fn();
    const openBoard = vi.fn();
    const host = vi.fn();
    const timeRange = { spanSeconds: 900, paused: true, pausedAt: 3000 };
    const room = { relationship: 'contains', targetType: 'area', targetToken: 'room-a' };
    const plan = widget({
      selectionTarget: 'machine', openBoardSlot: 'device',
      hotspots: [
        { ...hotspot, action: 'device' }, boardHotspot,
        { x: 0.2, y: 0.4, label: 'Room A', action: 'anchor', ...room },
        { x: 0.7, y: 0.4, label: 'Room board', action: 'board', boardToken: 'room-a' },
      ],
    });
    const definition = {
      schemaVersion: 2 as const, title: 'Floor plan',
      canvas: { grid: { columns: 4, minCellSize: 56, gutter: 0, padding: 0 }, sizing: 'fill' as const, breakpoints: { base: 0 } },
      slots: { machine: { type: 'device' as const }, room: { type: 'anchor' as const } },
      widgets: [plan],
    };
    await preloadWidgets(defaultWidgetRegistry(), ['image']);
    const props = { definition, hub: source().hub, seedHistory: false, timeRange };
    const { rerender } = render(<DashboardRenderer {...props} />);
    load();
    expect(screen.queryByRole('button')).toBeNull();
    rerender(<DashboardRenderer {...props} select={select} openBoard={openBoard} />);
    const device = screen.getByRole('button', { name: /^Air handler/ });
    device.focus();
    expect(document.activeElement).toBe(device);
    fireEvent.click(device);
    expect(select).toHaveBeenCalledWith({ slot: 'machine', binding: { kind: 'device', deviceToken: 'hvac-1' } });
    expect(screen.getByRole('img', { name: /^Room A/ })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: /^Extract fan/ }));
    expect(openBoard).toHaveBeenCalledWith({ boardToken: 'ventilation', slot: 'device', deviceToken: 'fan-2' }, timeRange);
    fireEvent.click(screen.getByRole('button', { name: /^Room board/ }));
    expect(openBoard).toHaveBeenCalledWith({ boardToken: 'room-a', slot: '', deviceToken: '' }, timeRange);

    const roomPlan = { ...plan, options: { ...plan.options, selectionTarget: 'room' } };
    const roomBoard = { ...definition, widgets: [roomPlan] };
    rerender(<DashboardRenderer {...props} definition={roomBoard} select={select} />);
    expect(screen.getByRole('img', { name: /^Air handler/ })).toBeTruthy();
    expect(screen.getByRole('img', { name: /^Extract fan/ })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: /^Room A/ }));
    expect(select).toHaveBeenLastCalledWith({ slot: 'room', binding: { kind: 'anchor', anchor: room } });

    rerender(<ImageHotspotActionsProvider value={host}>
      <DashboardRenderer {...props} select={select} openBoard={openBoard} />
    </ImageHotspotActionsProvider>);
    load();
    fireEvent.click(screen.getByRole('button', { name: /^Air handler/ }));
    expect(host).toHaveBeenCalledExactlyOnceWith({ kind: 'device', deviceToken: 'hvac-1' });
    expect(select).toHaveBeenCalledTimes(2);
    expect(openBoard).toHaveBeenCalledTimes(2);
    rerender(<ImageHotspotActionsProvider value={undefined}>
      <DashboardRenderer {...props} select={select} openBoard={openBoard} />
    </ImageHotspotActionsProvider>);
    expect(screen.queryByRole('button')).toBeNull();
  });

  it('shows opted-in labels with units and names the active threshold band', () => {
    const { hub, streams } = source();
    const hotspots = [
      { ...hotspot, labelMode: 'both', unit: '°C' },
      { ...boardHotspot, labelMode: 'value' },
      { x: 0.83, y: 0.78, label: 'Spare room', labelMode: 'name' },
      { ...hotspot, x: 0.25, y: 0.95, label: 'Legacy', measurement: 'legacy' },
    ];
    const thresholds = [
      { measurement: 'temp', value: 40, level: 'critical', label: 'Overheat' },
      { measurement: 'temp', value: 30, level: 'normal' },
      { measurement: 'temp', value: 35, level: 'major' },
    ];
    render(<ConnectedWidget widget={widget({ hotspots, thresholds })} hub={hub} />);
    load(800, 400);
    const caption = (value: string) => expect(screen.getByText(
      (_text, element) => element?.hasAttribute('data-image-hotspot-label') === true && element.textContent === value,
    )).toBeTruthy();
    caption('Air handler · No data');
    caption('Spare room');
    send(streams[0].sink, { value: 30 });
    caption('Air handler · 30 °C');
    const normal = screen.getByRole('img', { name: 'Air handler · 30 °C · Normal' });
    expect(normal.style.background).toBe(css('chart-1'));
    send(streams[0].sink, { value: 40 });
    caption('Air handler · 40 °C');
    const critical = screen.getByRole('img', { name: 'Air handler · 40 °C · Overheat' });
    const swatch = document.createElement('span');
    swatch.style.background = `hsl(${SEVERITY_TOKENS.critical.light})`;
    expect(critical.style.background).toBe(swatch.style.background);
    send(streams[1].sink, { name: 'state', deviceToken: 'fan-2', textValue: 'Running' });
    caption('Running');
    send(streams[2].sink, { name: 'legacy', value: 30 });
    expect(screen.getByRole('img', { name: 'Legacy · 30' })).toBeTruthy();
    expect(screen.queryByText('Legacy · 30')).toBeNull();
  });

  it.each([
    ['contain', [144, 195], [644, 585]],
    ['cover', [120, 225], [640, 590]],
    ['fill', [144, 225], [640, 585]],
  ] as const)('uses the fitted image coordinates with %s at phone and wall widths', (fit, phone, wall) => {
    render(<ConnectedWidget widget={widget({ fit, hotspots: [hotspot] })} hub={source().hub} />);
    const img = load();
    const point = () => {
      const { style } = screen.getByRole('img', { name: 'Air handler · No data' });
      return [parseFloat(style.left), parseFloat(style.top)];
    };
    expect(point()).toEqual(phone);
    resize(img, 1600, 780);
    expect(point()).toEqual(wall);
  });

  it('keeps cropped and invalid coordinates out of the focus order and recovers a replacement image', () => {
    const { hub } = source();
    const options = {
      fit: 'cover', hotspots: [
        hotspot, { ...hotspot, x: 0, label: 'At the edge' },
        { ...hotspot, x: -0.1, label: 'Outside the image' },
        { ...hotspot, y: '0.5', label: 'Invalid' },
      ],
    };
    const { rerender } = render(<ConnectedWidget widget={widget(options)} hub={hub} />);
    const img = load();
    expect(screen.getByRole('img', { name: /^Air handler/ }).tabIndex).toBe(0);
    expect(screen.queryByRole('img', { name: /^At the edge/ })).toBeNull();
    resize(img, 1600, 780);
    expect(screen.getByRole('img', { name: /^At the edge/ }).tabIndex).toBe(0);
    expect(screen.queryByRole('img', { name: /^Outside the image|^Invalid/ })).toBeNull();
    fireEvent.error(img);
    expect(screen.getByText('Image unavailable · Office plan')).toBeTruthy();
    expect(screen.queryByRole('img', { name: /^Air handler/ })).toBeNull();
    rerender(<ConnectedWidget widget={widget({ ...options, url: 'https://example.test/replacement.jpg' })} hub={hub} />);
    load();
    expect(screen.getByRole('img', { name: /^Air handler/ })).toBeTruthy();
  });

  it('binds each marker independently and colors zero, a threshold boundary, text state, and missing readings', () => {
    const { hub, streams } = source();
    const view = render(<ConnectedWidget widget={widget({ hotspots: [hotspot, boardHotspot] })} hub={hub} />);
    load();
    expect(streams.map(({ selector }) => selector)).toEqual([
      { kind: 'device', deviceToken: 'hvac-1', measurements: ['temp'] },
      { kind: 'device', deviceToken: 'fan-2', measurements: ['state'] },
    ]);
    const color = (name: string) => screen.getByRole('img', { name }).style.background;
    expect(color('Air handler · No data')).toBe(css('muted-foreground'));
    send(streams[0].sink, { value: 0 });
    expect(color('Air handler · 0')).toBe(css('chart-1'));
    send(streams[0].sink, { value: 30 });
    const warning = color('Air handler · 30');
    const swatch = document.createElement('span');
    swatch.style.background = `hsl(${SEVERITY_TOKENS.warning.light})`;
    expect(warning).toBe(swatch.style.background);
    send(streams[1].sink, { name: 'state', deviceToken: 'fan-2', textValue: 'Running' });
    expect(color('Extract fan · Running')).toBe(css('chart-1'));
    send(streams[1].sink, { name: 'state', deviceToken: 'fan-2', textValue: 'Fault' });
    expect(color('Extract fan · Fault')).toBe(warning);

    view.rerender(<ConnectedWidget widget={widget({ hotspots: [{ ...hotspot, deviceToken: 'replacement' }] })} hub={hub} />);
    expect(streams[0].stop).toHaveBeenCalledOnce();
    expect(streams[1].stop).toHaveBeenCalledOnce();
    expect(color('Air handler · No data')).toBe(css('muted-foreground'));
    view.unmount();
    expect(streams[2].stop).toHaveBeenCalledOnce();
  });

  it('bounds marker count on a hand-edited board', () => {
    const hotspots = Array.from({ length: 40 }, (_, index) => ({ x: 0.4, y: 0.5, label: `Equipment ${index + 1}` }));
    render(<ConnectedWidget widget={widget({ hotspots })} hub={source().hub} />);
    load();
    expect(screen.getAllByRole('img', { name: /^Equipment/ })).toHaveLength(32);
  });

  it('holds the reading while paused and clears live readings for fixed windows', () => {
    const { hub, streams } = source();
    const plan = widget({ hotspots: [hotspot] });
    const board = (range: TimeRangeState) => (
      <WidgetTimeRangeProvider range={range}><ConnectedWidget widget={plan} hub={hub} /></WidgetTimeRangeProvider>
    );
    const { rerender } = render(board({ spanSeconds: 900, paused: false }));
    load();
    send(streams[0].sink, { value: 22 });
    rerender(board({ spanSeconds: 900, paused: true, pausedAt: 3000 }));
    send(streams[0].sink, { value: 31 });
    expect(screen.getByRole('img', { name: 'Air handler · 22' })).toBeTruthy();
    rerender(board({ spanSeconds: 900, paused: false, absolute: { fromMs: 1000, toMs: 2000 } }));
    expect(streams[0].stop).toHaveBeenCalledOnce();
    expect(screen.getByRole('img', { name: 'Air handler · No data' })).toBeTruthy();
  });

  it('dispatches only complete actions to the optional host handler through native buttons', () => {
    const handler = vi.fn();
    const { hub } = source();
    const configured = widget({ hotspots: [
      { ...hotspot, action: 'device' }, boardHotspot,
      { x: 0.5, y: 0.5, label: 'Incomplete', action: 'board' },
    ] });
    const { rerender } = render(<ConnectedWidget widget={configured} hub={hub} />);
    load();
    expect(screen.queryByRole('button')).toBeNull();
    rerender(
      <ImageHotspotActionsProvider value={handler}>
        <ConnectedWidget widget={configured} hub={hub} />
      </ImageHotspotActionsProvider>,
    );
    load();
    const device = screen.getByRole<HTMLButtonElement>('button', { name: /^Air handler/ });
    device.focus();
    expect(document.activeElement).toBe(device);
    expect(device.type).toBe('button');
    fireEvent.click(device);
    fireEvent.click(screen.getByRole('button', { name: /^Extract fan/ }));
    expect(handler.mock.calls).toEqual([
      [{ kind: 'device', deviceToken: 'hvac-1' }],
      [{ kind: 'board', boardToken: 'ventilation', deviceToken: 'fan-2' }],
    ]);
    expect(screen.getByRole('img', { name: /^Incomplete/ })).toBeTruthy();
  });
});
