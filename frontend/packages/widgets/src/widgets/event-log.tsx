// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Button } from '../controls/base';
import { rangeWindow, type RangeWindow, type TimeRangeState } from '@devicechain/dashboards';
import { fontVar, formatDateTime, optString, spaceVar, useWidgetTimeRange, useWidgetTimeZone, WidgetFrame, type WidgetProps } from '@devicechain/widget-sdk';
import { useContext, useEffect, useState } from 'react';

import { EVENT_PAGE_SIZE, type DeviceEventPage, type EventPageReader } from '../event-page';
import { IncidentContext } from '../incident-context';
import { incidentStrings } from './incident-strings';

// A one-line state message wraps inside the box and scrolls when even that is too small.
const NOTE = { height: '100%', overflow: 'auto', overflowWrap: 'anywhere' } as const;

export function EventLog({ widget }: WidgetProps) {
  const { readEventPage } = useContext(IncidentContext);
  const range = useWidgetTimeRange();
  const deviceToken = widget.datasource?.kind === 'device' ? widget.datasource.deviceToken : undefined;
  const words = incidentStrings();
  return (
    <WidgetFrame title={optString(widget.options, 'title') || words.log}>
      {!deviceToken?.trim() ? <div role="status" style={NOTE}>{words.selectDevice}</div>
        : !range || !readEventPage ? <div role="status" style={NOTE}>{words.unavailable}</div>
        : <EventPages key={JSON.stringify([deviceToken, range.spanSeconds, range.paused, range.pausedAt])}
            deviceToken={deviceToken} range={range} readEventPage={readEventPage} />}
    </WidgetFrame>
  );
}

// Keep the same bounds for each continuation. Refresh takes a new snapshot of the live window.
function EventPages({ deviceToken, range, readEventPage }: {
  deviceToken: string;
  range: TimeRangeState;
  readEventPage: EventPageReader;
}) {
  const words = incidentStrings();
  const zone = useWidgetTimeZone();
  const [request, setRequest] = useState<{ window: RangeWindow; after?: string }>(
    () => ({ window: rangeWindow(range, Date.now()) }),
  );
  const [answer, setAnswer] = useState<{
    request: typeof request;
    reader: EventPageReader;
    page?: DeviceEventPage;
  }>();
  useEffect(() => {
    let current = true;
    async function load() {
      try {
        const page = await readEventPage({ ...request.window, deviceToken, after: request.after }, () => current);
        if (current) setAnswer({ request, reader: readEventPage, page });
      } catch {
        if (current) setAnswer({ request, reader: readEventPage });
      }
    }
    void load();
    return () => { current = false; };
  }, [deviceToken, request, readEventPage]);

  const settled = answer?.request === request && answer.reader === readEventPage;
  const page = settled ? answer.page : undefined;
  const rows = page?.results;
  const cursor = page?.hasMore === true && page.results.length > 0 && page.results.length <= EVENT_PAGE_SIZE &&
    page.endCursor !== request.after ? page.endCursor : undefined;
  const truncated = page && (page.hasMore !== false && !cursor || page.results.length > EVENT_PAGE_SIZE);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%', gap: spaceVar(1), fontSize: fontVar('sm') }}>
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: spaceVar(2) }}>
        <Button type="button" onClick={() => setRequest({ window: request.window })} disabled={!request.after}>{words.first}</Button>
        <Button type="button" onClick={() => { if (cursor) setRequest({ window: request.window, after: cursor }); }} disabled={!cursor}>{words.next}</Button>
        <Button type="button" onClick={() => setRequest({ window: rangeWindow(range, Date.now()) })}>{words.refresh}</Button>
      </div>
      <div style={{ overflow: 'auto' }} aria-busy={!settled} tabIndex={0} role="region" aria-label={words.log}>
        {!settled && <div role="status">{words.loading}</div>}
        {settled && !page && <div role="alert">{words.failed}</div>}
        {truncated && <div role="status">{words.truncated}</div>}
        {rows?.length === 0 && !truncated && <div role="status">{request.after ? words.end : words.empty}</div>}
        {rows && rows.length > 0 && (
          <table style={{ width: '100%', textAlign: 'start', overflowWrap: 'anywhere' }}>
            <thead><tr><th scope="col">{words.time}</th><th scope="col">{words.kind}</th><th scope="col">{words.source}</th></tr></thead>
            <tbody>
              {rows.slice(0, EVENT_PAGE_SIZE).map((row) => (
                <tr key={row.id}>
                  <td>{row.occurredTime ? <time dateTime={row.occurredTime}>{formatDateTime(row.occurredTime, zone)}</time> : '—'}</td>
                  <td>{words.kinds[row.eventType] ?? `${words.kind} ${row.eventType}`}</td>
                  <td>{row.source || '—'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </div>
  );
}
