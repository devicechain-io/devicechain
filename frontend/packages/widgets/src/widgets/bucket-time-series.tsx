// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Tooltip } from '../controls/tooltip';
import { Disclosure } from '../controls/disclosure';
import { Slider } from '../controls/slider';
import { useContext, useState } from 'react';

import { DEFAULT_TIME_RANGE_SECONDS, isValidSpanSeconds, spanLabel, type WidgetInstance } from '@devicechain/dashboards';
import {
  bandAt, css, fontVar, formatDateTime, formatValue, optBoolean, optNumber, optString, optThresholds,
  spaceVar, useWidgetScale, useWidgetTimeRange, useWidgetTimeZone, viewerLocale, WidgetFrame,
} from '@devicechain/widget-sdk';
import { errorCode } from '@devicechain/client';

import { aggregateStrings } from '../aggregate-strings';
import { chartHistory, chartInterval, chartPresentation } from '../reading-options';
import { PERIOD_TIMEOUT, useChartPeriods, useMetricNames, type ChartPeriod } from '../chart-period-feed';
import { WidgetDataSourceContext } from '../widget-data-source';
import { periodChartStrings } from './period-chart-strings';
import { DAY_MS, pastDaysBand, usePastDays, type PastBand } from '../past-days-feed';
import { isPartialBucket, PeriodPlot, periodSeries } from './period-plot';

export function BucketTimeSeries({ widget }: { widget: WidgetInstance }) {
  const hub = useContext(WidgetDataSourceContext);
  const ds = widget.datasource;
  const words = periodChartStrings();
  const title = optString(widget.options, 'title');
  if (!hub || ds?.kind !== 'device' || optString(widget.options, 'groupBy') === 'device') {
    return <WidgetFrame title={title}><div role="status">{words.oneDevice}</div></WidgetFrame>;
  }
  return <DevicePeriods widget={widget} hub={hub} ds={ds} />;
}

