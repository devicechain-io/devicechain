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
// wrap, and a card too small to carry them all gives up the statistic's name first, then says the
// coverage and the age as one sentence, and lets the figure shrink before it lets a line go.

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
// lines fit under the figure or must be said more briefly.
const LINE_ROOM_PX = 18;
const CHAR_PX = 7.5;
// What the age line ("12 min. ago") is taken to measure, in characters.
const AGE_CHARS = 16;

const line = {
  textAlign: 'center',
  fontSize: fontVar('sm'),
  color: css('muted-foreground'),
  overflowWrap: 'anywhere',
  minWidth: 0,
} as const;

type LineKey = 'caption' | 'coverage' | 'age' | 'refresh';
interface Item {
  key: LineKey;
  text: string;
  node?: ReactElement;
}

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

  // What goes under the figure, in order. The age and the failed-refresh notice are
  // part of the card, not the frame's footer: a small card has no footer, and they must stay.
  const hasAge = !Number.isNaN(asOf) && (figure.kind === 'value' || figure.reason === 'noData');
  const age = <Freshness at={asOf} />;
  const caption: Item | undefined = figure.kind === 'value' && stat !== 'count' ? { key: 'caption', text: strings.stats[stat] } : undefined;
  const coverage: Item | undefined = figure.kind === 'value' || figure.reason === 'noData' ? { key: 'coverage', text: coverageText } : undefined;
  const ageLine: Item | undefined = hasAge ? { key: 'age', text: 'x'.repeat(AGE_CHARS), node: age } : undefined;
  const refresh: Item | undefined = refreshFailed ? { key: 'refresh', text: strings.keptTotal } : undefined;
  const present = (...list: Array<Item | undefined>): Item[] => list.filter((l): l is Item => l !== undefined);
  // The coverage and the age said as one sentence when there is not room for two lines.
  const joinedLine: Item | undefined = coverage
    ? { key: 'coverage', text: `${coverage.text} · ${'x'.repeat(hasAge ? AGE_CHARS : 0)}`, node: hasAge ? <>{coverage.text} · {age}</> : undefined }
    : undefined;
  const items = present(caption, coverage, ageLine, refresh);
  const tiers = [items, present(coverage, ageLine, refresh), present(joinedLine, refresh)];

  const render = (shown: Item[]) =>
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
        style={line}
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
          <div style={{ flex: '0 0 auto', overflow: 'visible' }}>{render(items)}</div>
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
        // The lines go UNDER the figure while that leaves it two lines of the smallest readable size:
        // first all of them; then without the caption (the statistic's name, which the title and the
        // figure's unit already imply); then with the coverage and the age as one sentence. When even
        // that does not fit, the figure takes what is left and the lines stay whole: the text is what
        // must never be cut off. Each line is counted at the number of lines it wraps to in its room.
        const wrapsTo = (shown: Item[]) =>
          shown.reduce((n, l) => n + Math.max(1, Math.ceil((l.text.length * CHAR_PX * scale) / Math.max(1, size.width))), 0);
        const fits = (shown: Item[]) => size.height <= 0 || size.height - wrapsTo(shown) * lineRoom - bandRoom >= floor2;
        const shown = tiers.find(fits) ?? tiers[2]!;
        const readoutRoom = { width: size.width, height: Math.max(0, size.height - wrapsTo(shown) * lineRoom - bandRoom) };
        return (
          <div
            data-fleet-state="value"
            data-stat={stat}
            data-threshold-level={band?.level}
            title={band?.label}
            style={{
              display: 'flex',
              flexDirection: 'column',
              gap: spaceVar(1),
              justifyContent: 'safe center',
              height: '100%',
              overflow: 'hidden',
            }}
          >
            <div style={{ flex: '1 1 0', minHeight: 0, display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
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
            <div style={{ flex: '0 0 auto', minWidth: 0 }}>{render(shown)}</div>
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
