// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The fleet heat map: one row per device, one column per time bucket, coloured by one measurement.
// It reads the members once and then one bucket query per row drawn, all through the source's own
// limiter. A refresh that fails keeps the picture on screen and says how old it is; a row that fails
// says so in its place, and never reads as a device with no data.

import { isForbiddenError } from '@devicechain/client';
import {
  DEFAULT_TIME_RANGE_SECONDS,
  MAX_ABSOLUTE_SPAN_SECONDS,
  spanLabel,
  type DatasourceSelector,
  type WidgetDataSource,
  type WidgetInstance,
} from '@devicechain/dashboards';
import {
  css, fontVar, formatDateTime, formatValue, optNumber, optString, spaceVar, useWidgetScale, useWidgetTimeRange,
  useWidgetTimeZone, viewerLocale, WidgetFrame, type WidgetProps,
} from '@devicechain/widget-sdk';
import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode, type SyntheticEvent } from 'react';

import { aggregateStrings } from '../aggregate-strings';
import { useBoardRead, useReadingRefresh } from '../reading-feeds';
import { chartHistory } from '../reading-options';
import { seedWindow } from '../seed-window';
import { distributionStrings } from './distribution-strings';
import { heatmapCells, heatmapColumns, heatmapRowLimit, heatmapRows, heatmapShade, type HeatmapColumns, type HeatmapRow } from './fleet-heatmap-model';
import { fleetHeatmapStrings } from './fleet-heatmap-strings';

type Source = Pick<WidgetDataSource, 'now' | 'bucketMeasurements' | 'readMembers' | 'boardRefresh'>;
type Message = 'loading' | 'chooseSource' | 'chooseMeasurement' | 'rangeTooLarge' | 'unsupported' | 'forbidden' | 'failed' | 'noDevices' | 'noReadings';

interface Heatmap {
  columns: HeatmapColumns;
  from: number;
  to: number;
  rows: Array<HeatmapRow & { cells: Array<number | null> | 'failed' }>;
  total: number;
  readAt: number;
}
type Answer = { status: 'ready'; map: Heatmap; stale?: boolean } | { status: Message };

const RETRY_SECONDS = 60;
const NONE: Source = {};

