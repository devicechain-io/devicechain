// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The built-ins' settings panels are what they were before the editor read the registry.
//
// The registry cutover moved every word and every control decision out of console tables
// keyed by option name / widget id and into the descriptors. Nothing about that move is
// meant to change what an author SEES for a built-in — and a descriptor is data, so a
// labelId pointing at the wrong sentence, a helpId dropped from one widget's `maxRows`, a
// `control` declared on the wrong key, or a datasource policy that disagrees with the old
// channel sets all compile and pass every structural test.
//
// So the tables the console used to hold are reproduced here VERBATIM from the code they
// replaced, and each built-in's rendered panel is held to them: the same fields in the same
// order, each worded by the same message, the same enum choices and unset text, and the same
// data-source block. A deliberate change to a built-in's panel edits this file — that is the
// point: it is a decision, not a side effect of moving the wording.

import '@/i18n/config';
import i18n from '@/i18n/config';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  WIDGET_TYPES,
  type ConcreteSelector,
  type EnumOptionSpec,
  type KnownWidgetInstance,
  type WidgetType,
} from '@devicechain/dashboards';
import { builtinWidgetDescriptors, WIDGET_OPTIONS } from '@devicechain/widgets';

import { WidgetConfigPanel } from './WidgetConfigPanel';
import { enumChoiceLabel, enumPlaceholder, type MessageLookup } from './optionWording';
import { defaultWidgetRegistry } from './widgetRegistry';

vi.mock('./EntityPicker', () => ({
  EntityPicker: () => null,
  SharedDeviceTypeCatalogue: ({ children }: { children: unknown }) => children,
}));

afterEach(cleanup);

// ---- The legacy tables, as the console held them ------------------------------

const LEGACY_LABEL: Record<string, string> = {
  exactSeed: 'widgetLabelExactSeed',
  previousPeriodDelta: 'widgetLabelPreviousPeriod',
  deltaPolarity: 'widgetLabelDeltaPolarity',
  bucketStatistic: 'widgetLabelBucketStatistic',
  seriesType: 'widgetLabelTimeSeriesType',
  compareTo: 'widgetLabelCompareTo',
  pastDaysBand: 'widgetLabelPastDaysBand',
  pastDays: 'widgetLabelPastDays',
  bucketResolution: 'widgetLabelBucketResolution',
  fleetMaxAgeSeconds: 'widgetLabelFleetMaxAge',
  timeBrush: 'widgetLabelTimeBrush',
  title: 'widgetLabelTitle',
  text: 'widgetLabelText',
  url: 'widgetLabelImageUrl',
  alt: 'widgetLabelAltText',
  align: 'widgetLabelAlign',
  fontSize: 'widgetLabelFontSize',
  fit: 'widgetLabelFit',
  unit: 'widgetLabelUnit',
  min: 'widgetLabelMin',
  max: 'widgetLabelMax',
  precision: 'widgetLabelPrecision',
  measurement: 'widgetLabelMeasurement',
  colorBy: 'widgetMapColour',
  rotateByHeading: 'widgetMapHeading',
  labelMeasurement: 'widgetMapLabelMeasurement',
  showInstalledLocations: 'widgetMapInstalledLocations',
  clusterLocations: 'widgetMapClusterLocations',
  fixStaleAfterSeconds: 'widgetMapFixStale',
  geofenceTokens: 'widgetMapGeofenceTokens',
  tripPlayback: 'widgetMapTripPlayback',
  window: 'widgetLabelWindow',
  windowSeconds: 'widgetLabelWindowSeconds',
  staleAfterSeconds: 'widgetLabelStaleAfter',
  flashOnChange: 'widgetFlashOnChange',
  state: 'widgetLabelState',
  severity: 'widgetLabelSeverity',
  acknowledged: 'widgetLabelAcknowledged',
  maxRows: 'widgetLabelMaxRows',
  selectionTarget: 'widgetLabelTargetSlot',
  commandName: 'widgetCommandHeading',
  commandLabel: 'widgetCommandHeading',
  parameterSchema: 'widgetCommandHeading',
  tileUrl: 'widgetLabelTileUrl',
  attribution: 'widgetLabelAttribution',
  // Appended with the levels-and-indicators widgets; the table stays the record of every wording.
  style: 'widgetLabelLinearStyle',
  orientation: 'widgetLabelOrientation',
  readout: 'widgetLabelReadout',
  onAt: 'widgetLabelOnAt',
  // Appended with the command controls.
  parameter: 'widgetLabelParameter',
  step: 'widgetLabelStep',
  mode: 'widgetLabelControlMode',
  // Appended with the stat card and the categorical charts.
  stat: 'widgetLabelStat',
  sort: 'widgetLabelSort',
  // Appended with the fleet table and the per-device bar chart.
  groupBy: 'widgetLabelGroupBy',
  sortBy: 'widgetLabelSortBy',
  sortDescending: 'widgetLabelSortDescending',
  pageSize: 'widgetLabelPageSize',
  ageLagSeconds: 'widgetLabelAgeLag',
  columns: 'widgetLabelColumns',
  // Appended with the stat card trend and the fleet count.
  sparkline: 'widgetLabelSparkline',
  show: 'widgetLabelFleetShow',
  deviceType: 'widgetLabelAlarmSeverityType',
  // Appended with the building widget.
  buildingToken: 'widgetLabelBuilding',
  // Appended with the timeseries chart's event markers.
  markAlarms: 'widgetLabelMarkAlarms',
  markAlarmsScope: 'widgetLabelMarkAlarmsScope',
  markCommands: 'widgetLabelMarkCommands',
  markNotes: 'widgetLabelMarkNotes',
  // Appended with the multi-device compare chart.
  maxSeries: 'widgetLabelMaxSeries',
  // Appended with the history table.
  oldestFirst: 'widgetLabelOldestFirst',
  // Appended with the process symbol.
  symbol: 'widgetLabelScadaSymbol',
  energySymbol: 'widgetLabelEnergySymbol',
  showBandLabel: 'widgetLabelShowBandLabel',
  viewerFilters: 'widgetLabelViewerFilters',
  // Appended with the status grid.
  worstFirst: 'widgetLabelWorstFirst',
  openBoard: 'widgetLabelOpenBoard',
  openBoardSlot: 'widgetLabelOpenBoardSlot',
  // Appended with command review.
  confirmBeforeSend: 'widgetLabelCommandConfirmation',
  actualMeasurement: 'widgetLabelCommandActualMeasurement',
};