function DevicePeriods({ widget, hub, ds }: {
  widget: WidgetInstance;
  hub: Parameters<typeof useChartPeriods>[0];
  ds: Parameters<typeof useChartPeriods>[1];
}) {
  const range = useWidgetTimeRange();
  const zone = useWidgetTimeZone();
  const boardSpan = range?.spanSeconds ?? DEFAULT_TIME_RANGE_SECONDS;
  const pinned = optNumber(widget.options, 'windowSeconds');
  const span = isValidSpanSeconds(pinned) ? pinned : boardSpan;
  const { type, compare, pastDays } = chartPresentation(widget);
  const spec = chartHistory(widget);
  const interval = chartInterval(span, spec.interval);
  const wanted = compare === 'previousPeriod' ? boardSpan * 1000
    : compare === 'dayAgo' ? DAY_MS : compare === 'weekAgo' ? 7 * DAY_MS : undefined;
  // An earlier bucket lines up with a current one only when the shift is a whole number of
  // buckets. Daylight-saving days (23 or 25 hours) fail this for daily buckets: refuse the
  // overlay rather than draw buckets that cover different hours.
  const misaligned = wanted !== undefined && wanted % (interval * 1000) !== 0;
  const overlaps = wanted !== undefined && wanted < span * 1000;
  const shift = misaligned || overlaps ? undefined : wanted;
  const periods = useChartPeriods(hub, ds, span, range?.paused ? range.pausedAt : undefined, interval, spec.stat, shift);
  // A longer range would hold some of the days it is compared with.
  const pastRefused = pastDays === undefined ? undefined : span * 1000 > DAY_MS ? 'pastSpan' : ds.measurements.length !== 1 ? 'pastOne' : undefined;
  const past = usePastDays(hub, ds, periods?.[0], interval, spec.stat, pastRefused ? undefined : pastDays);
  const metricNames = useMetricNames(hub, ds.deviceToken);
  const title = optString(widget.options, 'title');
  const unit = spec.stat === 'count' ? undefined : optString(widget.options, 'unit');
  const precision = spec.stat === 'count' ? 0 : optNumber(widget.options, 'precision');
  const thresholds = spec.stat === 'count' ? [] : optThresholds(widget.options, 'thresholds');
  const words = periodChartStrings();
  const aggregate = aggregateStrings();
  const iso = (at: number) => new Date(at).toISOString();
  const date = (at: number) => formatDateTime(iso(at), zone);
  const statistic = `${aggregate.stats[spec.stat]} · ${spanLabel(interval)}`;
  const names = ds.measurements.length ? ds.measurements : [...new Set(periods?.flatMap(({ read }) =>
    read.status === 'ready' ? read.samples.map((sample) => sample.name) : []))];
  const displayNames = new Map(metricNames);
  for (const period of periods ?? []) {
    if (period.read.status !== 'ready') continue;
    for (const sample of period.read.samples) {
      const displayName = sample.displayName?.trim();
      if (displayName && !displayNames.has(sample.name)) displayNames.set(sample.name, displayName);
    }
  }
  const grouped = periods?.map((period, i) => {
    const label = i === 0 ? words.current : words.earlier;
    const series = periodSeries(period, names, interval, label, displayNames);
    const status = periodStatus(period, series, words);
    return { period, label, series, status, dates: `${date(period.from)} – ${date(period.to)}` };
  });
  const series = grouped?.flatMap((entry) => entry.series) ?? [];
  const current = grouped?.[0];
  const [currentSeries] = series;
  const band = past && currentSeries && pastDaysBand(currentSeries, past);
  const canPlot = current?.period.read.status === 'ready' && series.some((s) => s.samples.length > 0);
  const pastNotes = pastDays === undefined || (current && !canPlot) ? [] : pastRefused ? [words[pastRefused]] : !band ? [words.pastLoading] : [
    band.used < 2 ? words.pastShort(pastDays) : words.pastRange(band.used, pastDays),
    ...(band.failed ? [words.pastFailed(band.failed)] : []),
  ];
  const ignored = optBoolean(widget.options, 'markAlarms') || optBoolean(widget.options, 'markCommands') || optBoolean(widget.options, 'markNotes') ||
    optBoolean(widget.options, 'timeBrush') || optBoolean(widget.options, 'exactSeed');
  const value = (n: number) => `${formatValue(n, precision)}${unit ? ` ${unit}` : ''}`;
  const bucketValue = (n: number) => {
    const band = bandAt(thresholds, n);
    return band ? `${value(n)} · ${band.label ?? words.levels[band.level]}` : value(n);
  };

  // Include one status row per incomplete period, including failed/capped reads. The wallboard
  // uses these same rows, so a partial snapshot carries its explanation with it.
  const exportRows = () => import('../export-rows').then(({ samplesExport }) => {
    const name = (label: string, period: ChartPeriod) => `${label} · ${iso(period.from)} – ${iso(period.to)} · ${words.wholeMinutes}`;
    const table = samplesExport({
      subject: title ?? ds.deviceToken,
      samples: canPlot ? series.flatMap((s) => s.samples.map((sample) => ({
        ...sample,
        name: `${sample.name} · ${name(s.label, s.period)}${isPartialBucket(s, Date.parse(sample.occurredTime!)) ? ` · ${words.clipped}` : ''}`,
      }))).concat([...(band?.buckets.values() ?? [])].flatMap(({ start, low, high }) => ([['low', low], ['high', high]] as const).map(([edge, at]) => ({
        ...currentSeries!.samples[0]!, id: `${edge}-${start}`, occurredTime: iso(start), value: at, name: `${currentSeries!.metric} · ${words.pastDays} · ${words[edge]}`,
      })))) : [],
      unit, precision, statistic: spec.stat, seriesIs: 'measurement',
      spanSeconds: current ? (current.period.to - current.period.from) / 1000 : undefined,
    });
    const notices = grouped?.flatMap(({ period, label, status }) =>
      status ? [[iso(period.from), name(label, period), null, status]] : []) ??
      [[null, words.current, null, aggregate.loading]];
    return { ...table, rows: [...table.rows, ...notices, ...pastNotes.map((note) => [null, words.pastDays, null, note])] };
  });

  return (
    <WidgetFrame title={title} flush exportRows={grouped ? exportRows : undefined} boardExportRows={exportRows}>
      <div style={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
        {canPlot && (
          <div style={{ flex: 1, minHeight: 0 }}>
            <PeriodPlot series={series} band={band} current={current.period} type={type} interval={interval}
              date={date} value={value} unit={unit} precision={precision} thresholds={thresholds}
              min={optNumber(widget.options, 'min')} max={optNumber(widget.options, 'max')} />
          </div>
        )}
        <div style={{
          maxHeight: canPlot ? '48%' : '100%', overflow: 'auto', overflowWrap: 'anywhere',
          padding: spaceVar(2), fontSize: fontVar('sm'), color: css('foreground'),
        }}>
          <PeriodSummary statistic={statistic} grouped={grouped} interval={interval} zone={zone} />
          <div>{words.wholeMinutes}</div>
          {ignored && <div role="status">{words.historyOnly}</div>}
          {pastNotes.map((note) => <div role="status" key={note}>{note}</div>)}
          {misaligned && <div role="status">{words.misaligned}</div>}
          {overlaps && <div role="status">{words.overlaps}</div>}
          {canPlot && series.some((s) => s.samples.some((x) => isPartialBucket(s, Date.parse(x.occurredTime!)))) &&
            <div role="status">{words.clippedNote}</div>}
          {!grouped && <div role="status">{aggregate.loading}</div>}
          {grouped?.map(({ label, status }) => status && (
            <div role="status" key={label}><strong>{label}</strong>{' · '}<span>{status}</span></div>
          ))}
          {canPlot && <BucketValues key={JSON.stringify([ds, interval, names, compare])} series={series} band={band} date={date} value={bucketValue} />}
        </div>
      </div>
    </WidgetFrame>
  );
}

function PeriodSummary({ statistic, grouped, interval, zone }: {
  statistic: string;
  grouped: readonly { label: string; dates: string; period: ChartPeriod }[] | undefined;
  interval: number;
  zone: string | undefined;
}) {
  const words = periodChartStrings();
  const wide = useWidgetScale().size.width >= 580;
  const locale = viewerLocale();
  const day = new Intl.DateTimeFormat(locale, { timeZone: zone, month: 'short', day: 'numeric' });
  const sameDay = grouped?.every(({ period }) => day.format(period.from) === day.format(grouped[0].period.from));
  const time = interval < DAY_MS / 1000 && (wide || sameDay);
  const format = (time ? new Intl.DateTimeFormat(locale, {
    timeZone: zone, hour: 'numeric', minute: '2-digit', ...(wide && { month: 'short', day: 'numeric' }),
  }) : day) as Intl.DateTimeFormat & { formatRange?(from: number, to: number): string };
  const compact = ({ from, to }: ChartPeriod) => (wide ? format.formatRange?.(from, to) : undefined) ?? format.format(from);

  return (
    <Tooltip text={[statistic, ...(grouped?.map(({ label, dates }) => `${label} · ${dates}`) ?? [])].join(' | ')}><div
      data-period-summary=""
      style={{ whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}
    >
      {statistic}
      {grouped && <span role="list" aria-label={words.periods}>
        {grouped.map(({ label, dates, period }, i) => (
          <span role="listitem" key={label} aria-label={`${label} · ${dates}`}>
            <span aria-hidden="true">{' | '}{i === 0 ? words.currentShort : words.earlierShort} {compact(period)}</span>
          </span>
        ))}
      </span>}
    </div></Tooltip>
  );
}

function periodStatus(
  period: ChartPeriod, series: ReturnType<typeof periodSeries>, words: ReturnType<typeof periodChartStrings>,
): string | undefined {
  const { read } = period;
  if (read.status === 'failed') {
    if (read.error instanceof Error && read.error.message === PERIOD_TIMEOUT) return words.stalled;
    return errorCode(read.error) === 'LIMIT_EXCEEDED' ? words.capped : words.failed;
  }
  if (read.status === 'unavailable') return words.unsupported;
  if (read.status !== 'ready') return aggregateStrings().loading;
  if (read.samples.length === 0) return words.missing;
  if (series.some((s) => s.samples.length < s.count)) return words.partial;
  return undefined;
}

function BucketValues({ series, band, date, value }: {
  series: ReturnType<typeof periodSeries>;
  band?: PastBand;
  date: (at: number) => string;
  value: (n: number) => string;
}) {
  const words = periodChartStrings();
  return (
    <Disclosure label={words.values}>
      {series.map((s, i) => <SeriesValues key={s.name} entry={s} band={i === 0 ? band : undefined} date={date} value={value} />)}
    </Disclosure>
  );
}

function SeriesValues({ entry, band, date, value }: {
  entry: ReturnType<typeof periodSeries>[number];
  band?: PastBand;
  date: (at: number) => string;
  value: (n: number) => string;
}) {
  const words = periodChartStrings();
  const [index, setIndex] = useState(0);
  const position = Math.min(index, entry.count - 1);
  const at = entry.first + position * entry.width;
  const sample = entry.samples.find((s) => Date.parse(s.occurredTime ?? '') === at);
  const past = band?.buckets.get(at);
  const detail = `${date(at)} · ${sample?.value == null ? words.noReading : value(sample.value)}${
    sample?.value != null && isPartialBucket(entry, at) ? ` · ${words.clipped}` : ''}${past ? ` · ${words.pastDays} ${value(past.low)} – ${value(past.high)}` : ''}`;
  return (
    <Disclosure label={`${entry.label} · ${entry.displayName ?? entry.metric}`} tip={entry.metric}>
      <label style={{ display: 'flex', flexWrap: 'wrap', gap: spaceVar(1) }}>
        {words.bucket}
        <Slider min={0} max={entry.count - 1} value={position} aria-label={words.bucket} aria-valuetext={detail}
          onValueChange={setIndex} />
        <span>{detail}</span>
      </label>
    </Disclosure>
  );
}
