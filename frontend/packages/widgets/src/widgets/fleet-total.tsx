// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The fleet total: ONE statistic of one measurement's latest reading across the devices of a group,
// device type or customer that the viewer may see. The figure is the server's total over those
// devices, in the server's unit; under it the card says how many devices stand behind it, once
// ("48 devices", or "48 of 50 devices, 2 stale" as soon as the total does not cover every visible
// device), and how old the reading is.
//
// A fleet has no history here: no trend strip, no period comparison, no drill into one device. When
// nothing contributes the card says "No data" -- never a zero -- and when the read failed it says
// why, in the words of the refusal, and shows no figure. A refresh that failed in a way that may
// pass keeps the last total, dated, with a line saying it could not be refreshed.
//
// What the card says about its coverage, its age and a failed refresh is never cut off: the lines
// wrap, and a card too small to carry them under the figure puts them beside it.

import { useMemo, type ReactElement } from 'react';

import {
  bandAt,
  css,
  FIT_MIN_FONT_PX,
  fontVar,
  Freshness,
  levelColor,
  optBoolean,
  optNumber,
  optString,
  optThresholds,
  spaceVar,
  useSeverityColors,
  viewerLocale,
  WidgetFrame,
  type AggregateStreamState,
  type WidgetProps,
} from '@devicechain/widget-sdk';
import type { WidgetInstance } from '@devicechain/dashboards';

import { fleetFigure, fleetStat, formatFleetFigure, type FleetCardState } from '../fleet-total-model';
import { coverageLine, fleetTotalStrings } from '../fleet-total-strings';
import { BAND_LABEL_ROOM_PX, BandLabel, LevelEmpty, LevelReadout } from '../level-readout';

// The room one line of text under the figure needs, before the density scale, and the width of one
// character of it: the card estimates how many lines a sentence wraps to, so it can tell whether the
// lines fit under the figure or must go beside it.
const LINE_ROOM_PX = 18;
const CHAR_PX = 7;
// What the age line ("12 min. ago") is taken to measure, in characters.
const AGE_CHARS = 16;
// The share of the width the figure is fitted to when the lines sit beside it.
const BESIDE_FIGURE_SHARE = 0.4;

const line = {
  textAlign: 'center',
  fontSize: fontVar('sm'),
  color: css('muted-foreground'),
  overflowWrap: 'anywhere',
  minWidth: 0,
} as const;

type LineKey = 'caption' | 'coverage' | 'age' | 'refresh';

