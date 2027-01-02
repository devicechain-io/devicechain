// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cn } from '@/lib/utils';
import type { SeenDevice } from './reported';

/** The reported horizontal error is a radius in metres. Only the line widths stay fixed on screen. */
export function ReportedAccuracy({ device, left, top, pixelsPerMetre }: {
  device: SeenDevice;
  left: number;
  top: number;
  pixelsPerMetre: number;
}) {
  if (device.old || device.accuracy === null) return null;
  const radius = device.accuracy * pixelsPerMetre;
  if (!Number.isFinite(radius) || radius <= 0 || !Number.isFinite(left) || !Number.isFinite(top)) return null;

  // A contrasting edge keeps the dashes legible over a floor picture as well as a plain room.
  const circle = { cx: left, cy: top, r: radius };
  return (
    <g data-accuracy={device.token} pointerEvents="none" fill="none" className="forced-colors:forced-color-adjust-none">
      <circle {...circle} strokeWidth={4} className="stroke-card forced-colors:stroke-[Canvas]" />
      <circle {...circle} strokeWidth={2} strokeDasharray="5 3" className="stroke-foreground forced-colors:stroke-[CanvasText]" />
    </g>
  );
}

/** A dashed diamond with a number: never the round or square mark of a device that was placed by hand. */
export function ReportedMark({ number, old }: { number: number; old: boolean }) {
  return (
    <span aria-hidden data-reported-mark={old ? 'old' : 'fresh'} className="relative inline-flex size-7 shrink-0 items-center justify-center text-[10px] font-bold leading-none text-foreground">
      <span className={cn('absolute size-5 rotate-45 border-2 bg-card', old ? 'border-dotted border-muted-foreground' : 'border-dashed border-primary')} />
      <span className="relative">{number}</span>
    </span>
  );
}
