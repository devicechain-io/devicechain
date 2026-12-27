// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The correlation chart: one measurement against another. For one device a point is a time bucket,
// both values averaged over it. For several devices a point is a device, by its latest readings. The
// chart always says which, how far apart in time the paired values are, and how many had no partner.

import { spanLabel, type DatasourceSelector } from '@devicechain/dashboards';
import {
  css, fontVar, formatDateTime, formatValue, optNumber, optString, spaceVar, useWidgetScale, useWidgetTimeZone,
  viewerLocale, WidgetFrame, type WidgetProps,
} from '@devicechain/widget-sdk';
import { useId, useState, type KeyboardEvent, type SyntheticEvent } from 'react';

import { TooltipButton } from '../controls/tooltip';
import { seedWindow } from '../seed-window';
import { correlationDeviceLimit, pairBuckets, pairLatest, valueAxis, type CorrelationPoint } from './correlation-chart-model';
import { correlationChartStrings } from './correlation-chart-strings';
import { distributionStrings } from './distribution-strings';
import { heatmapRows } from './fleet-heatmap-model';
import { fleetHeatmapStrings } from './fleet-heatmap-strings';
import { isSourceChosen, useSnapshot, useSnapshotRange, type SnapshotSource } from './snapshot-read';

type Correlation = { points: CorrelationPoint[]; readAt: number; unpaired: number } & (
  | { of: 'buckets'; interval: number }
  | { of: 'devices'; shown: number; total: number; failed: number }
);
type Answer = Correlation | 'noDevices' | 'noPairs';

const NONE: SnapshotSource = {};

export function CorrelationChart({ widget, source = NONE }: WidgetProps & { source?: SnapshotSource }) {
  const range = useSnapshotRange();
  const ds = widget.datasource;
  // Two measurements chosen on the data source are the two axes, in their order.
  const pair = ds?.measurements.length === 2 ? ds.measurements : [];
  const x = optString(widget.options, 'xMeasurement')?.trim() || pair[0];
  const y = optString(widget.options, 'yMeasurement')?.trim() || pair[1];
  const limit = correlationDeviceLimit(optNumber(widget.options, 'maxDevices'));
  const chosen = isSourceChosen(ds);
  const one = ds?.kind === 'device';
  const supported = one ? !!source.bucketMeasurements : !!source.readMembers && !!source.latestMeasurements;
  const ready = chosen && !!x && !!y && range.inRange && supported;
  const read = useSnapshot<Answer>(source, JSON.stringify([ds, x, y, limit]), ready, range, (at) => (one
    ? readBuckets(source, ds, x!, y!, range.span, at)
    : readDevices(source, ds!, x!, y!, limit, range.span, at, range.pausedAt !== undefined)));

  const locale = viewerLocale();
  const words = correlationChartStrings(locale);
  let message: string | undefined;
  if (!chosen) message = words.chooseSource;
  else if (!x || !y) message = words.chooseMeasurements;
  else if (!range.inRange) message = distributionStrings(locale).rangeTooLarge;
  else if (!supported) message = words.unsupported;
  else if (read.status !== 'ready') message = distributionStrings(locale)[read.status];
  else if (read.value === 'noDevices') message = fleetHeatmapStrings(locale).noDevices;
  else if (read.value === 'noPairs') message = words.noPairs;
  return (
    <WidgetFrame title={optString(widget.options, 'title')}>
      {message === undefined && read.status === 'ready' && typeof read.value !== 'string'
        ? <CorrelationView widget={widget} data={read.value} stale={read.stale} x={x!} y={y!} />
        : <p role="status" aria-busy={read.status === 'loading' && ready} style={{ fontSize: fontVar('sm') }}>{message}</p>}
    </WidgetFrame>
  );
}

async function readBuckets(
  source: SnapshotSource, ds: DatasourceSelector, x: string, y: string, span: number, at: number,
): Promise<Answer> {
  const window = seedWindow(span, at);
  const buckets = await source.bucketMeasurements!({ ...ds, measurements: [...new Set([x, y])] } as DatasourceSelector, window);
  const paired = pairBuckets(buckets, x, y);
  if (paired.points.length === 0) return 'noPairs';
  return { ...paired, of: 'buckets', interval: window.intervalSeconds, readAt: source.now?.() ?? Date.now() };
}

