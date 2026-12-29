// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, useState } from 'react';

/** The square of the plan on show: its centre and the length of a side, in metres. */
export interface View {
  x: number;
  y: number;
  span: number;
}

const EMPTY_VIEW: View = { x: 0, y: 0, span: 40 };

/** The view that shows every point with room around it. */
export function fitView(points: readonly { x: number; y: number }[], margin = 0): View {
  if (points.length === 0) return EMPTY_VIEW;
  const [xs, ys] = [points.map((p) => p.x), points.map((p) => p.y)];
  const [west, east, south, north] = [Math.min(...xs), Math.max(...xs), Math.min(...ys), Math.max(...ys)];
  const size = Math.max(east - west, north - south) + 2 * margin;
  return { x: (west + east) / 2, y: (south + north) / 2, span: size > 0 ? size * 1.3 : EMPTY_VIEW.span };
}

export const inView = (view: View, p: { x: number; y: number }) =>
  Math.abs(p.x - view.x) <= view.span / 2 && Math.abs(p.y - view.y) <= view.span / 2;

/** Where a pointer is on a plan that fills its element, in metres. */
export function toMetres(view: View, box: Pick<DOMRect, 'left' | 'top' | 'width' | 'height'>, at: { clientX: number; clientY: number }) {
  return {
    x: view.x + ((at.clientX - box.left) / box.width - 0.5) * view.span,
    y: view.y - ((at.clientY - box.top) / box.height - 0.5) * view.span,
  };
}

/** The distance between grid lines: 1, 2 or 5 times a power of ten, about six to a side. */
export function gridStep(span: number): number {
  const power = 10 ** Math.floor(Math.log10(span / 6));
  const rest = span / 6 / power;
  return power * (rest > 5 ? 10 : rest > 2 ? 5 : rest > 1 ? 2 : 1);
}

const UNMEASURED = 480;

/** The drawn width of an element in pixels, so that text in a scaled drawing keeps its size. */
export function useWidth<T extends Element>() {
  const ref = useRef<T>(null);
  const [width, setWidth] = useState(UNMEASURED);
  useEffect(() => {
    if (!ref.current || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(([entry]) => setWidth(entry.contentRect.width || UNMEASURED));
    observer.observe(ref.current);
    return () => observer.disconnect();
  }, []);
  return [ref, width] as const;
}
