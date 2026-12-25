// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { RAW_MEASUREMENT_ROW_LIMIT, type WidgetInstance } from '@devicechain/dashboards';
import { css, fontVar, optString, spaceVar, viewerLocale, WidgetFrame } from '@devicechain/widget-sdk';
import type { ReactNode } from 'react';

import { DAY_SECONDS, type calendarDays, type histogramBins } from './distribution-model';
import { distributionStrings } from './distribution-strings';

type Status = 'loading' | 'chooseDevice' | 'chooseMeasurement' | 'rangeTooLarge' | 'unsupported' | 'forbidden' | 'failed';
export type DistributionView =
  | { status: Status }
  | { status: 'histogram'; measurement: string; bins: ReturnType<typeof histogramBins>; truncated: boolean }
  | { status: 'calendar'; measurement: string; days: ReturnType<typeof calendarDays> };

export function DistributionFrame({ widget, status, label, children }: {
  widget: WidgetInstance;
  status?: Status;
  label?: string;
  children?: ReactNode;
}) {
  const words = distributionStrings(viewerLocale());
  return (
    <WidgetFrame title={optString(widget.options, 'title')}>
      <div role={label ? 'region' : undefined} aria-label={label} tabIndex={label ? 0 : undefined}
        aria-busy={status === 'loading'} style={{ overflow: 'auto', width: '100%', height: '100%', fontSize: fontVar('sm') }}>
        {status ? <p role="status">{words[status]}</p> : children}
      </div>
    </WidgetFrame>
  );
}

const table = { width: '100%', borderSpacing: spaceVar(1), tableLayout: 'fixed' } as const;
const caption = { textAlign: 'start', color: css('muted-foreground'), marginBlockEnd: spaceVar(1) } as const;
const bars = { width: '100%', borderCollapse: 'collapse', textAlign: 'start' } as const;

export function Histogram({ widget, view }: { widget: WidgetInstance; view: Extract<DistributionView, { status: 'histogram' }> }) {
  const locale = viewerLocale();
  const words = distributionStrings(locale);
  const countFormat = new Intl.NumberFormat(locale);
  const valueFormat = new Intl.NumberFormat(locale, { maximumSignificantDigits: 7 });
  const scientific = new Intl.NumberFormat(locale, { maximumSignificantDigits: 7, notation: 'scientific' });
  const format = (value: number) => (Math.abs(value) >= 1e7 || (value !== 0 && Math.abs(value) < 1e-4)
    ? scientific : valueFormat).format(value);
  const limit = countFormat.format(RAW_MEASUREMENT_ROW_LIMIT);
  const peak = Math.max(1, ...view.bins.map((bin) => bin.count));
  return (
    <DistributionFrame widget={widget} label={words.counts}>
      {view.truncated && <p role="status" style={{ fontWeight: 600 }}>{words.truncated(limit)}</p>}
      {view.bins.length === 0 ? <p>{words.noReadings}</p> : (
        <table style={bars}>
          <caption style={caption}>{view.measurement} · {words.counts}</caption>
          <thead>
            <tr><th scope="col" style={{ textAlign: 'start' }}>{words.interval}</th><th scope="col" style={{ textAlign: 'start' }}>{words.counts}</th></tr>
          </thead>
          <tbody>
            {view.bins.map(({ from, to, count }, i) => {
              let lower = format(from);
              let upper = format(to);
              if (from !== to && lower === upper) {
                lower = String(from);
                upper = String(to);
              }
              const label = from === to ? lower : `[${lower}, ${upper}${i === view.bins.length - 1 ? ']' : ')'}`;
              return (
                <tr key={from}>
                  <th scope="row" style={{ textAlign: 'start', overflowWrap: 'anywhere', fontWeight: 400, paddingInlineEnd: spaceVar(2) }}>{label}</th>
                  <td style={{ width: '50%' }}>
                    <span aria-hidden="true" style={{ display: 'block', height: spaceVar(1), width: `${count / peak * 100}%`, background: css('primary') }} />
                    {countFormat.format(count)}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
      {!view.truncated && <p style={caption}>{words.scanLimit(limit)}</p>}
    </DistributionFrame>
  );
}

export function CalendarHeatmap({ widget, view }: { widget: WidgetInstance; view: Extract<DistributionView, { status: 'calendar' }> }) {
  const locale = viewerLocale();
  const words = distributionStrings(locale);
  const weekday = new Intl.DateTimeFormat(locale, { weekday: 'short', timeZone: 'UTC' });
  const date = new Intl.DateTimeFormat(locale, { month: 'short', day: 'numeric', timeZone: 'UTC' });
  const number = new Intl.NumberFormat(locale, { maximumSignificantDigits: 6 });
  const values = view.days.flatMap(({ value }) => value === null ? [] : [value]);
  const min = Math.min(...values);
  const max = Math.max(...values);
  const scale = Math.max(Math.abs(min), Math.abs(max), 1);
  const dayMs = DAY_SECONDS * 1000;
  const first = view.days[0].at;
  const leading = (new Date(first).getUTCDay() + 6) % 7;
  const monday = first - leading * dayMs;
  const weeks = Math.ceil((leading + view.days.length) / 7);
  return (
    <DistributionFrame widget={widget} label={`${view.measurement} · ${words.daily}`}>
      <table style={{ ...table, minWidth: '25rem' }}>
        <caption style={caption}>{view.measurement} · {words.daily}</caption>
        <thead>
          <tr>{Array.from({ length: 7 }, (_, column) => (
            <th key={column} scope="col">{weekday.format(monday + column * dayMs)}</th>
          ))}</tr>
        </thead>
        <tbody>
          {Array.from({ length: weeks }, (_, week) => (
            <tr key={week}>
              {Array.from({ length: 7 }, (_, column) => {
                const day = view.days[week * 7 + column - leading];
                if (!day) return <td key={column} />;
                const { at, value } = day;
                const shade = value === null || min === max ? 0 : (value / scale - min / scale) / (max / scale - min / scale);
                return (
                  <td key={column} style={{
                    border: `1px ${value === null ? 'dashed' : 'solid'} ${css('border')}`,
                    background: value === null ? undefined : `color-mix(in srgb, ${css('primary')} ${12 + 26 * shade}%, transparent)`,
                    textAlign: 'center', verticalAlign: 'top', padding: spaceVar(1), overflowWrap: 'anywhere',
                  }}>
                    <time dateTime={new Date(at).toISOString().slice(0, 10)} style={{ display: 'block', color: css('muted-foreground') }}>{date.format(at)}</time>
                    {value === null ? words.noReadings : number.format(value)}
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </DistributionFrame>
  );
}
