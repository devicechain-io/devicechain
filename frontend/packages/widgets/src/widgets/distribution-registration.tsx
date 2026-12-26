// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { defineWidget } from '@devicechain/widget-sdk';

import { BUCKET_STATS } from '../reading-options';
import { DEFAULT_CORRELATION_DEVICES, MAX_CORRELATION_DEVICES } from './correlation-chart-limits';
import { DEFAULT_HEATMAP_ROWS, MAX_HEATMAP_ROWS } from './fleet-heatmap-limits';
import { ChunkLoadingFrame, lazyChunk } from './lazy-chunk';

// Keep the lazy import inside the pure factory so a host omitting both registrations
// can drop the distribution chunk along with the factory.
const component = /* @__PURE__ */ (() => {
  const chunk = lazyChunk(() => import('./distribution-feed'));
  return chunk.component('DistributionWidget', undefined, ChunkLoadingFrame);
})();

const fleetHeatmap = /* @__PURE__ */ (() => {
  const chunk = lazyChunk(() => import('./fleet-heatmap'));
  return chunk.component('FleetHeatmap', undefined, ChunkLoadingFrame);
})();

const correlationChart = /* @__PURE__ */ (() => {
  const chunk = lazyChunk(() => import('./correlation-chart'));
  return chunk.component('CorrelationChart', undefined, ChunkLoadingFrame);
})();

const title = { kind: 'string', labelId: 'widgetLabelTitle', doc: 'Optional title shown above the chart.' } as const;

const measurementDescriptor = {
  version: '1.0.0',
  sdkApiVersion: 1,
  optionsVersion: 1,
  channel: 'measurement',
  datasource: { mode: 'required', selectors: ['device', 'slot'] },
  interactions: {},
  options: {
    title,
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

// One row per device of an anchor, a device group or a device type; one column per time bucket.
export const fleetHeatmapWidget = /* @__PURE__ */ defineWidget({
  descriptor: {
    id: 'devicechain/fleet-heatmap',
    version: '1.0.0',
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Fleet heat map', category: 'Telemetry', titleId: 'widgetTypeFleetHeatmap', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ['device', 'anchor', 'slot', 'fleet'] },
    binding: { memberHistory: { const: true } },
    interactions: {},
    options: {
      ...measurementDescriptor.options,
      bucketStatistic: {
        kind: 'enum', values: BUCKET_STATS, labelId: 'widgetLabelBucketStatistic', placeholderId: 'widgetPlaceholderDefault',
        valueLabelIds: { avg: 'widgetStatAvg', min: 'widgetStatMin', max: 'widgetStatMax', sum: 'widgetStatSum', count: 'widgetStatCount' },
        doc: 'What each cell shows of the readings in its time bucket. Default avg.',
      },
      maxRows: {
        kind: 'number', integer: true, min: 1, max: MAX_HEATMAP_ROWS, labelId: 'widgetLabelMaxRows', helpId: 'widgetHintHeatmapRows',
        doc: `The most devices shown, by name (default ${DEFAULT_HEATMAP_ROWS}, at most ${MAX_HEATMAP_ROWS}). Each row costs one history read. The widget says how many devices are left out.`,
      },
      unit: { kind: 'string', labelId: 'widgetLabelUnit', doc: 'Unit printed after a value.' },
      precision: {
        kind: 'number', integer: true, min: 0, max: 100, labelId: 'widgetLabelPrecision', helpId: 'widgetHintPrecision',
        doc: 'Decimal places of a value.',
      },
      min: { kind: 'number', labelId: 'widgetLabelMin', helpId: 'widgetHintHeatmapScale', doc: 'The value drawn in the lightest colour. If omitted, the lowest value shown.' },
      max: { kind: 'number', labelId: 'widgetLabelMax', helpId: 'widgetHintHeatmapScale', doc: 'The value drawn in the strongest colour. If omitted, the highest value shown.' },
    },
    constraints: [{ kind: 'greater-than', key: 'max', than: 'min' }],
    defaults: {},
    layout: { defaultSpan: { cols: 8, rows: 5 }, minSpan: { cols: 4, rows: 3 } },
  },
  implementation: { kind: 'trusted-react', component: fleetHeatmap },
});

// One measurement against another: a device's time buckets, or many devices by their latest readings.
export const correlationChartWidget = /* @__PURE__ */ defineWidget({
  descriptor: {
    id: 'devicechain/correlation-chart',
    version: '1.0.0',
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Correlation chart', category: 'Telemetry', titleId: 'widgetTypeCorrelationChart', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ['device', 'anchor', 'slot', 'fleet'] },
    binding: { memberHistory: { const: true } },
    interactions: {},
    options: {
      title,
      xMeasurement: { kind: 'string', labelId: 'widgetLabelXMeasurement', helpId: 'widgetHintCorrelation', doc: 'The numeric measurement on the horizontal axis. If omitted, the first of exactly two measurements on the datasource.' },
      yMeasurement: { kind: 'string', labelId: 'widgetLabelYMeasurement', helpId: 'widgetHintCorrelation', doc: 'The numeric measurement on the vertical axis. If omitted, the second of exactly two measurements on the datasource.' },
      xUnit: { kind: 'string', labelId: 'widgetLabelXUnit', doc: 'Unit of the horizontal axis.' },
      yUnit: { kind: 'string', labelId: 'widgetLabelYUnit', doc: 'Unit of the vertical axis.' },
      precision: {
        kind: 'number', integer: true, min: 0, max: 100, labelId: 'widgetLabelPrecision', helpId: 'widgetHintPrecision',
        doc: 'Decimal places of a value.',
      },
      maxDevices: {
        kind: 'number', integer: true, min: 1, max: MAX_CORRELATION_DEVICES, labelId: 'widgetLabelMaxDevices', helpId: 'widgetHintMaxDevices',
        doc: `With several devices, the most shown, by name (default ${DEFAULT_CORRELATION_DEVICES}, at most ${MAX_CORRELATION_DEVICES}). Each device costs one read. The widget says how many devices are left out.`,
      },
    },
    defaults: {},
    layout: { defaultSpan: { cols: 6, rows: 5 }, minSpan: { cols: 3, rows: 3 } },
  },
  implementation: { kind: 'trusted-react', component: correlationChart },
});
