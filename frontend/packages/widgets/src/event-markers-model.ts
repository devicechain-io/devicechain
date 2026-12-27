// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The event markers of a time-series chart as plain data: which alarms and commands fall in the
// chart's range, which of them are drawn, and the ECharts pieces that draw them. Pure (no React, no
// ECharts import), and part of the markers' lazy chunk (event-markers-feed.tsx).
//
//   - An ALARM is a span: a faint band from the raise to the clear (or to the end of the range while
//     it is still active) under a thin strip along the top edge, with a solid line at the raise. The
//     span takes its severity's colour; an
//     INDETERMINATE alarm and the clear line are neutral, because colour means severity and
//     "back to normal" has none (the ISA-101 rule the threshold bands follow).
//   - A chart whose alarm scope is 'series' draws only the alarms about a measurement it charts. The
//     rest (another measurement's, or none known) are not drawn but are LISTED, so nothing is hidden.
//   - A COMMAND is a dotted neutral line at the time it was sent (queued, when it never was), named
//     by the command, with its delivery outcome where it has one.
//   - A NOTE is a dashed line at its moment, or a faint neutral band between two dashed lines for a
//     time range. It is a person's text, so it is shown as text only (tipText escapes it) and in full
//     in the list; the tooltip breaks it into short lines and cuts a long one.
//   - At most MAX_EVENT_MARKERS events are drawn, the newest ones; the rest are COUNTED, never
//     dropped in silence (the feed prints the count).
//   - The markers sit on a helper series of their own, so the reading series are untouched.

import type { AlarmRow, ChartNote, CommandRow } from '@devicechain/dashboards';
import { levelColor, plainTooltipText, strictCspEnabled, type AlarmLevel } from '@devicechain/widget-sdk';
import { severityFill, type ChartTheme, type EChartOption } from '@devicechain/widget-sdk/echarts';

import type { EventKind, EventMarkerStrings } from './event-markers-strings';

// The most events drawn on one chart. Past it the chart is a comb, not a timeline.
export const MAX_EVENT_MARKERS = 30;

// The opacity of an alarm's span behind the readings: a zone, not a wall.
const SPAN_ALPHA = 0.05;
// The strip along the top edge of the plot that carries the span's colour: the band is a hint, the
// strip is what reads as the alarm's severity.
const STRIP_PX = 3;
const STRIP_ALPHA = 0.85;
// A note's time range: neutral, so its opacity is not a severity's.
const NOTE_SPAN_OPACITY = 0.12;
// How much of a note the plot carries, and how its tooltip is laid out, in characters.
const NOTE_LABEL_CHARS = 24;
const TIP_LINE_CHARS = 48;
const TIP_LINES = 4;
// Labels are written on the canvas only on a roomy chart with few lines; the tooltip and the list
// carry the same text everywhere.
const LABEL_MIN_WIDTH = 480;
const LABEL_MAX_LINES = 8;

export interface EventRange {
  from: number; // epoch ms
  to: number;
}

export interface EventItem {
  id: string;
  kind: EventKind;
  // The raise time of an alarm; the send time of a command; the start of a note.
  at: number;
  // An alarm's clear time, null while it is active; the end of a note's time range, null for a
  // moment; always null for a command.
  end: number | null;
  level: AlarmLevel | undefined;
  // The command's name, the alarm's key, or the note's text.
  name: string;
  title: string;
  detail: string;
  // An alarm's measurement (its metricKey); empty when none is known. Absent on a command.
  metric?: string;
  // A note's own row, for its edit button. Absent on the other kinds.
  note?: ChartNote;
}

const LEVELS: Record<string, AlarmLevel> = { CRITICAL: 'critical', MAJOR: 'major', MINOR: 'minor', WARNING: 'warning' };

// INDETERMINATE (and any severity a newer platform adds) has no level: it draws neutral.
export function alarmLevel(severity: string): AlarmLevel | undefined {
  return LEVELS[severity.toUpperCase()];
}

function ms(iso: string | null): number | null {
  if (!iso) return null;
  const t = Date.parse(iso);
  return Number.isNaN(t) ? null : t;
}

// The alarms that overlap the range, as events. A row with no raise time cannot be placed and is
// skipped; with `deviceToken`, only that device's rows are kept (the platform already limits a
// viewer to the devices they may see, and this keeps another device's alarm off this device's chart
// whatever a source returns).
export function alarmEvents(
  rows: readonly AlarmRow[],
  deviceToken: string | undefined,
  range: EventRange,
  words: EventMarkerStrings,
  fmt: (at: number) => string,
): EventItem[] {
  const out: EventItem[] = [];
  for (const r of rows) {
    if (deviceToken !== undefined && r.originatorToken !== deviceToken) continue;
    const at = ms(r.raisedTime);
    if (at === null) continue;
    const end = ms(r.clearedTime);
    if (at > range.to || (end ?? Infinity) < range.from) continue;
    const sev = words.severity[r.severity.toUpperCase()] ?? r.severity;
    out.push({
      id: r.token,
      kind: 'alarm',
      at,
      end,
      level: alarmLevel(r.severity),
      name: r.alarmKey,
      metric: r.metricKey,
      title: `${words.alarm}: ${r.alarmKey}`,
      detail: [sev, words.raised(fmt(at)), end === null ? words.stillActive : words.cleared(fmt(end))].join(' · '),
    });
  }
  return out;
}

