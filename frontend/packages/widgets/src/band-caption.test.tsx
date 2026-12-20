// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { MeasurementSample, WidgetInstance } from '@devicechain/dashboards';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { Gauge } from './widgets/gauge';
import { LatestCard } from './widgets/latest-card';
import { StatCard } from './widgets/stat-card';

vi.mock('@devicechain/widget-sdk/echarts', async (importOriginal) => ({
  ...await importOriginal<typeof import('@devicechain/widget-sdk/echarts')>(),
  EChart: () => null,
}));

afterEach(cleanup);

it.each([
  ['latest-card', LatestCard],
  ['gauge', Gauge],
  ['stat-card', StatCard],
] as const)('%s prints the labelled band below the value only when requested', (type, Component) => {
  const sample: MeasurementSample = {
    id: 'reading', deviceToken: 'pump-1', eventType: 0, occurredTime: null,
    name: 'temperature', value: 20, classifier: null,
  };
  const widget: WidgetInstance = {
    id: 'w', type, layout: { base: { mode: 'grid', col: 0, row: 0, cols: 3, rows: 3 } },
    datasource: { kind: 'device', deviceToken: 'pump-1', measurements: ['temperature'] },
    options: { stat: 'last', thresholds: [{ value: 15, level: 'major', label: 'Check cooling' }, { value: 30, level: 'critical' }] },
  };
  const data = { latest: { temperature: sample }, samples: [sample], aggregates: { status: 'loading' as const }, error: null };
  const { rerender, container } = render(<Component widget={widget} data={data} />);
  const legacyHtml = container.innerHTML;
  expect(screen.queryByText('Check cooling')).toBeNull();
  rerender(<Component widget={{ ...widget, options: { ...widget.options, showBandLabel: false } }} data={data} />);
  expect(container.innerHTML).toBe(legacyHtml);
  const enabled = { ...widget, options: { ...widget.options, showBandLabel: true } };
  rerender(<Component widget={enabled} data={data} />);
  const figure = screen.getByText('20');
  const caption = screen.getByText('Check cooling');
  expect(figure.compareDocumentPosition(caption) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  rerender(<Component widget={enabled} data={{ ...data, latest: { temperature: { ...sample, value: 35 } } }} />);
  expect(screen.queryByText('Check cooling')).toBeNull();
});