const LEGACY_HINT: Record<string, string | null> = {
  exactSeed: 'widgetHintExactSeed',
  confirmBeforeSend: 'widgetHintCommandConfirmation',
  actualMeasurement: 'widgetHintCommandActualMeasurement',
  previousPeriodDelta: 'widgetHintPreviousPeriod',
  deltaPolarity: 'widgetHintDeltaPolarity',
  bucketStatistic: 'widgetHintBucketStatistic',
  seriesType: 'widgetHintTimeSeriesType',
  compareTo: 'widgetHintCompareTo',
  pastDaysBand: 'widgetHintPastDaysBand',
  pastDays: 'widgetHintPastDays',
  bucketResolution: 'widgetHintBucketResolution',
  fleetMaxAgeSeconds: 'widgetHintFleetMaxAge',
  timeBrush: 'widgetHintTimeBrush',
  title: null,
  text: null,
  url: null,
  alt: null,
  align: null,
  fontSize: 'widgetHintFontSize',
  fit: null,
  unit: null,
  min: null,
  max: null,
  precision: 'widgetHintPrecision',
  measurement: 'widgetHintMeasurement',
  rotateByHeading: 'widgetMapHeadingHint',
  labelMeasurement: 'widgetMapLabelMeasurementHint',
  showInstalledLocations: 'widgetMapInstalledLocationsHint',
  clusterLocations: 'widgetMapClusterLocationsHint',
  fixStaleAfterSeconds: 'widgetMapFixStaleHint',
  geofenceTokens: 'widgetMapGeofenceTokensHint',
  tripPlayback: 'widgetMapTripPlaybackHint',
  window: 'widgetHintWindow',
  windowSeconds: 'widgetHintWindowSeconds',
  staleAfterSeconds: 'widgetHintStaleAfter',
  flashOnChange: 'widgetFlashOnChangeHint',
  state: 'widgetStateHint',
  severity: 'widgetSeverityHint',
  acknowledged: 'widgetAcknowledgedHint',
  maxRows: null,
  selectionTarget: 'widgetTargetSlotHint',
  commandName: 'widgetCommandFieldHint',
  commandLabel: 'widgetCommandFieldHint',
  parameterSchema: 'widgetCommandFieldHint',
  tileUrl: 'widgetTileUrlHint',
  attribution: 'widgetAttributionHint',
  style: null,
  orientation: null,
  readout: null,
  onAt: 'widgetHintOnAt',
  parameter: 'widgetHintControlParameter',
  step: 'widgetHintSliderStep',
  stat: 'widgetHintStat',
  sort: null,
  groupBy: 'widgetHintGroupBy',
  sortBy: 'widgetHintSortBy',
  sortDescending: null,
  pageSize: null,
  ageLagSeconds: 'widgetHintAgeLag',
  columns: 'widgetHintColumns',
  sparkline: 'widgetHintSparkline',
  show: 'widgetHintFleetShow',
  deviceType: 'widgetHintAlarmSeverityType',
  markAlarms: 'widgetHintMarkAlarms',
  markAlarmsScope: 'widgetHintMarkAlarmsScope',
  markCommands: 'widgetHintMarkCommands',
  markNotes: 'widgetHintMarkNotes',
  maxSeries: 'widgetHintMaxSeries',
  oldestFirst: null,
  symbol: 'widgetHintScadaSymbol',
  energySymbol: 'widgetHintEnergySymbol',
  viewerFilters: 'widgetHintViewerFilters',
  worstFirst: 'widgetHintWorstFirst',
};

