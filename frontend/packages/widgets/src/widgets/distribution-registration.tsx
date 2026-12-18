// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { defineWidget } from '@devicechain/widget-sdk';

import { ChunkLoadingFrame, lazyChunk } from './lazy-chunk';

// Keep the lazy import inside the pure factory so a host omitting both registrations
// can drop the distribution chunk along with the factory.
const component = /* @__PURE__ */ (() => {
  const chunk = lazyChunk(() => import('./distribution-feed'));
  return chunk.component('DistributionWidget', undefined, ChunkLoadingFrame);
})();

const measurementDescriptor = {
  version: '1.0.0',
  sdkApiVersion: 1,
  optionsVersion: 1,
  channel: 'measurement',
  datasource: { mode: 'required', selectors: ['device', 'slot'] },
  interactions: {},
  options: {
    title: { kind: 'string', labelId: 'widgetLabelTitle', doc: 'Optional title shown above the chart.' },
    measurement: {
      kind: 'string', labelId: 'widgetLabelMeasurement', helpId: 'widgetHintDistributionMeasurement',
      doc: 'The name of one numeric measurement. If omitted, uses the sole measurement selected on the datasource.',
    },
  },
  defaults: {},
  layout: { defaultSpan: { cols: 6, rows: 4 }, minSpan: { cols: 3, rows: 3 } },
} as const;

// Hosts can opt these into a registry without widening the built-in WidgetType union.
export const histogramWidget = /* @__PURE__ */ defineWidget({
  descriptor: {
    ...measurementDescriptor,
    id: 'devicechain/histogram',
    display: { title: 'Histogram', category: 'Telemetry', titleId: 'widgetTypeHistogram', categoryId: 'widgetCategoryTelemetry' },
    binding: { distribution: { const: 'raw' } },
  },
  implementation: { kind: 'trusted-react', component },
});

export const calendarHeatmapWidget = /* @__PURE__ */ defineWidget({
  descriptor: {
    ...measurementDescriptor,
    id: 'devicechain/calendar-heatmap',
    display: { title: 'Calendar heatmap', category: 'Telemetry', titleId: 'widgetTypeCalendarHeatmap', categoryId: 'widgetCategoryTelemetry' },
    binding: { distribution: { const: 'daily' } },
  },
  implementation: { kind: 'trusted-react', component },
});
