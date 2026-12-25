// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { CanvasDepth } from '@devicechain/dashboards';
import { createContext, lazy, Suspense, useContext, useLayoutEffect, useMemo, useState, type ReactNode } from 'react';

import type { SeverityLevel } from './severity';

const DepthStyles = lazy(() => import('./depth-styles'));
const MAX_LIFTED = 3;
const HOLD_MS = 2400;
type Lift = 'major' | 'critical' | undefined;
type Panel = { wanted: Lift; shown: Lift; until: number; show: (level: Lift) => void };

// Only presentation is scheduled here. Widgets render their readings and alarms on receipt.
// One queue and one wake-up per board, with stable ordering among equally serious panels.
function createDepthBoard() {
  const panels = new Set<Panel>();
  let queued = false;
  let wake: ReturnType<typeof setTimeout> | undefined;
  function reconcile() {
    queued = false;
    clearTimeout(wake);
    const now = performance.now();
    const held = [...panels].filter((p) => p.shown && p.until > now);
    const available = [...panels].filter((p) => p.wanted && p.until <= now);
    available.sort((a, b) => Number(b.wanted === 'critical') - Number(a.wanted === 'critical'));
    const selected = new Set(available.slice(0, MAX_LIFTED - held.length));
    let next = Infinity;
    for (const p of panels) {
      if (p.until <= now) {
        const level = selected.has(p) ? p.wanted : undefined;
        if (p.shown !== level) {
          p.shown = level;
          p.until = now + HOLD_MS;
          p.show(level);
        }
      }
      if (p.until > now) next = Math.min(next, p.until);
    }
    if (next < Infinity) wake = setTimeout(reconcile, Math.ceil(next - now));
  }
  function schedule() {
    if (queued) return;
    queued = true;
    queueMicrotask(reconcile);
  }
  return {
    register(panel: Panel) {
      panels.add(panel);
      return () => {
        panels.delete(panel);
        panel.shown = undefined;
        panel.until = 0;
        schedule();
      };
    },
    schedule,
  };
}

const DepthContext = createContext<ReturnType<typeof createDepthBoard> | undefined>(undefined);

/** Enable Depth for frames on one board. Set data-dc-depth to the same value on its DOM root. */
export function WidgetDepthProvider({ depth, children }: { depth?: CanvasDepth; children: ReactNode }) {
  const enabled = depth !== undefined;
  const board = useMemo(() => enabled ? createDepthBoard() : undefined, [enabled]);
  return (
    <DepthContext.Provider value={board}>
      {depth && <Suspense fallback={null}><DepthStyles /></Suspense>}
      {children}
    </DepthContext.Provider>
  );
}

/** True inside a board that opted into Depth. */
export function useDepthBoard(): boolean {
  return useContext(DepthContext) !== undefined;
}

export function useFrameDepth(surface: boolean, severity: SeverityLevel | undefined) {
  const board = useContext(DepthContext);
  const enabled = surface && board !== undefined;
  const [shown, setShown] = useState<Lift>();
  const [panel] = useState<Panel>(() => ({ wanted: undefined, shown: undefined, until: 0, show: setShown }));
  const wanted = severity === 'critical' || severity === 'major' ? severity : undefined;
  useLayoutEffect(() => {
    if (!enabled) return;
    setShown(undefined);
    return board.register(panel);
  }, [enabled, board, panel]);
  useLayoutEffect(() => {
    if (!enabled) return;
    panel.wanted = wanted;
    if (wanted || panel.shown) board.schedule();
  }, [enabled, board, panel, wanted]);
  return { enabled, lift: enabled ? shown : undefined, accent: enabled && shown ? wanted : undefined };
}
