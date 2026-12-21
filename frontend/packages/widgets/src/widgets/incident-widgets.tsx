// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Tooltip } from '../controls/tooltip';
import { isForbiddenError } from '@devicechain/client';
import {
  DEFAULT_TIME_RANGE_SECONDS, rangeWindow, type AlarmRow, type IncidentPage, type PresenceTransition,
  type RangeWindow, type WidgetDataSource, type WidgetInstance,
} from '@devicechain/dashboards';
import { css, formatDateTime, optString, spaceVar, useWidgetTimeRange, useWidgetTimeZone, WidgetFrame } from '@devicechain/widget-sdk';
import { useContext, useEffect, useState, type ReactNode } from 'react';

import { WidgetDataSourceContext } from '../widget-data-source';
import { historyStrings } from './history-strings';

const REFRESH_MS = 30_000;
type Read<Row> = (deviceToken: string, window: RangeWindow) => Promise<IncidentPage<Row>>;
type Result<Row> = { page: IncidentPage<Row>; window: RangeWindow } | { error: unknown };
type Words = ReturnType<typeof historyStrings>;

interface HistoryProps<Row> {
  widget: WidgetInstance;
  source: WidgetDataSource | undefined;
  read: Read<Row> | undefined;
  defaultTitle: string;
  empty: string;
  children: (rows: Row[], window: RangeWindow) => ReactNode;
}

function IncidentHistory<Row>({ widget, source, read, defaultTitle, empty, children }: HistoryProps<Row>) {
  const words = historyStrings();
  const range = useWidgetTimeRange();
  const deviceToken = widget.datasource?.kind === 'device' ? widget.datasource.deviceToken : undefined;
  const title = optString(widget.options, 'title') || defaultTitle;
  const spanSeconds = range?.spanSeconds ?? DEFAULT_TIME_RANGE_SECONDS;
  const frozen = range?.paused === true;
  const end = range?.absolute?.toMs ?? (frozen ? range?.pausedAt : undefined);
  const start = range?.absolute?.fromMs;
  const key = JSON.stringify([deviceToken, spanSeconds, frozen, start, end]);
  const [answer, setAnswer] = useState<{ source: WidgetDataSource; read: Read<Row>; key: string; result: Result<Row> }>();

  useEffect(() => {
    if (!deviceToken || !source || !read) return;
    let disposed = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    // Each read is numbered, so a slower earlier read cannot land over a newer one (a board refresh
    // can start a read while the poll's is still out).
    let latest = 0;
    async function refresh(hub: WidgetDataSource, fetchPage: Read<Row>, token: string) {
      const mine = ++latest;
      clearTimeout(timer);
      let result: Result<Row>;
      try {
        const window = start !== undefined && end !== undefined
          ? { startTime: new Date(start).toISOString(), endTime: new Date(end).toISOString() }
          : rangeWindow({ spanSeconds, paused: frozen, pausedAt: end }, hub.now?.() ?? Date.now());
        result = { page: await fetchPage.call(hub, token, window), window };
      } catch (error) {
        result = { error };
      }
      if (disposed || mine !== latest) return;
      freshness?.settle('error' in result ? (isForbiddenError(result.error) ? 'unavailable' : 'failed') : 'ready');
      setAnswer({ source: hub, read: fetchPage, key, result });
      if (!frozen) timer = setTimeout(() => void refresh(hub, fetchPage, token), REFRESH_MS);
    }
    // A fixed or paused window is read once and not polled, so the board's Refresh is the only way
    // to read it again (after a transient failure, say). Register with it like every other feed.
    const freshness = source.boardRefresh?.watch(() => void refresh(source, read, deviceToken));
    void refresh(source, read, deviceToken);
    return () => {
      disposed = true;
      clearTimeout(timer);
      freshness?.dispose();
    };
  }, [source, read, deviceToken, key, spanSeconds, frozen, start, end]);

  const result = answer?.source === source && answer?.read === read && answer?.key === key ? answer?.result : undefined;
  let content: ReactNode;
  if (!deviceToken) content = <p>{words.bindDevice}</p>;
  else if (!read) content = <p role="status">{words.unavailable}</p>;
  else if (!result) content = <p role="status">{words.loading}</p>;
  else if ('error' in result) content = <p role="alert">{isForbiddenError(result.error) ? words.denied : words.failed}</p>;
  else {
    const { page, window } = result;
    content = <>
      {page.truncated && <p role="status">{words.truncated}</p>}
      {page.rows.length > 0 ? children(page.rows, window) : !page.truncated && <p>{empty}</p>}
    </>;
  }
  return <WidgetFrame title={title}>
    <div role="region" aria-label={title} tabIndex={0} style={{ height: '100%', overflow: 'auto', overflowWrap: 'anywhere' }}>
      {content}
    </div>
  </WidgetFrame>;
}