export function FleetTotal({ widget, state }: { widget: WidgetInstance; state: FleetCardState | null }) {
  const severity = useSeverityColors();
  const strings = fleetTotalStrings();
  const stat = fleetStat(widget);
  const thresholds = useMemo(() => optThresholds(widget.options, 'thresholds'), [widget.options]);
  const precision = optNumber(widget.options, 'precision');
  const title = optString(widget.options, 'title') ?? optString(widget.options, 'measurement') ?? widget.datasource?.measurements?.[0];
  const showBandLabel = optBoolean(widget.options, 'showBandLabel');

  const said = (message: string, code?: string) => (
    <WidgetFrame title={title}>
      <div data-fleet-state={code ?? 'message'} style={{ display: 'contents' }}>
        <LevelEmpty message={message} />
      </div>
    </WidgetFrame>
  );

  if (state === null) return said(strings.incomplete, 'incomplete');
  if (stat === undefined) return said(strings.statNotForFleet, 'stat');
  if (state.status === 'unsupported') return said(strings.unsupportedSource, 'unsupported');
  if (state.status === 'loading') return said(strings.loading, 'loading');
  if (state.status === 'failed') return said(strings.refusal[state.code], state.code);

  const { value, refreshFailed } = state;
  const figure = fleetFigure(value, stat);
  const asOf = Date.parse(value.asOf);
  const coverageText = coverageLine(strings, value.coverage);

  // What goes under (or beside) the figure, in order. The age and the failed-refresh notice are
  // part of the card, not the frame's footer: a small card has no footer, and they must stay.
  const items: Array<{ key: LineKey; text: string; node?: ReactElement }> = [];
  if (figure.kind === 'value' && stat !== 'count') items.push({ key: 'caption', text: strings.stats[stat] });
  if (figure.kind === 'value' || figure.reason === 'noData') items.push({ key: 'coverage', text: coverageText });
  if (!Number.isNaN(asOf) && (figure.kind === 'value' || figure.reason === 'noData')) {
    items.push({ key: 'age', text: 'x'.repeat(AGE_CHARS), node: <Freshness at={asOf} /> });
  }
  if (refreshFailed) items.push({ key: 'refresh', text: strings.keptTotal });

  const render = (shown: typeof items, beside: boolean) =>
    shown.map((l) => (
      <div
        key={l.key}
        {...(l.key === 'caption'
          ? { 'data-fleet-caption': '' }
          : l.key === 'coverage'
            ? { 'data-fleet-coverage': value.coverage.stale === 0 && value.coverage.missing === 0 ? 'complete' : 'partial' }
            : l.key === 'age'
              ? { 'data-fleet-age': '' }
              : { 'data-fleet-refresh-failed': refreshFailed?.code, role: 'status' })}
        style={{ ...line, textAlign: beside ? 'left' : 'center' }}
      >
        {l.node ?? l.text}
      </div>
    ));

  if (figure.kind === 'empty') {
    // Nothing to total, and the card says what it did look at.
    return (
      <WidgetFrame title={title}>
        <div data-fleet-state={figure.reason} style={{ display: 'flex', flexDirection: 'column', height: '100%', justifyContent: 'center', gap: spaceVar(1) }}>
          <div style={{ flex: '1 1 0', minHeight: 0 }}>
            <LevelEmpty message={figure.reason === 'noDevices' ? strings.noDevices : strings.noData} />
          </div>
          <div style={{ flex: '0 0 auto', overflow: 'visible' }}>{render(items, false)}</div>
        </div>
      </WidgetFrame>
    );
  }

  const band = bandAt(thresholds, figure.value);
  const bandLabel = showBandLabel ? band?.label : undefined;
  const locale = viewerLocale();

  return (
    <WidgetFrame title={title}>
      {({ size, scale }) => {
        const lineRoom = Math.round(LINE_ROOM_PX * scale);
        const bandRoom = bandLabel ? Math.round(scale * BAND_LABEL_ROOM_PX) : 0;
        const floor2 = 2 * Math.round(FIT_MIN_FONT_PX * scale);
        const wrapsTo = (shown: typeof items, width: number) =>
          shown.reduce((n, l) => n + Math.max(1, Math.ceil((l.text.length * CHAR_PX * scale) / Math.max(1, width))), 0);
        // The lines go UNDER the figure while that leaves it two lines of the smallest readable
        // size; without the caption (the statistic's name, which the title and the figure's unit
        // already imply) when that is what it takes; and otherwise BESIDE it, wrapped, so the
        // smallest card still shows the whole of what the total covers.
        const fits = (shown: typeof items) => size.height <= 0 || size.height - wrapsTo(shown, size.width) * lineRoom - bandRoom >= floor2;
        const bare = items.filter((l) => l.key !== 'caption');
        const under = fits(items) ? items : fits(bare) ? bare : undefined;
        const beside = under === undefined;
        const shown = under ?? bare;
        const readoutRoom = beside
          ? { width: Math.round(size.width * BESIDE_FIGURE_SHARE), height: size.height }
          : { width: size.width, height: Math.max(0, size.height - wrapsTo(shown, size.width) * lineRoom - bandRoom) };
        return (
          <div
            data-fleet-state="value"
            data-stat={stat}
            data-fleet-layout={beside ? 'beside' : 'under'}
            data-threshold-level={band?.level}
            title={band?.label}
            style={{
              display: 'flex',
              flexDirection: beside ? 'row' : 'column',
              alignItems: beside ? 'center' : undefined,
              gap: spaceVar(beside ? 2 : 1),
              justifyContent: 'safe center',
              height: '100%',
              overflow: 'hidden',
            }}
          >
            <div style={beside ? { flex: '0 1 auto', minWidth: 0, display: 'flex', alignItems: 'center' } : { flex: '1 1 0', minHeight: 0, display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
              <LevelReadout
                text={formatFleetFigure(figure.value, precision, locale)}
                unit={figure.unit ?? undefined}
                color={levelColor(severity, band?.level)}
                size={readoutRoom}
                scale={scale}
              />
            </div>
            {bandLabel ? (
              <div style={{ textAlign: 'center', flex: '0 0 auto' }}>
                <BandLabel label={bandLabel} />
              </div>
            ) : null}
            <div style={beside ? { flex: '1 1 0', minWidth: 0 } : { flex: '0 0 auto', minWidth: 0 }}>{render(shown, beside)}</div>
          </div>
        );
      }}
    </WidgetFrame>
  );
}

// The registered widget: the card, handed the state of its total by the fleet feed.
export function FleetTotalWidget({ widget, data }: WidgetProps<AggregateStreamState>) {
  // The fleet feed hands the card its total as `fleet`; the aggregate stream state is the type every
  // aggregate widget is registered with, and a fleet total reads none of it.
  return <FleetTotal widget={widget} state={(data as unknown as { fleet?: FleetCardState | null }).fleet ?? null} />;
}
