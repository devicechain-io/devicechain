// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { bucketSecondsFor, type MeasurementBucket, type WidgetDescriptor, type WidgetInstance } from '@devicechain/dashboards';
import { optBoolean, optString, primaryMeasurementName } from '@devicechain/widget-sdk';

export const BUCKET_STATS = ['avg', 'min', 'max', 'sum', 'count'] as const;
export type BucketStat = (typeof BUCKET_STATS)[number];
export const BUCKET_RESOLUTIONS = ['60', '300', '900', '3600', '21600', '86400'] as const;
export const BUCKET_RESOLUTION_LABELS = { '60': '1m', '300': '5m', '900': '15m', '3600': '1h', '21600': '6h', '86400': '1d' };

export function chartHistory(widget: WidgetInstance) {
  const stat = BUCKET_STATS.find((value) => value === optString(widget.options, 'bucketStatistic'));
  const resolution = BUCKET_RESOLUTIONS.find((value) => value === optString(widget.options, 'bucketResolution'));
  return { stat: stat ?? 'avg' as const, interval: resolution ? Number(resolution) : undefined, selected: stat !== undefined || resolution !== undefined };
}

export const TIME_SERIES_TYPES = ['line', 'bar', 'area'] as const;
export const TIME_SERIES_COMPARISONS = ['previousPeriod', 'dayAgo', 'weekAgo'] as const;
export type TimeSeriesComparison = (typeof TIME_SERIES_COMPARISONS)[number];

export function chartPresentation(widget: WidgetInstance) {
  const type = TIME_SERIES_TYPES.find((value) => value === optString(widget.options, 'seriesType'));
  const compare = TIME_SERIES_COMPARISONS.find((value) => value === optString(widget.options, 'compareTo'));
  return { type: type ?? 'line' as const, compare, bucketed: type === 'bar' || type === 'area' || compare !== undefined };
}

export function chartInterval(span: number, interval: number | undefined): number {
  // Preserve the chosen width, or request auto. The server enforces its row and bucket caps.
  return interval ?? bucketSecondsFor(span);
}

export function bucketValue(bucket: MeasurementBucket, stat: BucketStat): number | null {
  const value = bucket[stat];
  if (value == null || !Number.isFinite(value)) throw new Error(`Bucket is missing ${stat}`);
  return value;
}

export function comparesPeriods(descriptor: WidgetDescriptor, widget: WidgetInstance): boolean {
  return descriptor.options?.['previousPeriodDelta'] !== undefined && optBoolean(widget.options, 'previousPeriodDelta') === true;
}

export function wantsExactSeed(descriptor: WidgetDescriptor, widget: WidgetInstance): boolean {
  if (descriptor.options?.['exactSeed'] === undefined) return false;
  if (descriptor.channel === 'aggregate' && optString(widget.options, 'stat') !== 'last') return false;
  return optBoolean(widget.options, 'exactSeed') === true || comparesPeriods(descriptor, widget);
}

export function seedNames(descriptor: WidgetDescriptor, widget: WidgetInstance): readonly string[] {
  const name = descriptor.options?.['bucketStatistic'] ? undefined : primaryMeasurementName(widget);
  return name ? [name] : widget.datasource?.measurements ?? [];
}
