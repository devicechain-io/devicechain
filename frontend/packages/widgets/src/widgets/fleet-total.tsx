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
// Coverage, computation age and refresh status wrap and stay reachable in a scrollable body.

import { useMemo } from 'react';

import {
  bandAt,
  css,
  fontVar,
  formatAge,
  levelColor,
  optBoolean,
  optNumber,
  optString,
  optThresholds,
  spaceVar,
  useFreshness,
  useSeverityColors,
  viewerLocale,
  WidgetFrame,
  type AggregateStreamState,
  type WidgetProps,
} from '@devicechain/widget-sdk';
import { formatUnit, type WidgetInstance } from '@devicechain/dashboards';

import { fleetFigure, fleetStat, formatFleetFigure, type FleetCardState } from '../fleet-total-model';
import { coverageLine, fleetTotalStrings } from '../fleet-total-strings';
import { BandLabel, LevelEmpty, LevelReadout } from '../level-readout';
import { Tooltip } from '../controls/tooltip';

const body = {
  display: 'flex',
  flexDirection: 'column',
  justifyContent: 'safe center',
  alignItems: 'stretch',
  gap: spaceVar(1),
  height: '100%',
  overflowY: 'auto',
} as const;

const line = {
  textAlign: 'center',
  fontSize: fontVar('sm'),
  color: css('muted-foreground'),
  overflowWrap: 'anywhere',
  minWidth: 0,
} as const;

function CalculationAge({ asOf }: { asOf: string }) {
  const at = Date.parse(asOf);
  const reading = useFreshness(Number.isFinite(at) ? at : undefined, undefined);
  if (!reading) return null;
  return <time dateTime={asOf}>{fleetTotalStrings().calculated(formatAge(reading.age))}</time>;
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
      <div data-fleet-state={code ?? 'message'} style={body}>
        <div style={{ flexShrink: 0 }}><LevelEmpty message={message} /></div>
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
  const band = figure.kind === 'value' ? bandAt(thresholds, figure.value) : undefined;
  const bandLabel = showBandLabel ? band?.label : undefined;
  const showCoverage = figure.kind === 'value' || figure.reason === 'noData';
  const locale = viewerLocale();

  return (
    <WidgetFrame title={title} severity={band?.level}>
      {({ size, scale }) => (
        <Tooltip text={band?.label}><div
          data-fleet-state={figure.kind === 'value' ? 'value' : figure.reason}
          data-stat={stat}
          data-threshold-level={band?.level}
          style={body}
        >
          <div style={{ flex: '0 0 auto' }}>
            {figure.kind === 'value' ? (
              <LevelReadout
                text={formatFleetFigure(figure.value, stat === 'count' ? 0 : precision, locale)}
                unit={formatUnit(figure.unit) || undefined}
                color={levelColor(severity, band?.level)}
                size={{ width: size.width, height: Math.round(size.height * 0.4) }}
                scale={scale}
              />
            ) : (
              <LevelEmpty message={figure.reason === 'noDevices' ? strings.noDevices : strings.noData} />
            )}
          </div>
          {bandLabel && <div style={{ textAlign: 'center', flexShrink: 0 }}><BandLabel label={bandLabel} /></div>}
          <div style={{ flexShrink: 0 }}>
            {figure.kind === 'value' && stat !== 'count' && (size.height === 0 || size.height >= 150 * scale) && (
              <div data-fleet-caption="" style={line}>{strings.stats[stat]}</div>
            )}
            {showCoverage && (
              <div data-fleet-coverage={value.coverage.stale === 0 && value.coverage.missing === 0 ? 'complete' : 'partial'} style={line}>
                {coverageLine(strings, value.coverage)}
              </div>
            )}
            <div data-fleet-age="" style={line}><CalculationAge asOf={value.asOf} /></div>
            <div data-fleet-refresh-failed={refreshFailed?.code} role="status" style={line}>
              {refreshFailed && strings.refusal[refreshFailed.code]}
            </div>
          </div>
        </div></Tooltip>
      )}
    </WidgetFrame>
  );
}

// The registered widget: the card, handed the state of its total by the fleet feed.
export function FleetTotalWidget({ widget, data }: WidgetProps<AggregateStreamState>) {
  // The fleet feed hands the card its total as `fleet`; the aggregate stream state is the type every
  // aggregate widget is registered with, and a fleet total reads none of it.
  return <FleetTotal widget={widget} state={(data as unknown as { fleet?: FleetCardState | null }).fleet ?? null} />;
}
