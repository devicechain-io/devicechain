// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { MeasurementSample } from '@devicechain/dashboards';
import { useWidgetScale, useWidgetTimeZone, type Threshold } from '@devicechain/widget-sdk';
import { buildLineOption, EChart, useChartTheme } from '@devicechain/widget-sdk/echarts';

import type { ChartPeriod } from '../chart-period-feed';
import type { PastBand } from '../past-days-feed';
import { periodChartStrings } from './period-chart-strings';

export function periodSeries(
  period: ChartPeriod, names: readonly string[], interval: number, label: string, displayNames: ReadonlyMap<string, string>,
) {
  const width = interval * 1000;
  const all = period.read.status === 'ready' ? period.read.samples : [];
  const byName = new Map<string, MeasurementSample[]>();
  for (const sample of all) {
    const entries = byName.get(sample.name);
    if (entries) entries.push(sample);
    else byName.set(sample.name, [sample]);
  }
  return names.map((name, color) => {
    const samples = (byName.get(name) ?? []).sort((a, b) => Date.parse(a.occurredTime!) - Date.parse(b.occurredTime!));
    // Use a returned bucket to recover the source's grid phase. All buckets in
    // a period have the same width, including any bounded first and last buckets.
    const anchor = Date.parse((samples[0] ?? all[0])?.occurredTime ?? '') || 0;
    const first = anchor + Math.floor((period.from - anchor) / width) * width;
    const count = Math.ceil((period.to - first) / width);
    const displayName = displayNames.get(name);
    return { name: `${label} · ${name}`, metric: name, displayName, label, samples, width, first, count, period, color };
  });
}

type Series = ReturnType<typeof periodSeries>[number];
type Point = [position: number, value: number | null, actualStart: number, partial: boolean];

// A bucket the window cuts holds only part of a bucket's readings: its value is not a complete
// sum, average or count, and must never be read as one.
export function isPartialBucket(series: Pick<Series, 'period' | 'width'>, start: number): boolean {
  return start < series.period.from || start + series.width > series.period.to;
}

function points(series: Series, gaps: boolean): Point[] {
  const { period, width } = series;
  const result: Point[] = [];
  let previous: number | undefined;
  for (const sample of series.samples) {
    const start = Date.parse(sample.occurredTime!);
    if (gaps && previous !== undefined && start - previous > width) {
      const missing = previous + width;
      result.push([missing + width / 2 + period.shift, null, missing, false]);
    }
    const center = (Math.max(start, period.from) + Math.min(start + width, period.to)) / 2;
    result.push([center + period.shift, sample.value, start, isPartialBucket(series, start)]);
    previous = start;
  }
  return result;
}

// The band is two stacked lines with no stroke: its low edge, and the height above it. A bucket without a
// range breaks it.
function bandSeries(band: PastBand, { first, count, width, period }: Series, color: string) {
  const edge = (of: (bucket: { low: number; high: number }) => number) => Array.from({ length: count }, (_, i) => {
    const start = first + i * width;
    const bucket = band.buckets.get(start);
    return [(Math.max(start, period.from) + Math.min(start + width, period.to)) / 2, bucket ? of(bucket) : null, start];
  });
  const line = {
    type: 'line', stack: 'past-days', stackStrategy: 'all', symbol: 'none', silent: true, z: 1, encode: { x: 0, y: 1 }, lineStyle: { opacity: 0 },
  };
  return [
    { ...line, name: 'past-days-low', data: edge(({ low }) => low) },
    { ...line, name: 'past-days-high', data: edge(({ low, high }) => high - low), areaStyle: { color, opacity: 0.22 } },
  ];
}

export function PeriodPlot({ series, band, current, type, interval, date, value, unit, precision, thresholds, min, max }: {
  series: Series[];
  band?: PastBand;
  current: ChartPeriod;
  type: 'line' | 'bar' | 'area';
  interval: number;
  date: (at: number) => string;
  value: (n: number) => string;
  unit?: string;
  precision?: number;
  thresholds: readonly Threshold[];
  min?: number;
  max?: number;
}) {
  const words = periodChartStrings();
  const theme = useChartTheme();
  const { size, scale } = useWidgetScale();
  const timeZone = useWidgetTimeZone();
  const ticks = new Intl.DateTimeFormat(undefined, {
    timeZone, month: 'short', day: 'numeric',
    ...(interval < 86_400 ? { hour: 'numeric', minute: '2-digit' } : {}),
  });
  const plotted = series.filter((s) => s.samples.length > 0);
  const base = buildLineOption([], theme, {
    measurements: plotted.map((s) => s.name), scale, unit, precision, thresholds, min, max,
    legendLabels: Object.fromEntries(plotted.map((s) => [s.name, `${s.label} · ${s.displayName ?? s.metric}`])),
  }, size);
  const baseSeries = base.series as object[];
  const xAxis = base.xAxis as { axisLabel?: object };
  const bar = type === 'bar';
  const bucketCount = Math.ceil((current.to - current.from) / (interval * 1000));
  const barsAtTime = plotted.length;
  const barWidth = Math.max(1, Math.floor((size?.width || 240) * 0.65 / (bucketCount * Math.max(1, barsAtTime))));
  const option = {
    ...base,
    legend: base.legend && { ...base.legend, selectedMode: false },
    xAxis: {
      ...xAxis, min: current.from, max: current.to,
      axisLabel: { ...xAxis.axisLabel, formatter: (at: number) => ticks.format(at) },
    },
    series: [...plotted.map((s, i) => {
      const color = theme.series[s.color % theme.series.length];
      const earlier = s.period.shift !== 0;
      return {
        ...baseSeries[i],
        type: bar ? 'bar' : 'line',
        data: points(s, !bar).map((point) => (point[3] ? {
          value: point, itemStyle: { color, opacity: 0.4, borderColor: color, borderType: 'dotted', borderWidth: 1 },
        } : point)),
        encode: { x: 0, y: 1 },
        itemStyle: { color, opacity: earlier ? 0.42 : 1, borderColor: color, borderType: earlier ? 'dashed' : 'solid' },
        ...(bar ? { barMaxWidth: barWidth, barMinHeight: 2 } : {
          lineStyle: { color, type: earlier ? 'dashed' : 'solid' },
          showSymbol: true, symbol: earlier ? 'diamond' : 'circle', symbolSize: 4,
          ...(type === 'area' ? { areaStyle: { color, opacity: earlier ? 0.1 : 0.22 } } : {}),
        }),
      };
    }), ...(band && series[0] ? bandSeries(band, series[0], theme.mutedForeground) : [])],
    tooltip: {
      trigger: 'axis',
      renderMode: 'richText',
      confine: true,
      formatter: (rows: Array<{ seriesIndex: number; value: Point }>) => rows.flatMap((row) => {
        const s = plotted[row.seriesIndex];
        if (!s) {
          const bucket = row.seriesIndex === plotted.length ? band?.buckets.get(row.value[2]) : undefined;
          return bucket ? `${words.pastDays} · ${value(bucket.low)} – ${value(bucket.high)}` : [];
        }
        const label = s.displayName ? `${s.label} · ${s.displayName} (${s.metric})` : s.name;
        const name = label.replace(/\{/g, '｛').replace(/\}/g, '｝');
        const [, number, actual, partial] = row.value;
        return `${name} · ${date(actual)} · ${number === null ? words.noReading : value(number)}${partial ? ` · ${words.clipped}` : ''}`;
      }).join('\n'),
    },
  };
  return <EChart option={option} exportImage={false} />;
}
