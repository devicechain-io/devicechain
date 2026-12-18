// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { defineWidget } from '@devicechain/widget-sdk';
import { ChunkLoadingFrame, lazyChunk } from './lazy-chunk';

const eventLog = /* @__PURE__ */ lazyChunk(() => import('./event-log'));
const EventLog = /* @__PURE__ */ eventLog.component('EventLog', undefined, ChunkLoadingFrame);

/** Include this registration in a host catalog to author and render an event log. */
export const eventLogWidget = /* @__PURE__ */ defineWidget({
  descriptor: {
    id: 'devicechain/event-log',
    version: '1.0.0',
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Event log', titleId: 'widgetTypeEventLog', category: 'Telemetry', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ['device', 'slot'] },
    binding: { hostRead: { const: true } },
    interactions: {},
    options: {
      title: { kind: 'string', labelId: 'widgetLabelTitle', doc: 'Optional heading shown above the event log.' },
    },
    defaults: {},
    layout: { defaultSpan: { cols: 6, rows: 4 }, minSpan: { cols: 2, rows: 2 } },
  },
  implementation: { kind: 'trusted-react', component: EventLog },
});
