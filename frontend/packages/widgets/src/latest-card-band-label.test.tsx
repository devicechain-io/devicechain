// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { MeasurementSample, WidgetInstance } from '@devicechain/dashboards';
import { cleanup, render } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { LatestCard } from './widgets/latest-card';

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const sample: MeasurementSample = {
  id: 'reading', deviceToken: 'loop', eventType: 0, occurredTime: '2026-07-02T10:00:00Z',
  name: 'temperature', value: 28.7, classifier: null,
};
const data = { latest: { temperature: sample }, samples: [sample], aggregates: { status: 'loading' as const }, error: null };
const card = (showBandLabel: boolean): WidgetInstance => ({
  id: 'w', type: 'latest-card', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 3, rows: 3 } },
  datasource: { kind: 'device', deviceToken: 'loop', measurements: ['temperature'] },
  options: { unit: '°C', thresholds: [{ value: 26, level: 'critical', label: 'Above limit' }], showBandLabel },
});

function measured(width: number, height: number) {
  vi.stubGlobal('ResizeObserver', class {
    constructor(private cb: (entries: unknown[]) => void) {}
    observe() { this.cb([{ contentRect: { width, height } }]); }
    disconnect() {}
  });
  const labelled = render(<LatestCard widget={card(true)} data={data} />);
  const read = (root: HTMLElement) => ({
    font: parseFloat(root.querySelector<HTMLElement>('[data-threshold-level]')!.style.fontSize),
    label: root.querySelector('[data-band-label]'),
    time: root.textContent?.includes('PM') || root.textContent?.includes('AM') || root.textContent?.includes('UTC'),
  });
  const withLabel = read(labelled.container);
  labelled.unmount();
  const plain = render(<LatestCard widget={card(false)} data={data} />);
  const without = read(plain.container);
  plain.unmount();
  return { withLabel, without };
}

// The sizes an ordinary grid gives a card's content column at 1440, 960 and 390 px wide.
it.each([
  ['1440', 300, 80],
  ['960', 200, 80],
  ['390', 150, 80],
  ['a short card', 300, 56],
])('keeps the number the size it would be with no label (%s)', (_name, width, height) => {
  const { withLabel, without } = measured(width, height);
  expect(without.label).toBeNull();
  expect(withLabel.label).not.toBeNull();
  expect(withLabel.font).toBe(without.font);
});

it('puts the label under the number when there is room, in place of the timestamp', () => {
  const { withLabel, without } = measured(300, 80);
  expect(withLabel.label!.hasAttribute('data-band-label-inline')).toBe(false);
  expect(without.time).toBe(true);
  expect(withLabel.time).toBe(false);
});

it('puts the label beside the number when the card is too short to stack them', () => {
  const { withLabel } = measured(300, 56);
  expect(withLabel.label!.hasAttribute('data-band-label-inline')).toBe(true);
  expect(withLabel.label!.textContent).toBe('Above limit');
});

it('keeps both the label and the timestamp on a tall card', () => {
  const { withLabel } = measured(300, 160);
  expect(withLabel.label!.hasAttribute('data-band-label-inline')).toBe(false);
  expect(withLabel.time).toBe(true);
});