async function readDevices(
  source: SnapshotSource, ds: DatasourceSelector, x: string, y: string, limit: number, span: number, at: number, past: boolean,
): Promise<Answer> {
  const roster = await source.readMembers!(ds);
  if (roster.members.length === 0) return 'noDevices';
  const from = at - span * 1000;
  // A live board asks for each device's current readings. A paused or fixed one searches that window.
  const bounds = past ? { startTime: new Date(from).toISOString(), endTime: new Date(at).toISOString() } : undefined;
  const points: CorrelationPoint[] = [];
  let failed = 0;
  let unpaired = 0;
  let failure: unknown;
  const rows = heatmapRows(roster.members, limit, viewerLocale());
  await Promise.all(rows.map(async ({ token, label }) => {
    try {
      const pair = pairLatest(await source.latestMeasurements!(token, [...new Set([x, y])], bounds), x, y, from);
      if (pair) points.push({ key: token, label, ...pair });
      else unpaired++;
    } catch (error) {
      failed++;
      failure = error;
    }
  }));
  if (failed === rows.length) throw failure;
  if (points.length === 0 && failed === 0) return 'noPairs';
  return {
    points, unpaired, failed, of: 'devices', shown: rows.length, total: Math.max(roster.total, roster.members.length),
    readAt: source.now?.() ?? Date.now(),
  };
}

const note = { flexShrink: 0, color: css('muted-foreground'), fontSize: fontVar('xs'), overflowWrap: 'anywhere' } as const;
const cell = { textAlign: 'end', fontVariantNumeric: 'tabular-nums', padding: `2px ${spaceVar(1)}` } as const;

