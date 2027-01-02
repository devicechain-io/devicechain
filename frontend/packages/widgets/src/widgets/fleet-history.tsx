// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useContext } from 'react';
import type { FleetHistory, FleetHistoryRequest, WidgetDataSource } from '@devicechain/dashboards';
import {
  fontVar, formatDateTime, formatValue, optNumber, optString, useWidgetScale, useWidgetTimeZone,
  viewerLocale, WidgetFrame, type WidgetProps,
} from '@devicechain/widget-sdk';
import { buildLineOption, EChart, useChartTheme } from '@devicechain/widget-sdk/echarts';

import { coverageLine, fleetTotalStrings, FLEET_STATS, type FleetStat } from '../fleet-total-strings';
import { inLanguage } from '../in-language';
import { useViewer } from '../use-viewer';
import { WidgetDataSourceContext } from '../widget-data-source';
import { distributionStrings } from './distribution-strings';
import { HISTORY_WORDS } from './fleet-history-strings';
import { useSnapshot, useSnapshotRange } from './snapshot-read';

type Point = FleetHistory['points'][number];
type Reader = NonNullable<WidgetDataSource['readFleetHistory']>;
type Settings = Omit<FleetHistoryRequest, 'from' | 'to'> & { stat: FleetStat };

const say = (text: string) => <p role="status" style={{ fontSize: fontVar('sm') }}>{text}</p>;

export function FleetHistoryChart({ widget }: WidgetProps<null>) {
  const hub = useContext(WidgetDataSourceContext);
  const groupToken = optString(widget.options, 'groupToken');
  const name = optString(widget.options, 'measurement');
  const unit = optString(widget.options, 'unit');
  const choice = optString(widget.options, 'stat');
  const stat = FLEET_STATS.find((value) => value === choice);
  const intervalSeconds = Number(optString(widget.options, 'interval'));
  const maxAgeSeconds = optNumber(widget.options, 'maxAgeSeconds');
  const viewer = useViewer(hub, JSON.stringify([groupToken, name, unit, stat, intervalSeconds, maxAgeSeconds]));
  const words = inLanguage(HISTORY_WORDS);
  const settings = groupToken && name && unit && name.trim() && unit.trim() && stat &&
    maxAgeSeconds && Number.isInteger(maxAgeSeconds) && maxAgeSeconds > 0 && maxAgeSeconds <= 900 &&
    [60, 300, 900, 3600].includes(intervalSeconds)
    ? { groupToken, name, unit, stat, intervalSeconds, maxAgeSeconds } : undefined;
  return (
    <WidgetFrame title={optString(widget.options, 'title') || name}>
      {!hub?.readFleetHistory || !hub.fleetSession ? say(words.off)
        : !settings ? say(words.choose)
        : <History key={viewer} source={hub} readSeries={hub.readFleetHistory.bind(hub)} settings={settings} />}
    </WidgetFrame>
  );
}

function History({ source, readSeries, settings }: { source: WidgetDataSource; readSeries: Reader; settings: Settings }) {
  const range = useSnapshotRange();
  const { stat, ...request } = settings;
  const step = request.intervalSeconds * 1000;
  const ticks = Math.floor(range.span / request.intervalSeconds);
  const words = inLanguage(HISTORY_WORDS);
  const labels = distributionStrings(viewerLocale());
  // A full day plus alignment would cross the server's rolling retention boundary.
  const ready = ticks > 0 && ticks <= 120 && range.span <= 86400;
  const read = useSnapshot<FleetHistory | null | 'range'>(source, JSON.stringify(request), ready, range, (at) => {
    const end = Math.floor(at / step) * step;
    // At the 24-hour boundary, start on the first retained grid line.
    const now = range.pausedAt === undefined ? at : (source.now?.() ?? Date.now());
    const earliest = Math.ceil((now - 86400000 + 1000) / step) * step;
    const start = range.pausedAt === undefined ? Math.max(end - ticks * step, earliest) : end - ticks * step;
    if (start >= end || end > now || start < earliest) return Promise.resolve('range' as const);
    return readSeries({ ...request, from: new Date(start).toISOString(), to: new Date(end).toISOString() });
  });
  if (!ready) return say(words.range);
  if (read.status !== 'ready') return say(read.status === 'forbidden' ? words.off : labels[read.status]);
  if (read.value === 'range') return say(words.range);
  if (!read.value) return say(words.off);
  if (read.value.emptyGroup) return say(words.empty + (read.stale ? ' · ' + words.stale : ''));
  return <HistoryPlot history={read.value} stat={stat} unit={settings.unit} stale={read.stale} />;
}