export type AlarmScope = 'series' | 'device';

// Unset is 'device': a chart saved before the option existed marked every alarm on its device.
export function alarmScope(value: unknown): AlarmScope {
  return value === 'series' ? 'series' : 'device';
}

// The alarms a series-scoped chart draws are those about a measurement it charts; the others are
// returned apart, for the list. An alarm with no known measurement is never drawn. Commands pass.
export function splitByScope(
  items: readonly EventItem[],
  scope: AlarmScope,
  charted: ReadonlySet<string>,
): { drawn: EventItem[]; other: EventItem[] } {
  if (scope === 'device') return { drawn: [...items], other: [] };
  const drawn: EventItem[] = [];
  const other: EventItem[] = [];
  for (const e of items) (e.kind === 'alarm' && !(e.metric && charted.has(e.metric)) ? other : drawn).push(e);
  return { drawn, other };
}

// The commands sent inside the range, as events.
export function commandEvents(
  rows: readonly CommandRow[],
  range: EventRange,
  words: EventMarkerStrings,
  fmt: (at: number) => string,
): EventItem[] {
  const out: EventItem[] = [];
  for (const r of rows) {
    const at = ms(r.sentTime) ?? ms(r.queuedTime);
    if (at === null || at < range.from || at > range.to) continue;
    out.push({
      id: r.token,
      kind: 'command',
      at,
      end: null,
      level: undefined,
      name: r.name,
      title: `${words.command}: ${r.name}`,
      detail: [words.sent(fmt(at)), words.outcome[r.status] ?? r.status].join(' · '),
    });
  }
  return out;
}

// The notes that touch the range, as events.
export function noteEvents(
  rows: readonly ChartNote[],
  range: EventRange,
  words: EventMarkerStrings,
  fmt: (at: number) => string,
): EventItem[] {
  const out: EventItem[] = [];
  for (const r of rows) {
    const at = ms(r.startsAt);
    const end = ms(r.endsAt);
    if (at === null || at > range.to || (end ?? at) < range.from) continue;
    out.push({
      id: `note:${r.id}`,
      kind: 'note',
      at,
      end,
      level: undefined,
      name: r.text,
      note: r,
      title: `${words.note}: ${r.text}`,
      detail: [
        end === null ? fmt(at) : `${fmt(at)} – ${fmt(end)}`,
        ...(r.deviceToken === null ? [] : [r.deviceToken]),
        ...(r.author === null ? [] : [words.by(r.author)]),
      ].join(' · '),
    });
  }
  return out;
}

const cut = (chars: readonly string[], max: number): string =>
  chars.length > max ? `${chars.slice(0, max - 1).join('')}…` : chars.join('');

// Short lines for a tooltip, which wraps nothing itself: broken at a space where there is one near.
function tipLines(text: string): string[] {
  const lines: string[] = [];
  let rest = [...text];
  while (rest.length > TIP_LINE_CHARS && lines.length < TIP_LINES - 1) {
    const space = rest.lastIndexOf(' ', TIP_LINE_CHARS);
    const at = space > TIP_LINE_CHARS / 2 ? space : TIP_LINE_CHARS;
    lines.push(rest.slice(0, at).join(''));
    rest = rest.slice(rest[at] === ' ' ? at + 1 : at);
  }
  return [...lines, cut(rest, TIP_LINE_CHARS)];
}