const LEGACY_HINT_OVERRIDES: Partial<Record<WidgetType, Record<string, string>>> = {
  'alarm-table': { maxRows: 'widgetMaxRowsAlarmHint' },
  'command-button': { maxRows: 'widgetMaxRowsCommandHint' },
  'linear-gauge': { min: 'widgetHintScaleMin', max: 'widgetHintScaleMax' },
  'progress-ring': { min: 'widgetHintScaleMin', max: 'widgetHintScaleMax' },
  'level-gauge': { min: 'widgetHintScaleMin', max: 'widgetHintScaleMax' },
  battery: { min: 'widgetHintBatteryRange', max: 'widgetHintBatteryRange' },
  'command-slider': { min: 'widgetHintSliderRange', max: 'widgetHintSliderRange' },
  'timeseries-chart': { min: 'widgetHintChartAxisMin', max: 'widgetHintChartAxisMax' },
};

const LEGACY_ENUM_VALUE: Record<string, string> = {
  'deltaPolarity:higherIsBetter': 'widgetDeltaHigherIsBetter',
  'deltaPolarity:lowerIsBetter': 'widgetDeltaLowerIsBetter',
  'deltaPolarity:neutral': 'widgetDeltaNeutral',
  'bucketStatistic:avg': 'widgetStatAvg',
  'bucketStatistic:min': 'widgetStatMin',
  'bucketStatistic:max': 'widgetStatMax',
  'bucketStatistic:sum': 'widgetStatSum',
  'seriesType:line': 'widgetTimeSeriesLine',
  'seriesType:bar': 'widgetTimeSeriesBar',
  'seriesType:area': 'widgetTimeSeriesArea',
  'compareTo:previousPeriod': 'widgetComparePreviousPeriod',
  'compareTo:dayAgo': 'widgetCompareDayAgo',
  'compareTo:weekAgo': 'widgetCompareWeekAgo',
  'bucketStatistic:count': 'widgetStatCount',
  'bucketResolution:60': 'widgetBucketOneMinute',
  'bucketResolution:300': 'widgetBucketFiveMinutes',
  'bucketResolution:900': 'widgetBucketFifteenMinutes',
  'bucketResolution:3600': 'widgetBucketOneHour',
  'bucketResolution:21600': 'widgetBucketSixHours',
  'bucketResolution:86400': 'widgetBucketOneDay',
  'colorBy:none': 'widgetMapColourNone',
  'colorBy:measurement': 'widgetMapColourMeasurement',
  'colorBy:alarmSeverity': 'widgetMapColourAlarmSeverity',
  'colorBy:presence': 'widgetMapColourPresence',
  'state:ACTIVE': 'widgetAlarmStateActive',
  'state:CLEARED': 'widgetAlarmStateCleared',
  'severity:CRITICAL': 'widgetAlarmSeverityCritical',
  'severity:MAJOR': 'widgetAlarmSeverityMajor',
  'severity:MINOR': 'widgetAlarmSeverityMinor',
  'severity:WARNING': 'widgetAlarmSeverityWarning',
  'severity:INDETERMINATE': 'widgetAlarmSeverityIndeterminate',
  'acknowledged:true': 'widgetAlarmAckAcknowledged',
  'acknowledged:false': 'widgetAlarmAckUnacknowledged',
  'align:left': 'widgetAlignLeft',
  'align:center': 'widgetAlignCenter',
  'align:right': 'widgetAlignRight',
  'fit:contain': 'widgetFitContain',
  'fit:cover': 'widgetFitCover',
  'fit:fill': 'widgetFitFill',
  'style:bar': 'widgetLinearStyleBar',
  'style:thermometer': 'widgetLinearStyleThermometer',
  'orientation:horizontal': 'widgetOrientationHorizontal',
  'orientation:vertical': 'widgetOrientationVertical',
  'symbol:pump': 'widgetScadaPump',
  'symbol:valve': 'widgetScadaValve',
  'symbol:tank': 'widgetScadaTank',
  'symbol:motor': 'widgetScadaMotor',
  'symbol:fan': 'widgetScadaFan',
  'symbol:pipe': 'widgetScadaPipe',
  'symbol:sensor': 'widgetScadaSensor',
  'symbol:breaker': 'widgetScadaBreaker',
  'symbol:light': 'widgetScadaLight',
  'energySymbol:solar-panel': 'widgetScadaSolarPanel',
  'energySymbol:wind-turbine': 'widgetScadaWindTurbine',
  'energySymbol:generator': 'widgetScadaGenerator',
  'energySymbol:transformer': 'widgetScadaTransformer',
  'energySymbol:inverter': 'widgetScadaInverter',
  'energySymbol:grid': 'widgetScadaGrid',
  'energySymbol:meter': 'widgetScadaMeter',
  'energySymbol:heat-pump': 'widgetScadaHeatPump',
  'energySymbol:filter': 'widgetScadaFilter',
  'readout:value': 'widgetReadoutValue',
  'readout:percent': 'widgetReadoutPercent',
  'stat:avg': 'widgetStatAvg',
  'stat:min': 'widgetStatMin',
  'stat:max': 'widgetStatMax',
  'stat:sum': 'widgetStatSum',
  'stat:count': 'widgetStatCount',
  'stat:last': 'widgetStatLast',
  'sort:none': 'widgetSortNone',
  'sort:ascending': 'widgetSortAscending',
  'sort:descending': 'widgetSortDescending',
  'groupBy:measurement': 'widgetGroupByMeasurement',
  'groupBy:device': 'widgetGroupByDevice',
  'show:attention': 'widgetFleetShowAttention',
  'show:devices': 'widgetFleetShowDevices',
  'mode:slider': 'widgetControlModeSlider',
  'mode:stepper': 'widgetControlModeStepper',
  'markAlarmsScope:series': 'widgetMarkAlarmsScopeSeries',
  'markAlarmsScope:device': 'widgetMarkAlarmsScopeDevice',
};

