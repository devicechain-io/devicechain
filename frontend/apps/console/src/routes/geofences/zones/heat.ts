// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { DwellGridInput } from '@/lib/api/local-dwell';
import { formatDuration } from '@/lib/format';
import type { Placement } from '../box';
import { gridStep } from './view';
import type { Extent } from './zone';

/** The server's limits. */
export const MAX_DEVICES = 8;
const MAX_HOURS = 24;
const MAX_CELLS = 128;

export type HeatInput = DwellGridInput;
/** What is typed for the area: its bounds, height band and the side of a square. */
export type HeatArea = Record<keyof Extent | 'cell', string>;

/** The area to start from: around a stored shape, or the hundred metres around the origin. */
export function startingArea(extent?: Extent): HeatArea {
  if (!extent) return { minX: '-50', maxX: '50', minY: '-50', maxY: '50', minZ: '', maxZ: '', cell: '2' };
  const size = Math.max(extent.maxX - extent.minX, extent.maxY - extent.minY);
  const cell = gridStep(size) / 5;
  const exact = (v: number) => String(Number(v.toFixed(6)));
  // Whole squares around the shape; the rounding first drops what binary fractions add.
  const whole = (v: number, round: (v: number) => number) => exact(round(Number((v / cell).toFixed(6))) * cell);
  return {
    minX: whole(extent.minX, Math.floor), maxX: whole(extent.maxX, Math.ceil),
    minY: whole(extent.minY, Math.floor), maxY: whole(extent.maxY, Math.ceil),
    minZ: exact(extent.minZ), maxZ: exact(extent.maxZ), cell: exact(cell),
  };
}

/**
 * A distance in squares. One next to a whole number is that number: with squares of 0.1 m, 0.3 m is
 * 2.9999999999999996 of them in binary fractions. The server counts the same way.
 */
function inCells(distance: number, size: number): number {
  const q = distance / size;
  const whole = Math.round(q);
  return Math.abs(q - whole) <= 1e-9 * Math.max(1, Math.abs(whole)) ? whole : q;
}

/** The row or column of a place, as the server numbers them. Null outside the area. */
export function cellOf(value: number, lower: number, upper: number, size: number): number | null {
  if (!(value >= lower && value < upper)) return null;
  return Math.min(Math.floor(inCells(value - lower, size)), Math.ceil(inCells(upper - lower, size)) - 1);
}

export type HeatProblem = 'frame' | 'devices' | 'time' | 'area' | 'cells';

/** The question to ask, or the first thing missing from it. */
export function checkHeat({ devices, from, to, area, placement }: {
  devices: string[]; from: string; to: string; area: HeatArea; placement?: Placement;
}): { input: HeatInput; problem?: undefined } | { input?: undefined; problem: HeatProblem } {
  if (!placement) return { problem: 'frame' };
  if (devices.length === 0) return { problem: 'devices' };
  const [start, end] = [new Date(from), new Date(to)];
  const hours = (end.getTime() - start.getTime()) / 3_600_000;
  if (!(hours > 0 && hours <= MAX_HOURS)) return { problem: 'time' };
  const n = Object.fromEntries(Object.entries(area).map(([k, v]) => [k, v.trim() === '' ? NaN : Number(v)])) as Record<keyof HeatArea, number>;
  if (!(n.minX < n.maxX && n.minY < n.maxY && n.minZ < n.maxZ && n.cell > 0)) return { problem: 'area' };
  if (inCells(Math.max(n.maxX - n.minX, n.maxY - n.minY), n.cell) > MAX_CELLS) return { problem: 'cells' };
  const { latitude, longitude, elevationMeters, yawDegrees } = placement;
  return {
    input: {
      deviceTokens: devices,
      startTime: start.toISOString(),
      endTime: end.toISOString(),
      frame: { latitude, longitude, elevationMeters, yawDegrees },
      minX: n.minX, maxX: n.maxX, minY: n.minY, maxY: n.maxY,
      cellSize: n.cell,
      band: { minZ: n.minZ, maxZ: n.maxZ },
    },
  };
}

/** The steps of the colour scale: each reaches twice the time of the one before, up to the longest. */
export const HEAT_STEPS = 5;

/** The longest time of every step, shortest first. */
export const stepLimits = (longest: number) => Array.from({ length: HEAT_STEPS }, (_, i) => longest / 2 ** (HEAT_STEPS - 1 - i));

export const heatStep = (seconds: number, longest: number) => stepLimits(longest).findIndex((limit) => seconds <= limit);

/** The bounds of one square. The last row and column end at the area's edge. */
export function cellBounds(input: HeatInput, cell: { x: number; y: number }) {
  const { minX, maxX, minY, maxY, cellSize } = input;
  const edge = (from: number, index: number, end: number) => Number(Math.min(from + index * cellSize, end).toFixed(6));
  return {
    x0: edge(minX, cell.x, maxX), x1: edge(minX, cell.x + 1, maxX),
    y0: edge(minY, cell.y, maxY), y1: edge(minY, cell.y + 1, maxY),
  };
}

/** A step's limit in words. Below a minute it keeps its fractions, or two steps would read alike. */
export const heatLimit = (seconds: number, locale: string): string => seconds < 60
  ? new Intl.NumberFormat(locale, { style: 'unit', unit: 'second', unitDisplay: 'long', maximumSignificantDigits: 3 }).format(seconds)
  : formatDuration(Math.round(seconds));

/** Seconds in words. Null when they round to none, which is not the same as no time. */
export const heatTime = (seconds: number): string | null => formatDuration(Math.round(seconds)) || null;
