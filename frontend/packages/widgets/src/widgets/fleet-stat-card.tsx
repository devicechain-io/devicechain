// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The fleet mode of the stat card: ONE statistic of one measurement's latest reading across the
// devices of a group, device type or customer that the viewer may see. The figure is the server's
// total over those devices; under it the card says what it totals ("Sum · 50 devices") and, as soon
// as the total does not cover every visible device, how many it does ("48 of 50 devices, 2 stale").
//
// A fleet has no history here: no trend strip, no period comparison, no drill into one device. When
// nothing contributes the card says "No data" -- never a zero -- and when the read failed it says
// why, in the words of the refusal, and shows no figure. A refresh that failed in a way that may
// pass keeps the last total, dated, with a line saying it could not be refreshed.

import { useMemo } from 'react';

import {
  bandAt,
  css,
  FIT_MIN_FONT_PX,
  fontVar,
  formatValue,
  levelColor,
  optBoolean,
  optNumber,
  optString,
  optThresholds,
  spaceVar,
  useSeverityColors,
  WidgetFrame,
  WidgetFreshnessProvider,
  type WidgetFreshness,
} from '@devicechain/widget-sdk';
import type { WidgetInstance } from '@devicechain/dashboards';

import { fleetFigure, fleetStat, isCompleteCoverage, type FleetCardState } from '../fleet-stat-model';
import { fleetStatStrings } from '../fleet-stat-strings';
import { BAND_LABEL_ROOM_PX, BandLabel, LevelEmpty, LevelReadout } from '../level-readout';

// The room one line of caption under the figure needs, before the density scale.
const LINE_ROOM_PX = 20;
// The share of the width the figure is fitted to when the lines sit beside it.
const BESIDE_FIGURE_SHARE = 0.45;

// The total is aged on screen by the server's own instant, and never called stale by a threshold of
// its own: staleness here is the coverage, device by device.
const AGE_ONLY: WidgetFreshness = { at: undefined, staleAfterSeconds: undefined };

const line = {
  textAlign: 'center',
  fontSize: fontVar('sm'),
  color: css('muted-foreground'),
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  minWidth: 0,
} as const;

export function FleetStatCard({ widget, state }: { widget: WidgetInstance; state: FleetCardState | null }) {
  const severity = useSeverityColors();
  const strings = fleetStatStrings();
  const stat = fleetStat(widget);
  const thresholds = useMemo(() => optThresholds(widget.options, 'thresholds'), [widget.options]);
  const unitOption = optString(widget.options, 'unit');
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
  const partial = !isCompleteCoverage(value.coverage);
  const coverageText = strings.coverage(value.coverage.contributing, value.coverage.visibleMembers, value.coverage.stale, value.coverage.missing);

  if (figure.kind === 'empty') {
    // Nothing to total, and the card says what it did look at.
    return (
      <WidgetFrame title={title}>
        <div data-fleet-state={figure.reason} style={{ display: 'flex', flexDirection: 'column', height: '100%', justifyContent: 'center', gap: spaceVar(1) }}>
          <LevelEmpty message={figure.reason === 'noDevices' ? strings.noDevices : strings.noData} />
          {figure.reason === 'noData' ? <div data-fleet-coverage="partial" style={line}>{coverageText}</div> : null}
        </div>
      </WidgetFrame>
    );
  }

  const unit = unitOption ?? (stat === 'count' ? undefined : figure.unit ?? undefined);
  const band = bandAt(thresholds, figure.value);
  const bandLabel = showBandLabel ? band?.label : undefined;
  const caption = stat === 'count' ? strings.stats.count : `${strings.stats[stat]} · ${strings.devices(value.coverage.contributing)}`;

  const lines: Array<{ key: 'caption' | 'coverage' | 'refresh'; text: string }> = [{ key: 'caption', text: caption }];
  if (partial) lines.push({ key: 'coverage', text: coverageText });
  if (refreshFailed) lines.push({ key: 'refresh', text: strings.keptTotal });
  // Under a small card the caption and the coverage share one line ("Sum · 47 of 50 devices, 1 stale"):
  // the coverage is the part that must stay, the statistic's name rides with it.
  const joined = partial
    ? [{ key: 'coverage' as const, text: `${strings.stats[stat]} · ${coverageText}` }, ...lines.filter((l) => l.key === 'refresh')]
    : lines;

  const card = (
    <WidgetFrame title={title} sampleTime={value.asOf}>
      {({ size, scale }) => {
        const lineRoom = Math.round(LINE_ROOM_PX * scale);
        const bandRoom = bandLabel ? Math.round(scale * BAND_LABEL_ROOM_PX) : 0;
        const floor2 = 2 * Math.round(FIT_MIN_FONT_PX * scale);
        // The lines go UNDER the figure while that leaves it two lines of the smallest readable size;
        // then joined into fewer lines; and below that BESIDE it, joined and wrapped, so the smallest card
        // still shows the whole of what the total covers.
        const fits = (n: number) => size.height <= 0 || size.height - n * lineRoom - bandRoom >= floor2;
        const under = fits(lines.length) ? lines : fits(joined.length) ? joined : undefined;
        const beside = under === undefined;
        const shown = under ?? joined;
        const readoutRoom = beside
          ? { width: Math.round(size.width * BESIDE_FIGURE_SHARE), height: size.height }
          : { width: size.width, height: Math.max(0, size.height - shown.length * lineRoom - bandRoom) };
        const text = (
          <div style={beside ? { flex: '1 1 0', minWidth: 0, overflow: 'auto' } : undefined}>
            {shown.map((l) => (
              <div
                key={l.key}
                {...(l.key === 'caption' ? { 'data-fleet-caption': '' } : l.key === 'coverage' ? { 'data-fleet-coverage': 'partial' } : { 'data-fleet-refresh-failed': refreshFailed?.code, role: 'status' })}
                style={beside ? { ...line, textAlign: 'left', whiteSpace: 'normal', overflow: 'visible' } : { ...line, marginTop: l.key === 'caption' || l === shown[0] ? spaceVar(1) : undefined }}
              >
                {l.text}
              </div>
            ))}
          </div>
        );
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
              gap: beside ? spaceVar(2) : undefined,
              justifyContent: 'safe center',
              height: '100%',
              overflow: 'hidden',
            }}
          >
            <div style={beside ? { flex: '0 1 auto', minWidth: 0, display: 'flex', alignItems: 'center' } : { flex: '1 1 0', minHeight: 0, display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
              <LevelReadout
                text={formatValue(figure.value, stat === 'count' ? 0 : precision)}
                unit={unit}
                color={levelColor(severity, band?.level)}
                size={readoutRoom}
                scale={scale}
              />
            </div>
            {bandLabel ? <BandLabel label={bandLabel} /> : null}
            {text}
          </div>
        );
      }}
    </WidgetFrame>
  );
  return <WidgetFreshnessProvider freshness={AGE_ONLY}>{card}</WidgetFreshnessProvider>;
}
