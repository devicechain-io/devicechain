// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { rangeWindow, type BoardFreshness, type SlotBinding, type TimeRangeState } from '@devicechain/dashboards';

export interface EvidenceView {
  timeRange: TimeRangeState;
  selection: Record<string, SlotBinding>;
  bindings: Record<string, SlotBinding>;
}

export function captureEvidenceContext(title: string, view: EvidenceView, freshness: BoardFreshness, now: number) {
  const selection = Object.entries(view.selection).flatMap(([slot, picked]) => {
    // Only include explicit picks still in effect. Defaults and discarded picks can
    // refer to entities that were never admitted by the viewer's candidate lookup.
    const effective = Object.prototype.hasOwnProperty.call(view.bindings, slot) ? view.bindings[slot] : undefined;
    if (picked.kind === 'device' && effective?.kind === 'device' && picked.deviceToken === effective.deviceToken) {
      return [{ slot, kind: 'device', token: picked.deviceToken }];
    }
    if (picked.kind === 'anchor' && effective?.kind === 'anchor' &&
        picked.anchor.targetType === effective.anchor.targetType && picked.anchor.targetToken === effective.anchor.targetToken) {
      return [{ slot, kind: 'anchor', targetType: picked.anchor.targetType, token: picked.anchor.targetToken }];
    }
    return [];
  });
  const { timeRange } = view;
  return {
    version: 1,
    title,
    capturedAt: new Date(now).toISOString(),
    range: timeRange.paused ? {
      mode: timeRange.absolute ? 'fixed' : 'paused',
      ...rangeWindow(timeRange, now),
    } : { mode: 'live', spanSeconds: timeRange.spanSeconds },
    selection,
    freshness: {
      lastUpdated: freshness.lastUpdated === null ? null : new Date(freshness.lastUpdated).toISOString(),
      stale: freshness.stale,
    },
  };
}
