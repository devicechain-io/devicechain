// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { LocationHistory, LocationSample } from '@devicechain/dashboards';

import { longitudeNear } from './map-fleet';
import { placeable } from './map-geometry';

/** A stored position that can be drawn, with its time. */
export type TripFix = LocationSample & { latitude: number; longitude: number; at: number };

export interface Trip {
  fixes: TripFix[];
  /** The path as [longitude, latitude] lines, broken where the device was silent. */
  lines: Array<Array<[number, number]>>;
  /** Older positions of the range were left out. */
  truncated: boolean;
}

const LEAST_GAP_MS = 600_000;

/** The path of the fixes. Nothing is drawn across a silence: longer than ten minutes, and than six
 *  times the device's usual interval. */
export function buildTrip({ locations, truncated }: LocationHistory): Trip {
  const fixes = placeable(locations)
    .filter(({ latitude, longitude }) => Math.abs(latitude) <= 90 && Math.abs(longitude) <= 180)
    .map((fix) => ({ ...fix, at: Date.parse(fix.occurredTime!) }));
  const steps = fixes.slice(1).map(({ at }, i) => at - fixes[i]!.at).sort((a, b) => a - b);
  const gap = Math.max(LEAST_GAP_MS, 6 * (steps[Math.floor(steps.length / 2)] ?? 0));
  const lines: Trip['lines'] = [];
  let line: Array<[number, number]> = [];
  fixes.forEach((fix, i) => {
    const before = fixes[i - 1];
    if (!before || fix.at - before.at > gap) lines.push((line = []));
    // Beside the point before it, so a path over the date line does not cross the whole map.
    const last = line[line.length - 1];
    line.push([last ? longitudeNear(fix.longitude, last[0]) : fix.longitude, fix.latitude]);
  });
  return { fixes, lines: lines.filter(({ length }) => length > 1), truncated };
}

/** The fix at or before a time: where the device last said it was. Never a point between two fixes. */
export function fixAt(fixes: readonly TripFix[], at: number): TripFix | undefined {
  let low = 0;
  let high = fixes.length;
  while (low < high) {
    const middle = (low + high) >> 1;
    if (fixes[middle]!.at <= at) low = middle + 1;
    else high = middle;
  }
  return fixes[low - 1];
}