const HTML_ESCAPES: Record<string, string> = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };
const escapeHtml = (s: string): string => s.replace(/[&<>"']/g, (c) => HTML_ESCAPES[c]);

// The tooltip text for an event, in whichever form the chart will draw it. The default HTML
// tooltip parses what it is given, so the user-supplied title and detail are ESCAPED; the
// strict-CSP host mode draws the tooltip on the canvas (richText), which parses no HTML, so the
// text goes in as written, with the rich-text delimiters neutralized. The mode is read when the
// tooltip is shown, so the safety of each form rests on this function, not on a default elsewhere.
function tipText(title: string, detail: string): string {
  const lines = tipLines(title);
  return strictCspEnabled()
    ? [...lines, detail].map(plainTooltipText).join('\n')
    : `<b>${lines.map(escapeHtml).join('<br/>')}</b><br/>${escapeHtml(detail)}`;
}

export interface MarkerPlan {
  // The events drawn, oldest first.
  shown: EventItem[];
  // Events in the range that were not drawn because of the cap.
  hidden: number;
  decorate: (option: EChartOption, size?: { width: number; height: number }) => EChartOption;
}


export function planMarkers(items: readonly EventItem[], range: EventRange, theme: ChartTheme): MarkerPlan {
  // Newest first, so the cap keeps what just happened; drawn and listed oldest first.
  const byNewest = [...items].sort((a, b) => b.at - a.at || (a.id < b.id ? -1 : 1));
  const shown = byNewest.slice(0, MAX_EVENT_MARKERS).reverse();
  const hidden = byNewest.length - shown.length;

  const neutral = theme.mutedForeground;
  const tips: Record<string, [title: string, detail: string]> = {};
  const lines: Record<string, unknown>[] = [];
  const areas: unknown[] = [];
  const strips: Array<(top: number) => unknown> = [];
  for (const e of shown) {
    const tip: [string, string] = [e.title, e.detail];
    if (e.kind === 'command') {
      tips[e.id] = tip;
      lines.push({ name: e.id, xAxis: e.at, lineStyle: { color: neutral, type: 'dotted', width: 2 }, labelText: e.name });
      continue;
    }
    if (e.kind === 'note') {
      const line = (name: string, xAxis: number, labelText?: string) => {
        if (xAxis < range.from || xAxis > range.to) return;
        tips[name] = tip;
        lines.push({ name, xAxis, lineStyle: { color: theme.foreground, type: 'dashed', width: 2 }, labelText });
      };
      line(e.id, e.at, cut([...e.name], NOTE_LABEL_CHARS));
      if (e.end !== null) {
        line(`${e.id}:end`, e.end);
        tips[`${e.id}:span`] = tip;
        areas.push([
          { name: `${e.id}:span`, xAxis: Math.max(e.at, range.from), itemStyle: { color: neutral, opacity: NOTE_SPAN_OPACITY } },
          { xAxis: Math.min(e.end, range.to) },
        ]);
      }
      continue;
    }
    const ink = levelColor(theme.severity, e.level) ?? neutral;
    const start = Math.max(e.at, range.from);
    const stop = Math.min(e.end ?? range.to, range.to);
    tips[`${e.id}:span`] = tip;
    areas.push([
      { name: `${e.id}:span`, xAxis: start, itemStyle: { color: e.level ? severityFill(theme, e.level, SPAN_ALPHA) : theme.border } },
      { xAxis: stop },
    ]);
    // Pixels, not data: the strip hugs the top of the plot whatever the value axis does, so its
    // y is known only when the option is (decorate).
    tips[`${e.id}:strip`] = tip;
    strips.push((top) => [
      { name: `${e.id}:strip`, xAxis: start, y: top, itemStyle: { color: e.level ? severityFill(theme, e.level, STRIP_ALPHA) : neutral } },
      { xAxis: stop, y: top + STRIP_PX },
    ]);
    if (e.at >= range.from) {
      tips[`${e.id}:raised`] = tip;
      lines.push({ name: `${e.id}:raised`, xAxis: e.at, lineStyle: { color: ink, type: 'solid', width: 2 } });
    }
    if (e.end !== null && e.end >= range.from && e.end <= range.to) {
      tips[`${e.id}:cleared`] = tip;
      lines.push({ name: `${e.id}:cleared`, xAxis: e.end, lineStyle: { color: neutral, type: 'dashed', width: 1 } });
    }
  }

  const tooltip = { trigger: 'item', formatter: (p: { name?: string }) => {
      const tip = tips[p.name ?? ''];
      return tip ? tipText(tip[0], tip[1]) : '';
    },
  };

  const decorate: MarkerPlan['decorate'] = (option, size) => {
    if (lines.length === 0 && areas.length === 0) return option;
    const base = option as { series?: unknown; xAxis?: object; legend?: object; textStyle?: { fontSize?: number }; grid?: { top?: unknown } };
    const top = typeof base.grid?.top === 'number' ? base.grid.top : 0;
    const series = Array.isArray(base.series) ? base.series : base.series ? [base.series] : [];
    const labelled = (size?.width ?? 0) >= LABEL_MIN_WIDTH && lines.length <= LABEL_MAX_LINES;
    const fontSize = base.textStyle?.fontSize ?? 10;
    const lineData = lines.map(({ labelText, ...line }) =>
      labelled && typeof labelText === 'string'
        ? { ...line, label: { show: true, position: 'insideEndTop', rotate: 90, color: neutral, fontSize, formatter: () => labelText } }
        : { ...line, label: { show: false } },
    );
    return {
      ...option,
      xAxis: { ...base.xAxis, min: range.from, max: range.to },
      // The legend lists the readings, not the helper series that carries the markers.
      ...(base.legend ? { legend: { ...base.legend, data: series.map((s: { name?: string }) => s.name) } } : {}),
      series: [
        ...series,
        {
          type: 'line',
          name: '',
          data: [],
          silent: false,
          z: 1,
          markArea: { silent: false, animation: false, label: { show: false }, tooltip, data: [...areas, ...strips.map((strip) => strip(top))] },
          markLine: { silent: false, animation: false, symbol: 'none', tooltip, data: lineData },
        },
      ],
    };
  };

  return { shown, hidden, decorate };
}
