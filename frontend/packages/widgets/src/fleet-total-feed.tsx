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
//     in a way that may pass. A refusal that cannot change (too many devices, mixed units, no
//     access) takes the total down and is not asked again until the card's settings change;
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
import { useEffect, useRef, useState, type ComponentType } from 'react';

import { fleetRequest, type FleetCardState } from './fleet-total-model';

export interface FleetTotalFeedProps {
  hub: WidgetDataSource;
  widget: WidgetInstance;
  descriptor: WidgetDescriptor;
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  Component: ComponentType<any>;
  actions: WidgetActions | undefined;
}

// How often a mounted card looks at who is signed in. A local look (the token the client holds),
// never a request, and cheap enough to keep up on a paused or hidden board: that is exactly where a
// stale total would otherwise sit under the next person's name.
const VIEWER_CHECK_MS = 5_000;

const key = (r: FleetLatestRequest | null) => (r ? JSON.stringify([r.target, r.name, r.maxAgeSeconds]) : null);

export function useFleetTotal(hub: WidgetDataSource, request: FleetLatestRequest | null, paused: boolean): FleetCardState | null {
  const asked = key(request);
  // Who is looking: undefined until known, null when signed out. A hub with no notion of a viewer
  // (a recording, a test source) has one.
  const [viewer, setViewer] = useState<string | null | undefined>(hub.fleetViewer ? undefined : 'anonymous');
  const [held, setHeld] = useState<{ viewer: string; key: string; state: FleetCardState } | null>(null);
  // Bumped when the tab is shown again, so a read that was skipped while hidden is made.
  const [shown, setShown] = useState(0);
  // The question (and viewer) the card already holds an answer to: a paused board reads nothing more,
  // but a card that has nothing yet still reads once rather than sit on "Loading" under a frozen board.
  const answered = useRef<string | null>(null);
  // What the card holds now, for the read that decides whether to keep it.
  const heldRef = useRef(held);
  heldRef.current = held;

  useEffect(() => {
    if (!hub.fleetViewer) {
      setViewer('anonymous');
      return;
    }
    let live = true;
    const look = () => {
      void hub.fleetViewer!().then(
        (v) => live && setViewer(v),
        () => live && setViewer(null),
      );
    };
    look();
    const timer = setInterval(look, VIEWER_CHECK_MS);
    const onVisible = () => {
      look();
      if (document.visibilityState === 'visible') setShown((n) => n + 1);
    };
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      live = false;
      clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [hub]);

  useEffect(() => {
    if (!request || asked === null || typeof viewer !== 'string') return;
    if (!hub.fleetLatest) {
      setHeld({ viewer, key: asked, state: { status: 'unsupported' } });
      return;
    }
    const mine = `${viewer}\n${asked}`;
    const before = heldRef.current;
    // A refusal that no asking can change stays until the card's settings do.
    if (before?.viewer === viewer && before.key === asked && before.state.status === 'failed' && before.state.retry === 'never') return;
    if (document.visibilityState === 'hidden' || (paused && answered.current === mine)) return;
    let live = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const controller = new AbortController();
    const read = async () => {
      const outcome = await hub.fleetLatest!(request, {
        signal: controller.signal,
        // Asked again when the read reaches the front of the line: a card that has been hidden or
        // has left by then costs the tenant no request.
        wanted: () => live && document.visibilityState !== 'hidden',
      });
      if (!live) return;
      // Nobody wants it any more (hidden, left, or another viewer): nothing on screen changes.
      if (!outcome.ok && outcome.code === 'CANCELLED') return;
      answered.current = mine;
      setHeld((prev) => {
        const same = prev && prev.viewer === viewer && prev.key === asked ? prev.state : undefined;
        if (outcome.ok) return { viewer, key: asked, state: { status: 'ready', value: outcome.value, readAt: Date.now() } };
        // The last total stays only while the failure may pass; one that cannot change takes it down.
        if (outcome.retry === 'later' && same?.status === 'ready') {
          return { viewer, key: asked, state: { ...same, refreshFailed: { code: outcome.code, retry: outcome.retry } } };
        }
        return { viewer, key: asked, state: { status: 'failed', code: outcome.code, retry: outcome.retry } };
      });
      if (!paused && (outcome.ok || outcome.retry === 'later')) timer = setTimeout(() => void read(), FLEET_REFRESH_MS);
    };
    void read();
    return () => {
      live = false;
      controller.abort();
      if (timer) clearTimeout(timer);
    };
    // `request` is identified by `asked`: a new object for the same question must not restart the clock.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hub, asked, viewer, paused, shown]);

  if (asked === null) return null;
  return held && held.viewer === viewer && held.key === asked ? held.state : { status: 'loading' };
}

export default function FleetTotalFeed({ hub, widget, Component, actions }: FleetTotalFeedProps) {
  const range = useWidgetTimeRange();
  const request = fleetRequest(widget);
  const state = useFleetTotal(hub, request, range?.paused === true);
  return <Component widget={widget} data={{ fleet: state }} actions={actions} />;
}
