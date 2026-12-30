// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ReactNode, SVGProps } from 'react';
import { formatExactNumber } from '@/lib/format';
import { gridStep, useWidth, type View } from './view';

function lines(from: number, to: number, step: number): number[] {
  const first = Math.ceil(from / step);
  return Array.from({ length: Math.max(0, Math.floor(to / step) - first + 1) }, (_, i) => Number(((first + i) * step).toPrecision(12)));
}

/**
 * A square plan in the metres of a local frame, x to the right and y up. Everything on it is placed
 * in metres with y negated; `px` is one screen pixel in metres, for what must not grow with the scale.
 */
export function PlanFrame({ view, children, ...svg }: {
  view: View;
  children: (px: number) => ReactNode;
} & Omit<SVGProps<SVGSVGElement>, 'children' | 'ref'>) {
  const [ref, width] = useWidth<SVGSVGElement>();
  const px = view.span / width;
  const [left, top] = [view.x - view.span / 2, -view.y - view.span / 2];
  const step = gridStep(view.span);
  const label = { fontSize: 11 * px, className: 'fill-muted-foreground tabular-nums' };
  return (
    <svg
      ref={ref}
      viewBox={`${left} ${top} ${view.span} ${view.span}`}
      className="aspect-square w-full max-w-xl rounded-md border bg-card select-none"
      {...svg}
    >
      <g aria-hidden>
        {lines(left, left + view.span, step).map((x) => (
          <g key={`x${x}`}>
            <line x1={x} x2={x} y1={top} y2={top + view.span} vectorEffect="non-scaling-stroke" className={x === 0 ? 'stroke-muted-foreground' : 'stroke-border'} />
            {x > left + 30 * px && <text {...label} x={x + 3 * px} y={top + view.span - 5 * px}>{formatExactNumber(x)}</text>}
          </g>
        ))}
        {lines(-top - view.span, -top, step).map((y) => (
          <g key={`y${y}`}>
            <line x1={left} x2={left + view.span} y1={-y} y2={-y} vectorEffect="non-scaling-stroke" className={y === 0 ? 'stroke-muted-foreground' : 'stroke-border'} />
            {-y < top + view.span - 20 * px && <text {...label} x={left + 4 * px} y={-y - 3 * px}>{formatExactNumber(y)}</text>}
          </g>
        ))}
      </g>
      {children(px)}
    </svg>
  );
}