export function historyLine(points: Point[], stat: FleetStat) {
  return {
    type: 'line' as const,
    connectNulls: false,
    // Hovering redraws an emphasised series without its line, leaving loose dots.
    emphasis: { disabled: true },
    showSymbol: true,
    showAllSymbol: true as const,
    data: points.map((point) => ({
      value: [Date.parse(point.at), point.count === 0 ? null : stat === 'count' ? point.count : point.statistics?.[stat] ?? null],
      symbol: point.partial ? 'diamond' : 'circle',
      symbolSize: point.partial ? 9 : 4,
    })),
  };
}

export function historyCoverage(point: Point) {
  const words = fleetTotalStrings();
  return coverageLine(words, {
    contributing: point.count, visibleMembers: point.expected, stale: point.stale, missing: point.missing,
  });
}

function HistoryPlot({ history, stat, unit, stale }: { history: FleetHistory; stat: FleetStat; unit: string; stale: boolean }) {
  const zone = useWidgetTimeZone();
  const theme = useChartTheme();
  const { size, scale } = useWidgetScale();
  const words = inLanguage(HISTORY_WORDS);
  const labels = fleetTotalStrings();
  const axisUnit = stat === 'count' ? undefined : unit;
  const label = labels.stats[stat];
  const base = buildLineOption([], theme, { measurements: [label], scale, unit: axisUnit }, size);
  const line = historyLine(history.points, stat);
  const latest = history.points[history.points.length - 1];
  const ticks = new Intl.DateTimeFormat(viewerLocale(), { timeZone: zone, hour: 'numeric', minute: '2-digit' });
  const axis = base.xAxis as { axisLabel: object };
  const hasPartial = history.points.some((p) => p.partial && p.count > 0);
  const option = {
    ...base,
    xAxis: { ...axis, axisLabel: { ...axis.axisLabel, formatter: (at: number) => ticks.format(at) } },
    series: [{ ...(base.series as object[])[0], ...line }],
    tooltip: {
      trigger: 'axis' as const, renderMode: 'richText' as const, confine: true,
      formatter: ([row]: { dataIndex: number }[]) => {
        if (!row || !history.points[row.dataIndex]) return '';
        const point = history.points[row.dataIndex];
        const value = line.data[row.dataIndex].value[1];
        return [
          formatDateTime(point.at, zone),
          value == null ? labels.noData : label + ' · ' + formatValue(value) + (axisUnit ? ' ' + axisUnit : ''),
          historyCoverage(point), point.partial && point.count ? words.partial : '',
        ].filter(Boolean).join('\n').replace(/\{/g, '｛');
      },
    },
  };
  return (
    <div style={{ height: '100%', display: 'flex', flexDirection: 'column' }}>
      <div style={{ flex: 1, minHeight: 0 }}><EChart option={option} exportImage={false} /></div>
      <div style={{ fontSize: fontVar('xs'), overflow: 'auto', maxHeight: '42%' }}>
        {latest && <div>{label} · {historyCoverage(latest)}{hasPartial && ' · ' + words.partial}</div>}
        <div>{words.members} · {formatDateTime(history.calculatedAt, zone)}</div>
        {stale && <div role="status">{words.stale}</div>}
      </div>
    </div>
  );
}
