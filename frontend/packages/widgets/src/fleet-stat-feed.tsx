// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The data feed of a fleet stat card: one total over the devices of a group, device type or
// customer, read on a slow clock and kept when a refresh fails. Loaded on first use
// (connected-widget.tsx imports it dynamically), so a board with no fleet card never downloads it.
//
//   - the read goes through the hub's fleetLatest, which answers an identical question once, runs
//     different ones one at a time, and waits out FLEET_BUSY (dashboards/fleet-latest.ts). This
//     feed only decides WHEN to ask: now, then every FLEET_REFRESH_MS;
//   - the last good total stays on screen, dated by the server's own instant, while a refresh fails
//     in a way that may pass. A refusal that cannot change (too many devices, mixed units, no
//     access) takes the total down and is not asked again until the card's settings change;
//   - a paused board holds what it shows and reads nothing; resuming reads at once;
//   - a hidden tab does not read; it reads once when it is shown again;
//   - a result is tagged with the question it answers, so a card re-pointed at another target never
//     shows the previous target's total under the new one.

import {
  FLEET_REFRESH_MS,
  type FleetLatestRequest,
  type WidgetActions,
  type WidgetDataSource,
  type WidgetDescriptor,
  type WidgetInstance,
} from '@devicechain/dashboards';
import { useWidgetTimeRange } from '@devicechain/widget-sdk';
import { useEffect, useRef, useState, type ComponentType } from 'react';

import { fleetRequest, type FleetCardState } from './fleet-stat-model';

export interface FleetStatFeedProps {
  hub: WidgetDataSource;
  widget: WidgetInstance;
  descriptor: WidgetDescriptor;
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  Component: ComponentType<any>;
  actions: WidgetActions | undefined;
}

const key = (r: FleetLatestRequest | null) => (r ? JSON.stringify([r.target, r.name, r.maxAgeSeconds]) : null);

export function useFleetTotal(hub: WidgetDataSource, request: FleetLatestRequest | null, paused: boolean): FleetCardState | null {
  const asked = key(request);
  const [held, setHeld] = useState<{ key: string; state: FleetCardState } | null>(null);
  // Bumped when the tab is shown again, so a read that was skipped while hidden is made.
  const [shown, setShown] = useState(0);
  // The question the card already holds an answer to: a paused board reads nothing more, but a card
  // that has nothing yet still reads once rather than sit on "Loading" under a frozen board.
  const answered = useRef<string | null>(null);

  useEffect(() => {
    const onVisible = () => {
      if (document.visibilityState === 'visible') setShown((n) => n + 1);
    };
    document.addEventListener('visibilitychange', onVisible);
    return () => document.removeEventListener('visibilitychange', onVisible);
  }, []);

  useEffect(() => {
    if (!request || asked === null) return;
    if (!hub.fleetLatest) {
      setHeld({ key: asked, state: { status: 'unsupported' } });
      return;
    }
    if (document.visibilityState === 'hidden' || (paused && answered.current === asked)) return;
    let live = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const read = async () => {
      const outcome = await hub.fleetLatest!(request);
      if (!live) return;
      answered.current = asked;
      setHeld((prev) => {
        const before = prev && prev.key === asked ? prev.state : undefined;
        if (outcome.ok) return { key: asked, state: { status: 'ready', value: outcome.value, readAt: Date.now() } };
        // The last total stays only while the failure may pass; one that cannot change takes it down.
        if (outcome.retry === 'later' && before?.status === 'ready') {
          return { key: asked, state: { ...before, refreshFailed: { code: outcome.code, retry: outcome.retry } } };
        }
        return { key: asked, state: { status: 'failed', code: outcome.code, retry: outcome.retry } };
      });
      if (!paused && (outcome.ok || outcome.retry === 'later')) timer = setTimeout(() => void read(), FLEET_REFRESH_MS);
    };
    void read();
    return () => {
      live = false;
      if (timer) clearTimeout(timer);
    };
    // `request` is identified by `asked`: a new object for the same question must not restart the clock.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hub, asked, paused, shown]);

  if (asked === null) return null;
  return held && held.key === asked ? held.state : { status: 'loading' };
}

export default function FleetStatFeed({ hub, widget, Component, actions }: FleetStatFeedProps) {
  const range = useWidgetTimeRange();
  const request = fleetRequest(widget);
  const state = useFleetTotal(hub, request, range?.paused === true);
  return <Component widget={widget} data={{ fleet: state }} actions={actions} />;
}
