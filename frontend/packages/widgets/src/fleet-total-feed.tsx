// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The data feed of a fleet total: one total over the devices of a group, device type or customer,
// read on a slow clock and kept when a refresh fails. Loaded on first use (connected-widget.tsx
// imports it dynamically), so a board with no fleet total never downloads it.
//
//   - the read goes through the hub's fleetLatest, which answers an identical question once, runs
//     different ones one at a time, aborts one that hangs, and waits out FLEET_BUSY
//     (dashboards/fleet-latest.ts). This feed only decides WHEN to ask: now, then every
//     FLEET_REFRESH_MS;
//   - the last good total stays on screen, dated by the server's own instant, while a refresh fails
//     transiently. Mixed units and older pods take the total down until a subsequent read succeeds.
//     A refusal marked never (such as no access) stops polling until the card's settings change;
//   - a paused board holds what it shows and reads nothing; resuming reads at once;
//   - a hidden tab does not read, and a question still waiting in line when the tab is hidden, or the
//     card leaves, is not asked; it reads once when the tab is shown again;
//   - what is held, and what is shown, belongs to the VIEWER (tenant and sign-in) it was read for:
//     when the viewer changes, the held total is dropped at once -- a paused board included -- and a
//     late answer for the old viewer is ignored, so one viewer's total is never shown to the next;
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
import { useEffect, useLayoutEffect, useMemo, useState, useSyncExternalStore, type ComponentType } from 'react';

import { fleetRequest, type FleetCardState } from './fleet-total-model';

export interface FleetTotalFeedProps {
  hub: WidgetDataSource;
  widget: WidgetInstance;
  descriptor: WidgetDescriptor;
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  Component: ComponentType<any>;
  actions: WidgetActions | undefined;
}

const noSubscription = () => () => {};
const anonymousGeneration = () => 0;
const key = (r: FleetLatestRequest | null) => (r ? JSON.stringify([r.target, r.name, r.maxAgeSeconds]) : null);

export function useFleetTotal(hub: WidgetDataSource, request: FleetLatestRequest | null, paused: boolean): FleetCardState | null {
  const asked = key(request);
  const getGeneration = hub.fleetSession?.getSnapshot ?? anonymousGeneration;
  const generation = useSyncExternalStore(hub.fleetSession?.subscribe ?? noSubscription, getGeneration, getGeneration);
  const owner = useMemo(() => ({ hub, generation }), [hub, generation]);
  const [held, setHeld] = useState<{ owner: typeof owner; key: string; state: FleetCardState } | null>(null);
  const current = held?.owner === owner && held.key === asked ? held.state : undefined;
  // Bumped when the tab is shown again, so a read that was skipped while hidden is made.
  const [shown, setShown] = useState(0);

  useEffect(() => {
    const onVisible = () => {
      if (document.visibilityState === 'visible') setShown((n) => n + 1);
    };
    document.addEventListener('visibilitychange', onVisible);
    return () => document.removeEventListener('visibilitychange', onVisible);
  }, []);

  useLayoutEffect(() => {
    if (!request || asked === null || !hub.fleetLatest) return;
    // A paused card still reads once if it has no answer for this hub and session.
    if (document.visibilityState === 'hidden' || (paused && current) ||
        (current?.status === 'failed' && current.retry === 'never')) return;
    let live = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const controller = new AbortController();
    const read = async () => {
      const outcome = await hub.fleetLatest!(request, {
        signal: controller.signal,
        // Asked again when the read reaches the front of the line: a card that has been hidden or
        // has left by then costs the tenant no request.
        wanted: () => live && getGeneration() === generation && document.visibilityState !== 'hidden',
      });
      if (!live || getGeneration() !== generation) return;
      // Nobody wants it any more (hidden, left, or another viewer): nothing on screen changes.
      if (!outcome.ok && outcome.code === 'CANCELLED') return;
      setHeld((prev) => {
        const same = prev?.owner === owner && prev.key === asked ? prev.state : undefined;
        if (outcome.ok) return { owner, key: asked, state: { status: 'ready', value: outcome.value, readAt: Date.now() } };
        // Keep a stale figure through a temporary read failure. A mixed-unit total is invalid,
        // and a pod without the field must show that the feature is unavailable there.
        if (outcome.retry === 'later' && outcome.code !== 'FLEET_MIXED_UNITS' &&
            outcome.code !== 'UNSUPPORTED_SERVER' && same?.status === 'ready') {
          return { owner, key: asked, state: { ...same, refreshFailed: { code: outcome.code, retry: outcome.retry } } };
        }
        return { owner, key: asked, state: { status: 'failed', code: outcome.code, retry: outcome.retry } };
      });
      if (!paused && (outcome.ok || outcome.retry === 'later')) timer = setTimeout(() => void read(), FLEET_REFRESH_MS);
    };
    void read();
    return () => {
      live = false;
      controller.abort();
      if (timer) clearTimeout(timer);
    };
    // `request` is identified by `asked`. An answer changes what is shown without restarting the clock.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hub, asked, getGeneration, generation, owner, paused, shown]);

  if (asked === null) return null;
  if (!hub.fleetLatest) return { status: 'unsupported' };
  return current ?? { status: 'loading' };
}

export default function FleetTotalFeed({ hub, widget, Component, actions }: FleetTotalFeedProps) {
  const range = useWidgetTimeRange();
  const request = fleetRequest(widget);
  const state = useFleetTotal(hub, request, range?.paused === true);
  return <Component widget={widget} data={{ fleet: state }} actions={actions} />;
}
