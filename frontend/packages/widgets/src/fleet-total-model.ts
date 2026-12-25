// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What a fleet total asks, and what it may show of the answer, decided apart from the drawing:
// one figure, or the reason there is none. Nothing here turns a failed read, a refusal or an empty
// target into a number: a figure exists only for a total that was read and has a contributor.

import type { FleetLatest, FleetLatestRequest, FleetRefusalCode, FleetRetry, WidgetInstance } from '@devicechain/dashboards';
import { formatValue, optNumber, optString, primaryMeasurementName, viewerLocale } from '@devicechain/widget-sdk';

import { FLEET_STATS, type FleetStat } from './fleet-total-strings';

// A reading older than this is "stale" in the card's coverage. An hour: a device that has not
// reported for an hour is not part of "the latest total" for most plants, and an author can set it.
export const DEFAULT_FLEET_MAX_AGE_SECONDS = 3600;
export const MIN_FLEET_MAX_AGE_SECONDS = 60;
export const MAX_FLEET_MAX_AGE_SECONDS = 604800;

// The question a card asks, or null while it is not set up (no target, no measurement).
export function fleetRequest(widget: WidgetInstance): FleetLatestRequest | null {
  const ds = widget.datasource;
  if (ds?.kind !== 'fleet') return null;
  const { kind, token } = ds.target;
  if ((kind !== 'group' && kind !== 'deviceType' && kind !== 'customer') || !token) return null;
  const name = primaryMeasurementName(widget);
  if (!name) return null;
  const set = optNumber(widget.options, 'fleetMaxAgeSeconds');
  const maxAgeSeconds =
    set === undefined ? DEFAULT_FLEET_MAX_AGE_SECONDS : Math.min(MAX_FLEET_MAX_AGE_SECONDS, Math.max(MIN_FLEET_MAX_AGE_SECONDS, Math.round(set)));
  return { target: { kind, token }, name, maxAgeSeconds };
}

// The statistic a card is set to, or undefined when it is not one a fleet has (a hand-edited
// 'last' is one device's latest reading). Unset is the sum: a fleet total is most often a total.
export function fleetStat(widget: WidgetInstance): FleetStat | undefined {
  const set = optString(widget.options, 'stat');
  if (set === undefined || set === '') return 'sum';
  return FLEET_STATS.find((s) => s === set);
}

export type FleetCardState =
  | { status: 'loading' }
  // The total, read at `readAt` (ms). `refreshFailed` is set while the NEXT read failed in a way
  // that may pass: the last total stays, and says it could not be refreshed.
  | { status: 'ready'; value: FleetLatest; readAt: number; refreshFailed?: { code: FleetRefusalCode; retry: FleetRetry } }
  | { status: 'failed'; code: FleetRefusalCode; retry: FleetRetry }
  // The data source has no way to read a fleet.
  | { status: 'unsupported' };

export type FleetFigure =
  // `unit` is the server's, as it came: a total is never relabelled with a unit of the author's, and a
  // count of devices has none.
  | { kind: 'value'; value: number; unit: string | null }
  | { kind: 'empty'; reason: 'noDevices' | 'noData' };

// The figure of one statistic. Nothing contributing is "no data" (or "no devices"), never zero: a
// count of zero devices reporting is information the coverage line gives, not a figure to colour.
export function fleetFigure(value: FleetLatest, stat: FleetStat): FleetFigure {
  if (value.coverage.visibleMembers === 0) return { kind: 'empty', reason: 'noDevices' };
  if (value.coverage.contributing === 0) return { kind: 'empty', reason: 'noData' };
  const v = stat === 'sum' ? value.sum : stat === 'avg' ? value.average : stat === 'min' ? value.min : stat === 'max' ? value.max : value.count;
  // A total the server computed but did not send is a missing figure, not a zero.
  if (v === null || !Number.isFinite(v)) return { kind: 'empty', reason: 'noData' };
  return { kind: 'value', value: v, unit: stat === 'count' ? null : value.unit };
}

export const isCompleteCoverage = (c: FleetLatest['coverage']): boolean => c.stale === 0 && c.missing === 0;

// A figure in the viewer's own digit grouping and decimal mark ("1,234,567.5", "1.234.567,5"): a long
// total is read in groups, not as one run of digits. A set precision is the number of decimals; unset,
// the figure is rounded as every readout is (formatValue) and then grouped.
export function formatFleetFigure(value: number, precision: number | undefined, locale: string | undefined = viewerLocale()): string {
  const places = precision === undefined ? undefined : Math.min(20, Math.max(0, Math.trunc(precision)));
  try {
    const format =
      places === undefined
        ? new Intl.NumberFormat(locale, { maximumFractionDigits: 20 })
        : new Intl.NumberFormat(locale, { minimumFractionDigits: places, maximumFractionDigits: places });
    return format.format(places === undefined ? Number(formatValue(value)) : value);
  } catch {
    // An unusable locale tag: the ungrouped figure is still the right figure.
    return formatValue(value, places);
  }
}