const LEGACY_ENUM_PLACEHOLDER: Record<string, string> = {
  deltaPolarity: 'widgetPlaceholderDefault',
  bucketStatistic: 'widgetPlaceholderDefault',
  seriesType: 'widgetPlaceholderDefault',
  compareTo: 'widgetPlaceholderNone',
  bucketResolution: 'widgetBucketAuto',
  colorBy: 'widgetPlaceholderDefault',
  state: 'widgetPlaceholderAny',
  severity: 'widgetPlaceholderAny',
  acknowledged: 'widgetPlaceholderAny',
  align: 'widgetPlaceholderDefault',
  fit: 'widgetPlaceholderDefault',
  style: 'widgetPlaceholderDefault',
  orientation: 'widgetPlaceholderDefault',
  symbol: 'widgetPlaceholderDefault',
  energySymbol: 'widgetPlaceholderDefault',
  readout: 'widgetPlaceholderDefault',
  stat: 'widgetPlaceholderDefault',
  sort: 'widgetPlaceholderDefault',
  groupBy: 'widgetPlaceholderDefault',
  show: 'widgetPlaceholderDefault',
  mode: 'widgetPlaceholderDefault',
  // Unset is NOT a neutral default here: it is the whole device, what charts saved before the option do.
  markAlarmsScope: 'widgetPlaceholderWholeDevice',
};