function CorrelationView({ widget, data, stale, x, y }: {
  widget: WidgetProps['widget']; data: Correlation; stale: boolean; x: string; y: string;
}) {
  const zone = useWidgetTimeZone();
  const locale = viewerLocale();
  const words = correlationChartStrings(locale);
  const fleet = fleetHeatmapStrings(locale);
  const [asTable, setAsTable] = useState(false);
  const [chosen, setChosen] = useState<string>();
  const detailId = useId();
  const precision = optNumber(widget.options, 'precision');
  const count = (n: number) => new Intl.NumberFormat(locale).format(n);
  const shower = (key: 'xUnit' | 'yUnit') => {
    const unit = optString(widget.options, key);
    return (n: number) => `${formatValue(n, precision)}${unit ? ` ${unit}` : ''}`;
  };
  const showX = shower('xUnit');
  const showY = shower('yUnit');
  const time = (ms: number) => formatDateTime(new Date(ms).toISOString(), zone);
  const points = [...data.points].sort((a, b) => a.x - b.x || a.y - b.y || (a.key < b.key ? -1 : 1));
  const at = points.findIndex(({ key }) => key === chosen);
  const point = points[at];

  const onKeyDown = (event: KeyboardEvent) => {
    const step = { ArrowLeft: -1, ArrowDown: -1, ArrowRight: 1, ArrowUp: 1 }[event.key];
    if (!step || points.length === 0) return;
    event.preventDefault();
    setChosen(points[point ? Math.min(points.length - 1, Math.max(0, at + step)) : 0]!.key);
  };

  const notes: string[] = [];
  if (stale) notes.push(fleet.stale(time(data.readAt)));
  if (data.of === 'buckets') {
    notes.push(words.buckets(spanLabel(data.interval)));
    if (data.unpaired) notes.push(words.bucketsLeftOut(count(data.unpaired)));
  } else {
    notes.push(words.latest);
    const apart = Math.max(0, ...points.map(({ xAt, yAt }) => Math.abs(xAt - yAt)));
    if (apart >= 1000) notes.push(words.apart(spanLabel(Math.ceil(apart / 1000))));
    if (data.unpaired) notes.push(words.devicesLeftOut(count(data.unpaired)));
    if (data.failed) notes.push(fleet.rowsFailed(count(data.failed)));
    if (data.shown < data.total) notes.push(fleet.shown(count(data.shown), count(data.total)));
  }
  const heading = `${y} / ${x}`;
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: spaceVar(1), width: '100%', height: '100%', minHeight: 0 }}>
      {asTable ? (
        <div role="region" aria-label={heading} tabIndex={0} style={{ flex: 1, minHeight: 0, overflow: 'auto', fontSize: fontVar('xs') }}>
          <table style={{ width: '100%', borderCollapse: 'collapse' }}>
            <thead>
              <tr>
                <th scope="col" style={{ textAlign: 'start' }}>{data.of === 'buckets' ? words.time : fleet.device}</th>
                <th scope="col" style={cell}>{x}</th>
                <th scope="col" style={cell}>{y}</th>
              </tr>
            </thead>
            <tbody>
              {(data.of === 'buckets' ? [...points].sort((a, b) => a.xAt - b.xAt) : points).map((p) => (
                <tr key={p.key} style={{ borderTop: `1px solid ${css('border')}` }}>
                  <th scope="row" style={{ textAlign: 'start', fontWeight: 400 }}>{p.label ?? time(p.xAt)}</th>
                  <td style={cell}>{showX(p.x)}</td>
                  <td style={cell}>{showY(p.y)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <>
          <Plot points={points} chosen={chosen} onChoose={setChosen} onKeyDown={onKeyDown} label={heading} detailId={detailId}
            x={{ name: x, unit: optString(widget.options, 'xUnit') }} y={{ name: y, unit: optString(widget.options, 'yUnit') }} />
          <div id={detailId} aria-live="polite" style={{ ...note, color: css('foreground') }}>
            {point ? [
              point.label ?? time(point.xAt),
              `${x} ${showX(point.x)}${point.label ? ` (${time(point.xAt)})` : ''}`,
              `${y} ${showY(point.y)}${point.label ? ` (${time(point.yAt)})` : ''}`,
            ].join(' · ') : words.hint}
          </div>
        </>
      )}
      <div style={{ ...note, display: 'flex', flexWrap: 'wrap', justifyContent: 'space-between', gap: spaceVar(1) }}>
        <span role="status">{notes.join(' ')}</span>
        <TooltipButton onClick={() => setAsTable(!asTable)} style={{ fontSize: fontVar('xs'), padding: '1px 6px' }}>
          {asTable ? words.showChart : words.showTable}
        </TooltipButton>
      </div>
    </div>
  );
}

function Plot({ points, chosen, onChoose, onKeyDown, label, detailId, x, y }: {
  points: readonly CorrelationPoint[]; chosen: string | undefined; onChoose: (key: string) => void;
  onKeyDown: (event: KeyboardEvent) => void; label: string; detailId: string;
  x: { name: string; unit?: string }; y: { name: string; unit?: string };
}) {
  const { size } = useWidgetScale();
  const width = Math.max(160, size.width || 480);
  const height = Math.max(100, (size.height || 320) - 76);
  const left = 46;
  const bottom = 34;
  const top = 18;
  const right = 10;
  const xs = valueAxis(points.map((p) => p.x), Math.max(2, Math.floor((width - left) / 90)));
  const ys = valueAxis(points.map((p) => p.y), Math.max(2, Math.floor((height - bottom) / 45)));
  const px = (v: number) => left + ((v / 2 - xs.min / 2) / (xs.max / 2 - xs.min / 2)) * (width - left - right);
  const py = (v: number) => height - bottom - ((v / 2 - ys.min / 2) / (ys.max / 2 - ys.min / 2)) * (height - top - bottom);
  const tick = new Intl.NumberFormat(viewerLocale(), { notation: 'compact', maximumSignificantDigits: 6 });
  const name = (axis: { name: string; unit?: string }) => (axis.unit ? `${axis.name} (${axis.unit})` : axis.name);
  const choose = (event: SyntheticEvent) => {
    const key = (event.target as Element).getAttribute('data-point');
    if (key !== null) onChoose(key);
  };
  const text = { fill: css('muted-foreground'), style: { fontSize: fontVar('xs') } } as const;
  return (
    <div role="region" aria-label={label} aria-describedby={detailId} tabIndex={0} onKeyDown={onKeyDown} style={{ flex: 1, minHeight: 0, overflow: 'hidden' }}>
      <svg viewBox={`0 0 ${width} ${height}`} width="100%" height="100%" preserveAspectRatio="none" aria-hidden="true"
        onPointerOver={choose} onClick={choose} style={{ display: 'block' }}>
        {ys.ticks.map((v) => (
          <g key={v}>
            <line x1={left} x2={width - right} y1={py(v)} y2={py(v)} stroke={css('border')} />
            <text x={left - 6} y={py(v) + 4} textAnchor="end" {...text}>{tick.format(v)}</text>
          </g>
        ))}
        {xs.ticks.map((v, i) => (
          <g key={v}>
            <line x1={px(v)} x2={px(v)} y1={top} y2={height - bottom} stroke={css('border')} />
            <text x={px(v)} y={height - bottom + 14} textAnchor={i === xs.ticks.length - 1 ? 'end' : 'middle'} {...text}>{tick.format(v)}</text>
          </g>
        ))}
        <text x={2} y={11} {...text}>{name(y)}</text>
        <text x={width - right} y={height - 5} textAnchor="end" {...text}>{name(x)}</text>
        {points.map((p) => (
          <circle key={p.key} data-point={p.key} cx={px(p.x)} cy={py(p.y)} r={p.key === chosen ? 7 : 4.5}
            fill={css('primary')} fillOpacity={p.key === chosen ? 1 : 0.6} stroke={p.key === chosen ? css('foreground') : 'transparent'}
            // The clear edge widens what a pointer or a finger can hit.
            strokeWidth={p.key === chosen ? 2 : 8} />
        ))}
      </svg>
    </div>
  );
}
