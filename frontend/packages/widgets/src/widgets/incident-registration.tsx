// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { defineWidget } from '@devicechain/widget-sdk';
import { ChunkLoadingFrame, lazyChunk } from './lazy-chunk';

const incident = /* @__PURE__ */ lazyChunk(() => import('./incident-widgets'));
const AlarmTimeline = /* @__PURE__ */ incident.component('AlarmTimeline', undefined, ChunkLoadingFrame);
const PresenceTransitions = /* @__PURE__ */ incident.component('PresenceTransitions', undefined, ChunkLoadingFrame);

const descriptor = {
  version: '1.0.0',
  sdkApiVersion: 1,
  optionsVersion: 1,
  channel: 'measurement',
  datasource: { mode: 'required', selectors: ['device', 'slot'] },
  binding: { incidentHistory: { const: true } },
  options: { title: { kind: 'string', labelId: 'widgetLabelTitle', doc: 'Optional title shown above the history.' } },
  defaults: {},
  interactions: {},
  layout: { defaultSpan: { cols: 6, rows: 4 }, minSpan: { cols: 2, rows: 2 } },
} as const;

export const alarmTimelineWidget = /* @__PURE__ */ defineWidget({
  descriptor: {
    ...descriptor,
    id: 'devicechain/alarm-timeline',
    display: { title: 'Alarm timeline', titleId: 'widgetTypeAlarmTimeline', category: 'Alarms', categoryId: 'widgetCategoryAlarms' },
  },
  implementation: { kind: 'trusted-react', component: AlarmTimeline },
});

export const presenceTransitionsWidget = /* @__PURE__ */ defineWidget({
  descriptor: {
    ...descriptor,
    id: 'devicechain/presence-transitions',
    display: { title: 'Presence transitions', titleId: 'widgetTypePresenceTransitions', category: 'Telemetry', categoryId: 'widgetCategoryTelemetry' },
  },
  implementation: { kind: 'trusted-react', component: PresenceTransitions },
});
