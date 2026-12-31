// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { MeasurementSample, WidgetInstance } from '@devicechain/dashboards';
import { cleanup, render } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { bandLabelRoom } from './level-readout';
import { LatestCard } from './widgets/latest-card';

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const reading = (value: number): MeasurementSample => ({
  id: 'reading', deviceToken: 'loop', eventType: 0, occurredTime: '2026-07-02T10:00:00Z',
  name: 'temperature', value, classifier: null,
});
const dataFor = (value: number, comparison?: { status: 'ready'; change: number; percent: number }) => ({
  latest: { temperature: reading(value) }, samples: [reading(value)], aggregates: { status: 'loading' as const }, error: null,
  ...(comparison ? { comparison } : {}),
});
const compared = { status: 'ready' as const, change: 1, percent: 4 };
const card = (showBandLabel: boolean, options: Record<string, unknown> = {}): WidgetInstance => ({
  id: 'w', type: 'latest-card', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 3, rows: 3 } },
  datasource: { kind: 'device', deviceToken: 'loop', measurements: ['temperature'] },
  options: { unit: '°C', thresholds: [{ value: 26, level: 'critical', label: 'Above limit' }], showBandLabel, ...options },
});

function stubSize(width: number, height: number) {
  vi.stubGlobal('ResizeObserver', class {
    constructor(private cb: (entries: unknown[]) => void) {}
    observe() { this.cb([{ contentRect: { width, height } }]); }
    disconnect() {}
  });
}

function draw(widget: WidgetInstance, data: ReturnType<typeof dataFor>) {
  const view = render(<LatestCard widget={widget} data={data} />);
  const root = view.container;
  const result = {
    font: parseFloat(Array.from(root.querySelectorAll<HTMLElement>('div')).find((d) => d.style.fontWeight === '600' && /^\d/.test(d.textContent ?? ''))!.style.fontSize),
    label: root.querySelector('[data-band-label]'),
    // A time of day in any locale: the digits either side of a colon. The reading itself has none.
    time: /\d:\d\d/.test(root.textContent ?? ''),
  };
  view.unmount();
  return result;
}

// The sizes an ordinary grid gives a card's content column at 1440, 960 and 390 px wide.
it.each([
  ['1440', 300, 80],
  ['960', 200, 80],
  ['390', 150, 80],
  ['a short card', 300, 56],
])('keeps the number the size it would be with no label (%s)', (_name, width, height) => {
  stubSize(width, height);
  const withLabel = draw(card(true), dataFor(28.7));
  const without = draw(card(false), dataFor(28.7));
  expect(without.label).toBeNull();
  expect(withLabel.label).not.toBeNull();
  expect(withLabel.font).toBe(without.font);
});

// A small card's unit keeps a readable size while the line has the width for it.
it.each([
  ['a two-row card on a phone', 300, 28, '10px'],
  ['no width to spare', 50, 32, '6px'],
  ['a desktop card', 300, 80, '24px'],
])('sizes the unit for %s', (_name, width, height, expected) => {
  stubSize(width, height);
  const { getByText } = render(<LatestCard widget={card(false)} data={dataFor(28.7)} />);
  expect(getByText('°C').style.fontSize).toBe(expected);
});

it('puts the label under the number when there is room, in place of the timestamp', () => {
  stubSize(300, 80);
  const withLabel = draw(card(true), dataFor(28.7));
  const without = draw(card(false), dataFor(28.7));
  expect(withLabel.label!.hasAttribute('data-band-label-inline')).toBe(false);
  expect(without.time).toBe(true);
  expect(withLabel.time).toBe(false);
});

it('puts the label beside the number when the card is too short to stack them', () => {
  stubSize(300, 56);
  const { label } = draw(card(true), dataFor(28.7));
  expect(label!.hasAttribute('data-band-label-inline')).toBe(true);
  expect(label!.textContent).toBe('Above limit');
});

it('keeps both the label and the timestamp on a tall card', () => {
  stubSize(300, 160);
  const { label, time } = draw(card(true), dataFor(28.7));
  expect(label!.hasAttribute('data-band-label-inline')).toBe(false);
  expect(time).toBe(true);
});

// Crossing a limit must never move the number, with or without a period comparison.
it.each([
  ['300 x 80', 300, 80],
  ['300 x 56', 300, 56],
  ['150 x 80', 150, 80],
])('does not change the number size when the reading crosses the limit, with a comparison (%s)', (_name, width, height) => {
  stubSize(width, height);
  const below = draw(card(true), dataFor(25.7, compared));
  const above = draw(card(true), dataFor(28.7, compared));
  expect(above.label).not.toBeNull();
  expect(above.font).toBe(below.font);
  // Never the fit's fallback size, which is what a figure squeezed to no height gets.
  expect(above.font).toBeGreaterThanOrEqual(12);
  expect(above.font).toBeLessThan(40);
  const back = draw(card(true), dataFor(25.7, compared));
  expect(back.font).toBe(above.font);
});

it('does not change the number size across the limit without a comparison either', () => {
  stubSize(300, 56);
  expect(draw(card(true), dataFor(28.7)).font).toBe(draw(card(true), dataFor(25.7)).font);
});

it('stacks the label rather than leave it no width when a long unit fills the row', () => {
  stubSize(150, 56);
  const { label } = draw(card(true, { unit: 'kilopascals' }), dataFor(28.7));
  expect(label).not.toBeNull();
  expect(label!.hasAttribute('data-band-label-inline')).toBe(false);
});

it('budgets the height of a label that wraps, in every language', () => {
  const english = bandLabelRoom('Above limit', 200, 1);
  const spanish = bandLabelRoom('Por encima del límite de funcionamiento seguro', 200, 1);
  const chinese = bandLabelRoom('已超过安全运行上限，请立即检查冷却回路', 200, 1);
  expect(english).toBe(20);
  expect(spanish).toBeGreaterThanOrEqual(2 * 12 * 1.2);
  expect(chinese).toBeGreaterThanOrEqual(2 * 12 * 1.2);
  // The same label on a wider card needs fewer lines, and the density scale carries through.
  expect(bandLabelRoom('Por encima del límite de funcionamiento seguro', 600, 1)).toBe(20);
  expect(bandLabelRoom('Above limit', 200, 2)).toBe(40);
});

it('reserves the room a two-line label needs before it tells the card what is left', () => {
  stubSize(150, 120);
  const long = { thresholds: [{ value: 26, level: 'critical', label: 'Por encima del límite de funcionamiento seguro' }] };
  const stacked = draw(card(true, long), dataFor(28.7, compared));
  const plain = draw(card(true, long), dataFor(25.7, compared));
  expect(stacked.font).toBe(plain.font);
  expect(stacked.label).not.toBeNull();
});