// Options added to a built-in's panel after the cutover that reuse a key the tables above already
// word for a DIFFERENT widget, so the name-keyed tables cannot word them. Each is held to its own
// wording here, per widget type, exactly as a legacy option is held to the tables: a deliberate
// addition to the panel, written down. The alarm table's `groupBy` (none | deviceType) shares its
// name with the bar chart's (measurement | device) and nothing else.
const LABEL_OVERRIDES: Partial<Record<WidgetType, Record<string, string>>> = {
  'alarm-table': { groupBy: 'widgetLabelAlarmGroupBy' },
  'timeseries-chart': { groupBy: 'widgetLabelSeriesBy' },
  // The history table pages rows, not devices.
  'history-table': { pageSize: 'widgetLabelRowsPerPage' },
};
const HINT_OVERRIDES: Partial<Record<WidgetType, Record<string, string>>> = {
  'alarm-table': { groupBy: 'widgetHintAlarmGroupBy' },
  'timeseries-chart': { groupBy: 'widgetHintSeriesBy' },
  // The process symbol's "on" covers a pump, a valve, a breaker and a light, not only a light.
  'scada-symbol': { onAt: 'widgetHintScadaOnAt' },
  // A fleet total's statistic is a total over devices, not a figure of a time span.
  'fleet-total': { stat: 'widgetHintFleetStat' },
  building: { buildingToken: 'widgetHintBuilding' },
};
const ENUM_VALUE_OVERRIDES: Partial<Record<WidgetType, Record<string, string>>> = {
  'alarm-table': { 'groupBy:none': 'widgetAlarmGroupByNone', 'groupBy:deviceType': 'widgetAlarmGroupByDeviceType' },
};

const LEGACY_CUSTOM: Record<string, 'command' | 'slot'> = {
  selectionTarget: 'slot',
  commandName: 'command',
  commandLabel: 'command',
  parameterSchema: 'command',
};

// The legacy field list: schema order, custom-control keys collapsed into one field.
function legacyFieldIds(type: WidgetType): string[] {
  const seen = new Set<string>();
  const ids: string[] = [];
  for (const key of Object.keys(WIDGET_OPTIONS[type])) {
    const custom = LEGACY_CUSTOM[key];
    if (custom) {
      if (!seen.has(custom)) ids.push(custom);
      seen.add(custom);
    } else {
      ids.push(key);
    }
  }
  // title led, above the data-source block; everything else followed it.
  return [...ids.filter((id) => id === 'title'), ...ids.filter((id) => id !== 'title')];
}

// ---- Harness -----------------------------------------------------------------

const tr = (key: string) => i18n.t(key, { ns: 'dashboards' });
const lookup: MessageLookup = (id) => (i18n.exists(id, { ns: 'dashboards' }) ? tr(id) : undefined);

function renderPanel(type: WidgetType, datasource?: ConcreteSelector) {
  const widget: KnownWidgetInstance = {
    id: 'w1',
    type,
    layout: { base: { mode: 'grid' as const, col: 0, row: 0, cols: 4, rows: 4 } },
    options: {},
  };
  render(
    <WidgetConfigPanel
      widget={widget}
      datasource={datasource}
      onChange={vi.fn()}
      onDatasource={vi.fn()}
      onScope={vi.fn()}
      onClose={vi.fn()}
    />,
  );
}

// Removes each expected string once, in turn; what is left is text the legacy panel did not show.
function residue(text: string, expected: string[]): string {
  let rest = text;
  for (const e of expected) {
    const at = rest.indexOf(e);
    expect(at, `"${e}" missing from "${text}"`).toBeGreaterThanOrEqual(0);
    rest = rest.slice(0, at) + rest.slice(at + e.length);
  }
  return rest.trim();
}