export function FleetHeatmap({ widget, source = NONE }: WidgetProps & { source?: Source }) {
  const range = useWidgetTimeRange();
  const ds = widget.datasource;
  const sole = ds?.measurements.length === 1 ? ds.measurements[0] : undefined;
  const name = optString(widget.options, 'measurement')?.trim() || sole;
  const { stat } = chartHistory(widget);
  const limit = heatmapRowLimit(optNumber(widget.options, 'maxRows'));
  const absolute = range?.absolute;
  const span = absolute ? (absolute.toMs - absolute.fromMs) / 1000 : range?.spanSeconds ?? DEFAULT_TIME_RANGE_SECONDS;
  const pausedAt = absolute?.toMs ?? (range?.paused ? range.pausedAt : undefined);
  const inRange = span > 0 && span <= MAX_ABSOLUTE_SPAN_SECONDS;
  const chosen = isChosen(ds);
  const supported = !!source.readMembers && !!source.bucketMeasurements;
  const ready = chosen && !!name && inRange && supported;
  const key = JSON.stringify([ds, name, stat, limit, span, pausedAt]);
  const every = Math.min(300, Math.max(RETRY_SECONDS, span / 36));
  const tick = useReadingRefresh(ready && pausedAt === undefined, every * 1000);
  const { refresh, watch } = useBoardRead(source, key, ready);
  const [held, setHeld] = useState<{ source: Source; key: string; answer: Answer }>();
  const reading = useRef<object | undefined>(undefined);

  // A pass belongs to its question: another one, or leaving, drops it.
  useEffect(() => () => { reading.current = undefined; }, [source, key, ready]);

  useEffect(() => {
    // A slow read is not joined by the next tick's: one pass per question at a time.
    if (!ready || reading.current) return;
    const pass = (reading.current = {});
    void readHeatmap(source, ds!, name!, stat, limit, seedWindow(span, pausedAt ?? source.now?.() ?? Date.now())).then(
      (answer) => {
        if (reading.current !== pass) return;
        reading.current = undefined;
        watch.current?.settle('ready');
        setHeld({ source, key, answer });
      },
      (error: unknown) => {
        if (reading.current !== pass) return;
        reading.current = undefined;
        const forbidden = isForbiddenError(error);
        watch.current?.settle(forbidden ? 'unavailable' : 'failed');
        setHeld((before) => ({
          source, key,
          answer: !forbidden && before?.source === source && before.key === key && before.answer.status === 'ready'
            ? { ...before.answer, stale: true } : { status: forbidden ? 'forbidden' : 'failed' },
        }));
      },
    );
    // `key` holds every input of the question by value.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [source, key, ready, tick, refresh]);

  let answer: Answer;
  if (!chosen) answer = { status: 'chooseSource' };
  else if (!name) answer = { status: 'chooseMeasurement' };
  else if (!inRange) answer = { status: 'rangeTooLarge' };
  else if (!supported) answer = { status: 'unsupported' };
  else answer = held?.source === source && held.key === key ? held.answer : { status: 'loading' };

  const locale = viewerLocale();
  return (
    <WidgetFrame title={optString(widget.options, 'title')}>
      {answer.status === 'ready' ? <HeatmapView widget={widget} map={answer.map} stale={answer.stale === true} name={name!} /> : (
        <p role="status" aria-busy={answer.status === 'loading'} style={{ fontSize: fontVar('sm') }}>
          {answer.status === 'chooseSource' || answer.status === 'noDevices' || answer.status === 'unsupported'
            ? fleetHeatmapStrings(locale)[answer.status] : distributionStrings(locale)[answer.status]}
        </p>
      )}
    </WidgetFrame>
  );
}

function isChosen(ds: DatasourceSelector | undefined): boolean {
  if (ds?.kind === 'device') return ds.deviceToken !== '';
  if (ds?.kind === 'anchor') return ds.anchor.targetToken !== '';
  return ds?.kind === 'fleet' && ds.target.token !== '';
}

async function readHeatmap(
  source: Source, ds: DatasourceSelector, name: string, stat: ReturnType<typeof chartHistory>['stat'], limit: number,
  window: { startTime: string; endTime: string },
): Promise<Answer> {
  const roster = await source.readMembers!(ds);
  if (roster.members.length === 0) return { status: 'noDevices' };
  const from = Date.parse(window.startTime);
  const to = Date.parse(window.endTime);
  const columns = heatmapColumns(from, to);
  let failure: unknown;
  const rows = await Promise.all(heatmapRows(roster.members, limit, viewerLocale()).map(async (row) => {
    try {
      const buckets = await source.bucketMeasurements!(
        { kind: 'device', deviceToken: row.token, measurements: [name] },
        { startTime: window.startTime, endTime: window.endTime, intervalSeconds: columns.width / 1000 },
      );
      return { ...row, cells: heatmapCells(columns, name, stat, buckets) };
    } catch (error) {
      failure = error;
      return { ...row, cells: 'failed' as const };
    }
  }));
  if (rows.every(({ cells }) => cells === 'failed')) throw failure;
  if (rows.every(({ cells }) => cells !== 'failed' && cells.every((value) => value === null))) return { status: 'noReadings' };
  return {
    status: 'ready',
    map: { columns, from, to, rows, total: Math.max(roster.total, roster.members.length), readAt: source.now?.() ?? Date.now() },
  };
}

const HEADING_PX = 60;
const note = { flexShrink: 0, color: css('muted-foreground'), fontSize: fontVar('xs'), overflowWrap: 'anywhere' } as const;
const clip = { overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' } as const;
const colour = (shade: number) => `color-mix(in srgb, ${css('primary')} ${Math.round(16 + 79 * shade)}%, transparent)`;

function HeatmapView({ widget, map, stale, name }: { widget: WidgetInstance; map: Heatmap; stale: boolean; name: string }) {
  const zone = useWidgetTimeZone();
  const locale = viewerLocale();
  const words = fleetHeatmapStrings(locale);
  const { stat } = chartHistory(widget);
  const unit = stat === 'count' ? undefined : optString(widget.options, 'unit');
  const precision = stat === 'count' ? 0 : optNumber(widget.options, 'precision');
  const show = (n: number, decimals = precision) => `${formatValue(n, decimals)}${unit ? ` ${unit}` : ''}`;
  const count = new Intl.NumberFormat(locale);
  const { columns, rows } = map;
  let lowest = Infinity;
  let highest = -Infinity;
  for (const { cells } of rows) {
    if (cells === 'failed') continue;
    for (const value of cells) {
      if (value === null) continue;
      lowest = Math.min(lowest, value);
      highest = Math.max(highest, value);
    }
  }
  const min = optNumber(widget.options, 'min') ?? lowest;
  const max = optNumber(widget.options, 'max') ?? highest;
  // Two ends of one colour scale never read as the same number: they get the decimals it takes.
  let ends = precision;
  while (min < max && show(min, ends) === show(max, ends) && (ends ?? 0) < 12) ends = (ends ?? 0) + 1;
  const [at, setAt] = useState<{ row: number; column: number }>();
  const table = useRef<HTMLTableElement>(null);
  const detailId = useId();
  const row = at && rows[at.row];
  const cursor = row && at.column < columns.count ? at : undefined;
  const start = (column: number) => columns.first + column * columns.width;
  const time = (ms: number) => formatDateTime(new Date(ms).toISOString(), zone);
  const partial = (column: number) => start(column) < map.from || start(column) + columns.width > map.to + 1;

  const choose = (event: SyntheticEvent) => {
    const cell = (event.target as Element).closest<HTMLElement>('td[data-column]');
    if (cell) setAt({ row: Number(cell.dataset.row), column: Number(cell.dataset.column) });
  };
  const onKeyDown = (event: KeyboardEvent) => {
    const step = { ArrowLeft: [0, -1], ArrowRight: [0, 1], ArrowUp: [-1, 0], ArrowDown: [1, 0] }[event.key];
    if (!step) return;
    event.preventDefault();
    const next = cursor ? {
      row: Math.min(rows.length - 1, Math.max(0, cursor.row + step[0])),
      column: Math.min(columns.count - 1, Math.max(0, cursor.column + step[1])),
    } : { row: 0, column: columns.count - 1 };
    setAt(next);
    table.current?.tBodies[0].rows[next.row]?.scrollIntoView?.({ block: 'nearest' });
  };

  let detail = words.hint;
  if (cursor && row) {
    const value = row.cells === 'failed' ? undefined : row.cells[cursor.column];
    detail = [row.label, `${time(start(cursor.column))}${partial(cursor.column) ? ` (${words.partial})` : ''}`,
      value === undefined ? words.rowFailed : value === null ? words.noReading : show(value)].join(' · ');
  }
  const failed = rows.filter(({ cells }) => cells === 'failed').length;
  const what = `${name} · ${aggregateStrings().stats[stat]} · ${spanLabel(columns.width / 1000)}`;
  const notes: ReactNode[] = [];
  if (stale) notes.push(words.stale(time(map.readAt)));
  if (failed > 0) notes.push(words.rowsFailed(count.format(failed)));
  if (rows.length < map.total) notes.push(words.shown(count.format(rows.length), count.format(map.total)));
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: spaceVar(1), width: '100%', height: '100%', minHeight: 0 }}>
      <div style={{ ...note, display: 'flex', flexWrap: 'wrap', justifyContent: 'space-between', columnGap: spaceVar(3) }}>
        <span>{what}</span>
        <span style={{ display: 'inline-flex', alignItems: 'center', gap: spaceVar(1) }}>
          {show(min, ends)}
          <span aria-hidden="true" style={{ width: '4rem', height: '0.6rem', background: `linear-gradient(to right, ${colour(0)}, ${colour(1)})` }} />
          {show(max, ends)}
        </span>
      </div>
      <div role="region" aria-label={what} aria-describedby={detailId} tabIndex={0} onKeyDown={onKeyDown}
        style={{ flex: 1, minHeight: '3rem', overflow: 'auto', fontSize: fontVar('xs') }}>
        <table ref={table} style={{ width: '100%', tableLayout: 'fixed', borderCollapse: 'separate', borderSpacing: 1 }}>
          <HeatmapHeader columns={columns} zone={zone} device={words.device} time={time} />
          <tbody onPointerOver={choose} onClick={choose}>
            {rows.map(({ token, label, cells }, r) => (
              <tr key={token} style={{ height: '1.4rem' }}>
                <th scope="row" data-widget-frame-tooltip={label} style={{ ...clip, textAlign: 'start', fontWeight: 400 }}>{label}</th>
                {cells === 'failed'
                  ? <td colSpan={columns.count} data-row={r} data-column={0} style={{ color: css('muted-foreground') }}>{words.rowFailed}</td>
                  : cells.map((value, c) => (
                    <td key={start(c)} data-row={r} data-column={c} aria-label={value === null ? words.noReading : show(value)} style={{
                      padding: 0,
                      background: value === null ? undefined : colour(heatmapShade(value, min, max)),
                      boxShadow: value === null ? `inset 0 0 0 1px ${css('border')}` : undefined,
                      outline: cursor?.row === r && cursor.column === c ? `2px solid ${css('foreground')}` : undefined,
                      outlineOffset: -1,
                    }} />
                  ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div id={detailId} aria-live="polite" style={{ ...note, color: css('foreground') }}>{detail}</div>
      {notes.length > 0 && <div role="status" style={note}>{notes.join(' ')}</div>}
    </div>
  );
}

const heading = { position: 'sticky', top: 0, zIndex: 1, background: css('card'), textAlign: 'start', color: css('muted-foreground'), fontWeight: 400 } as const;

// The column headings: as many start times as fit, each over the columns it begins.
function HeatmapHeader({ columns, zone, device, time }: {
  columns: HeatmapColumns; zone: string | undefined; device: string; time: (ms: number) => string;
}) {
  const { size } = useWidgetScale();
  const width = size.width || 480;
  // Pixels: a table of fixed layout ignores a computed column width.
  const label = Math.round(Math.min(160, width * 0.27));
  const every = Math.ceil(columns.count / Math.max(1, Math.floor((width - label) / HEADING_PX)));
  const daily = columns.width >= 21_600_000;
  const short = new Intl.DateTimeFormat(viewerLocale(), {
    timeZone: columns.width === 86_400_000 ? 'UTC' : zone,
    ...(daily ? { month: 'short', day: 'numeric' } : { hour: 'numeric', minute: '2-digit' }),
  });
  return (
    <>
      <colgroup><col style={{ width: label }} /></colgroup>
      <thead>
        <tr>
          <th scope="col" style={{ ...heading, ...clip }}>{device}</th>
          {Array.from({ length: Math.ceil(columns.count / every) }, (_, i) => {
            const at = columns.first + i * every * columns.width;
            const wide = Math.min(every, columns.count - i * every);
            return (
              <th key={at} scope="colgroup" colSpan={wide} aria-label={time(at)}
                style={{ ...heading, overflow: 'hidden', whiteSpace: 'nowrap' }}>
                {wide * 2 >= every ? short.format(at) : null}
              </th>
            );
          })}
        </tr>
      </thead>
    </>
  );
}
