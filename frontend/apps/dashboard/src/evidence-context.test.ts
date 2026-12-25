// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';
import type { SlotBinding } from '@devicechain/dashboards';
import { captureEvidenceContext, type EvidenceView } from './evidence-context';

const from = Date.parse('2026-12-08T12:00:00Z');
const to = Date.parse('2026-12-08T13:00:00Z');
const click = Date.parse('2026-12-08T15:00:00Z');
const freshness = { stale: true, lastUpdated: to, canRefresh: true };

it('records the displayed fixed window and excludes discarded picks and defaults', () => {
  const view: EvidenceView = {
    timeRange: { spanSeconds: 3600, paused: true, pausedAt: to, absolute: { fromMs: from, toMs: to } },
    selection: {
      pump: { kind: 'device', deviceToken: 'pump-2' },
      sibling: { kind: 'device', deviceToken: 'discarded-sibling' },
    },
    bindings: {
      pump: { kind: 'device', deviceToken: 'pump-2' },
      sibling: { kind: 'device', deviceToken: 'fallback-sibling' },
      default: { kind: 'device', deviceToken: 'default-pump' },
    },
  };
  expect(captureEvidenceContext('Pump wallboard', view, freshness, click)).toEqual({
    version: 1,
    title: 'Pump wallboard',
    capturedAt: '2026-12-08T15:00:00.000Z',
    range: { mode: 'fixed', startTime: '2026-12-08T12:00:00.000Z', endTime: '2026-12-08T13:00:00.000Z' },
    selection: [{ slot: 'pump', kind: 'device', token: 'pump-2' }],
    freshness: { lastUpdated: '2026-12-08T13:00:00.000Z', stale: true },
  });
});

it('records paused rolling bounds and a live rolling span', () => {
  const view: EvidenceView = {
    timeRange: { spanSeconds: 3600, paused: true, pausedAt: to },
    selection: {},
    bindings: {},
  };
  expect(captureEvidenceContext('Pump wallboard', view, freshness, click).range).toEqual({
    mode: 'paused', startTime: '2026-12-08T12:00:00.000Z', endTime: '2026-12-08T13:00:00.000Z',
  });
  view.timeRange = { spanSeconds: 3600, paused: false };
  expect(captureEvidenceContext('Pump wallboard', view, freshness, click).range).toEqual({ mode: 'live', spanSeconds: 3600 });
});

it('records a selected anchor only while the viewer still has that anchor applied', () => {
  const area: SlotBinding = { kind: 'anchor', anchor: { targetType: 'area', targetToken: 'floor-2', relationship: 'contains' } };
  const view: EvidenceView = {
    timeRange: { spanSeconds: 3600, paused: false },
    selection: { area },
    bindings: { area },
  };
  expect(captureEvidenceContext('Plant', view, freshness, click).selection).toEqual([
    { slot: 'area', kind: 'anchor', targetType: 'area', token: 'floor-2' },
  ]);
  view.bindings.area = { kind: 'anchor', anchor: { ...area.anchor, targetToken: 'floor-1' } };
  expect(captureEvidenceContext('Plant', view, freshness, click).selection).toEqual([]);
});