describe.each([...WIDGET_TYPES])('the %s settings panel matches the pre-registry editor', (type) => {
  const descriptor = defaultWidgetRegistry().descriptor(type)!;

  it('shows the same fields, in the same order', () => {
    renderPanel(type);
    const ids = screen
      .queryAllByTestId(/^widget-option-field-/)
      .map((el) => el.getAttribute('data-testid')!.replace('widget-option-field-', ''));
    expect(ids).toEqual(legacyFieldIds(type));
  });

  it('words each generic field with the same label, hint and unset text — and nothing else', () => {
    renderPanel(type);
    for (const [key, spec] of Object.entries(WIDGET_OPTIONS[type])) {
      if (LEGACY_CUSTOM[key]) continue;
      // A list option post-dates the legacy editor, so there is no legacy wording to match;
      // WidgetConfigPanel.list.test.tsx owns its controls and their text.
      if (spec.kind === 'list') continue;
      const field = screen.getByTestId(`widget-option-field-${key}`);
      const hint = HINT_OVERRIDES[type]?.[key] ?? LEGACY_HINT_OVERRIDES[type]?.[key] ?? LEGACY_HINT[key];
      const expected = [tr(LABEL_OVERRIDES[type]?.[key] ?? LEGACY_LABEL[key])];
      if (spec.kind === 'enum') expected.push(tr(LEGACY_ENUM_PLACEHOLDER[key]));
      if (hint) expected.push(tr(hint));
      expect(residue(field.textContent ?? '', expected), `${type}.${key}`).toBe('');
    }
  });

  it('labels each enum choice with the same message', () => {
    for (const [key, spec] of Object.entries(descriptor.options)) {
      if (spec.kind !== 'enum') continue;
      for (const value of spec.values) {
        const id = ENUM_VALUE_OVERRIDES[type]?.[`${key}:${value}`] ?? LEGACY_ENUM_VALUE[`${key}:${value}`];
        expect(enumChoiceLabel(spec, value, lookup), `${type}.${key}:${value}`).toBe(tr(id));
      }
      expect(enumPlaceholder(spec as EnumOptionSpec, lookup, i18n.getFixedT(null, 'dashboards'))).toBe(
        tr(LEGACY_ENUM_PLACEHOLDER[key]),
      );
    }
  });

  // The datasource block follows the built-in descriptor's binding mode and channel. (A fleet total
  // is newer than the pre-registry editor: it has no device kind to choose and names no measurements
  // on its source, which WidgetConfigPanel.fleet.test.tsx pins.)
  it.skipIf(type === 'fleet-total')('offers the same data-source block', () => {
    const { channel, datasource } = builtinWidgetDescriptors[type];
    renderPanel(type, { kind: 'device', deviceToken: '', measurements: [] });
    if (datasource.mode === 'none') {
      expect(screen.queryByText(tr('widgetLabelKind'))).toBeNull();
      return;
    }
    const heading =
      channel === 'control'
        ? 'widgetLabelTargetDevice'
        : channel === 'alarm'
          ? 'widgetLabelScope'
          : 'widgetLabelDataSource';
    expect(screen.getByText(tr(heading))).toBeTruthy();
    // (aggregate, like measurement, names the measurements it reads)
    // A deliberate change since the pre-registry editor: the presence widgets read device-state, so
    // they name no measurements.
    const presence = type === 'device-status' || type === 'online-doughnut';
    const showMeasurements = channel !== 'alarm' && channel !== 'control' && channel !== 'location' && !presence;
    expect(screen.queryByText(tr('widgetLabelMeasurements')) !== null, 'measurements field').toBe(showMeasurements);

    // Open the kind picker and see which kinds it offers.
    const kindField = screen.getByText(tr('widgetLabelKind')).closest('div')!.parentElement!;
    fireEvent.click(within(kindField).getAllByRole('button')[0]);
    // A deliberate change since the pre-registry editor: a telemetry widget that shows readings by
    // measurement name shows ONE device (a group would mix its devices' readings), so only the
    // fleet widgets -- the fleet table, the fleet count, the online doughnut, the bar chart and the time-series chart, whose
    // one-bar-or-line-per-device modes read a group -- are offered a group, beside the alarm and map widgets.
    const fleet = type === 'fleet-table' || type === 'bar-chart' || type === 'fleet-count' || type === 'timeseries-chart' || type === 'online-doughnut' || type === 'status-grid';
    const takesGroup = channel === 'alarm' || channel === 'location' || (channel === 'measurement' && fleet);
    expect(screen.queryByText(tr('widgetKindAnchor')) !== null, 'anchor kind offered').toBe(takesGroup);
  });
});