const trackStyle = {
  position: 'relative', height: spaceVar(3), marginInline: spaceVar(1), borderBottom: `1px solid ${css('border')}`,
} as const;
const markStyle = { position: 'absolute', top: 0, height: '100%', width: 2, transform: 'translateX(-50%)' } as const;
const listStyle = { listStyle: 'none', padding: 0, margin: 0 } as const;

function layoutRange({ startTime, endTime }: RangeWindow) {
  const from = Date.parse(startTime);
  const to = Date.parse(endTime);
  return { from, to, position: (at: number) => `${((at - from) / (to - from)) * 100}%` };
}

function IncidentTime({ iso }: { iso: string }) {
  const zone = useWidgetTimeZone();
  return <time dateTime={iso}>{formatDateTime(iso, zone)}</time>;
}

function Axis({ window }: { window: RangeWindow }) {
  return <div style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'space-between', gap: spaceVar(1) }}>
    <IncidentTime iso={window.startTime} />
    <IncidentTime iso={window.endTime} />
  </div>;
}

function AlarmCycle({ row, window, words }: { row: AlarmRow; window: RangeWindow; words: Words }) {
  const { from, to, position } = layoutRange(window);
  const raisedAt = Date.parse(row.raisedTime ?? '');
  const clearedAt = row.clearedTime === null ? to : Date.parse(row.clearedTime);
  const milestones = [
    { label: words.raised, iso: row.raisedTime },
    { label: words.acknowledged, iso: row.acknowledgedTime },
    { label: words.cleared, iso: row.clearedTime },
  ].flatMap(({ label, iso }) => {
    const at = Date.parse(iso ?? '');
    return iso && at >= from && at <= to ? [{ label, iso, at }] : [];
  }).sort((a, b) => a.at - b.at);
  return <li style={{ marginBlock: spaceVar(2) }}>
    <Tooltip text={row.alarmKey}><strong>{row.alarmName?.trim() || row.alarmKey}</strong></Tooltip>
    <div aria-hidden="true" style={trackStyle}>
      <span style={{ position: 'absolute', top: '50%', height: 2, background: css('foreground'), left: position(Math.max(raisedAt, from)), right: position(from + to - Math.min(to, clearedAt)) }} />
      {milestones.map(({ label, at }) => <span key={label} style={{ ...markStyle, left: position(at), background: css('foreground') }} />)}
    </div>
    {raisedAt < from && <div>{words.carriedIn}</div>}
    <ol style={listStyle}>
      {milestones.map(({ label, iso }) => <li key={label}>{label} <IncidentTime iso={iso} /></li>)}
    </ol>
  </li>;
}

export function AlarmTimeline({ widget }: { widget: WidgetInstance }) {
  const source = useContext(WidgetDataSourceContext);
  const words = historyStrings();
  return <IncidentHistory widget={widget} source={source} read={source?.readAlarmCycles} defaultTitle={words.alarmTitle} empty={words.noAlarms}>
    {(rows, window) => <>
      <p>{words.currentCycle}</p>
      <Axis window={window} />
      <ul style={listStyle}>
        {rows.map((row) => <AlarmCycle key={row.token} row={row} window={window} words={words} />)}
      </ul>
    </>}
  </IncidentHistory>;
}

function PresenceStrip({ rows, window, words }: { rows: PresenceTransition[]; window: RangeWindow; words: Words }) {
  const { position } = layoutRange(window);
  // Oldest first. The built-in read returns newest first, but a host's order is not part of the
  // contract, so sort rather than reverse.
  const events = [...rows].sort((a, b) => Date.parse(a.occurredTime) - Date.parse(b.occurredTime));
  const label = { CONNECTED: words.connected, DISCONNECTED: words.disconnected };
  return <>
    <Axis window={window} />
    <div aria-hidden="true" style={trackStyle}>
      {events.map(({ occurredTime, state }, i) => <span key={i} style={{
        ...markStyle, left: position(Date.parse(occurredTime)),
        ...(state === 'CONNECTED'
          ? { height: '55%', background: css('foreground') }
          : { top: '45%', height: '55%', borderLeft: `2px dashed ${css('foreground')}` }),
      }} />)}
    </div>
    <ol style={listStyle}>
      {events.map(({ occurredTime, state }, i) => <li key={i}>
        {label[state]} <IncidentTime iso={occurredTime} />
      </li>)}
    </ol>
  </>;
}

export function PresenceTransitions({ widget }: { widget: WidgetInstance }) {
  const source = useContext(WidgetDataSourceContext);
  const words = historyStrings();
  return <IncidentHistory widget={widget} source={source} read={source?.readPresenceTransitions} defaultTitle={words.presenceTitle} empty={words.noTransitions}>
    {(rows, window) => <PresenceStrip rows={rows} window={window} words={words} />}
  </IncidentHistory>;
}
