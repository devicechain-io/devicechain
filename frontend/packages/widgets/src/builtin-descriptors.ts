// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The portable descriptor of every built-in widget — pure data, React-free, importing no
// component. The headless validators read the catalog built from these without ever
// loading a widget; builtin-registry.ts pairs each descriptor with its component.
//
// 🔑 THE SOURCE OF TRUTH. A built-in's channel, option schema, defaults and binding policy are
// declared here, once, as data. Nothing else in this package keeps an id-keyed table of them:
// the by-id option view (WIDGET_OPTIONS) is a read-only projection of these descriptors.
//
// Every built-in carries version 1.0.0: a per-widget release number, NOT the platform
// version. It is bumped only on a rendering change worth surfacing to an author, so a
// platform release does not make every board look "authored with an older widget".

import { SEVERITY_LEVELS } from '@devicechain/widget-sdk';
import { BUCKET_RESOLUTIONS, BUCKET_RESOLUTION_LABELS, BUCKET_STATS, MAX_PAST_DAYS, MIN_PAST_DAYS, TIME_SERIES_COMPARISONS, TIME_SERIES_TYPES } from './reading-options';
import { ENERGY_SYMBOLS } from './scada-model';
import {
  createWidgetCatalog,
  defineWidgetDescriptor,
  type BuiltinWidgetId,
  type OptionSpec,
  type WidgetChannel,
  type WidgetDescriptor,
  type WidgetOptionSpecs,
} from '@devicechain/dashboards';

export const IMAGE_HOTSPOT_LIMIT = 32;

// ---- The doc-free runtime form ----------------------------------------------
// These descriptors carry no option `doc` (it lives in builtin-option-docs.ts; see there for
// why). The public `OptionSpec` keeps `doc: string` -- an extension author must write one, and a
// reader of any descriptor this package publishes gets one -- so the runtime form is typed here:
// a spec is declared against RuntimeOptionSpec, which FORBIDS a doc (one creeping back is a
// compile error), and the descriptor is typed as its documented counterpart so it plugs into
// the registry and defineWidget unchanged. That type claims a doc the value does not hold; it
// never leaves this package except as `builtinWidgetDefinitionsWithoutDocs`, whose name says so.
type Undocumented<S> = S extends { kind: 'list'; item: infer I }
  ? Omit<S, 'doc' | 'item'> & { doc?: never; item: { readonly [K in keyof I]: Undocumented<I[K]> } }
  : Omit<S, 'doc'> & { doc?: never };
type RuntimeOptionSpec = Undocumented<OptionSpec>;

type Documented<S> = S extends { item: infer I }
  ? Omit<S, 'item'> & { readonly doc: string; readonly item: { readonly [K in keyof I]: Documented<I[K]> } }
  : S & { readonly doc: string };
export type DocumentedSpecs<S> = { readonly [K in keyof S]: Documented<S[K]> };
type AsSpecs<S> = DocumentedSpecs<S> extends infer D extends WidgetOptionSpecs ? D : never;

const defineRuntimeDescriptor = defineWidgetDescriptor as unknown as <
  const C extends WidgetChannel,
  const S extends Readonly<Record<string, RuntimeOptionSpec>>,
>(
  descriptor: Omit<WidgetDescriptor<C, AsSpecs<S>>, 'options'> & { options: S },
) => WidgetDescriptor<C, AsSpecs<S>>;

// ---- Shared option specs ----------------------------------------------------
// Declared once and referenced by each widget that reads them, so the same key always
// carries the same type and bounds. They are still listed PER WIDGET below rather than
// merged in from a base: which widget reads which option is the fact this table exists
// to record, and a base object would hide it.

const TITLE = {
  kind: 'string',
  labelId: 'widgetLabelTitle',
} as const satisfies RuntimeOptionSpec;

// gauge and latest-card fall back to the displayed measurement's name when no title is set.
const TITLE_OR_MEASUREMENT = {
  kind: 'string',
  labelId: 'widgetLabelTitle',
} as const satisfies RuntimeOptionSpec;

// toFixed()'s domain is 0..100 — outside it throws a RangeError, which would take the
// whole widget subtree down rather than degrading.
const PRECISION = {
  kind: 'number',
  integer: true,
  min: 0,
  max: 100,
  labelId: 'widgetLabelPrecision',
  helpId: 'widgetHintPrecision',
} as const satisfies RuntimeOptionSpec;

// Where a measurement crosses from one severity to the next. A threshold STARTS a band that
// runs to the next threshold's value, so "overheat above 105" is one entry and "low fuel below
// 15" is two (critical from 0, normal from 15). `level` is a severity NAME that the theme turns
// into a colour; there is deliberately no colour field, so a board cannot carry a hex value
// that ignores dark mode or the host's theme. Optional with no default: absent means no bands,
// exactly as before the option existed, so it needs no optionsVersion bump.
const THRESHOLDS = {
  kind: 'list',
  maxItems: 12,
  labelId: 'widgetLabelThresholds',
  helpId: 'widgetHintThresholds',
  item: {
    value: {
      kind: 'number',
      required: true,
      labelId: 'widgetLabelThresholdValue',
    },
    level: {
      kind: 'enum',
      required: true,
      values: SEVERITY_LEVELS,
      labelId: 'widgetLabelThresholdLevel',
      valueLabelIds: {
        normal: 'widgetSeverityNormal',
        warning: 'widgetSeverityWarning',
        minor: 'widgetSeverityMinor',
        major: 'widgetSeverityMajor',
        critical: 'widgetSeverityCritical',
      },
      placeholderId: 'widgetPlaceholderThresholdLevel',
    },
    label: {
      kind: 'string',
      labelId: 'widgetLabelThresholdLabel',
    },
  },
} as const satisfies RuntimeOptionSpec;

const FLASH_ON_CHANGE = {
  kind: 'boolean',
  labelId: 'widgetFlashOnChange',
  helpId: 'widgetFlashOnChangeHint',
} as const satisfies RuntimeOptionSpec;

// Read by MeasurementConnectedWidget for every measurement-channel widget, and declared on
// each one that binds a datasource. It is NOT declared on label/image, which carry no
// datasource at all, so there is no stream for it to size.
//
// It bounds the RETAINED buffer, not what is drawn: useMeasurementStream keeps `latest`
// per measurement unconditionally and trims only `samples`. Only the chart draws
// `samples`, so on a card, gauge or table this is a memory bound with no visible effect —
// declared because the renderer honors it, documented so nobody expects it to show.
//
// The trim is GLOBAL across the widget's measurements, not per measurement: `samples` is
// one interleaved list, so a chart drawing N series retains roughly window/N of each. An
// earlier version of this doc said "per measurement", and a caller sized a window off it
// and got half the history it intended.
const WINDOW = {
  kind: 'number',
  integer: true,
  min: 1,
  labelId: 'widgetLabelWindow',
  helpId: 'widgetHintWindow',
} as const satisfies RuntimeOptionSpec;

// Read by the frame, not by the widget: with it set, a widget whose newest sample is older than
// this many seconds is greyed out under a "stale" badge. Unset is the DEFAULT and means age
// only -- there is no built-in threshold, because any number would paint a sparse fleet stale.
const STALE_AFTER_SECONDS = {
  kind: 'number',
  integer: true,
  min: 1,
  labelId: 'widgetLabelStaleAfter',
  helpId: 'widgetHintStaleAfter',
} as const satisfies RuntimeOptionSpec;

// The oldest a device's latest reading may be and still count toward a fleet total.
const FLEET_MAX_AGE = {
  kind: 'number',
  integer: true,
  min: 60,
  max: 604800,
  labelId: 'widgetLabelFleetMaxAge',
  helpId: 'widgetHintFleetMaxAge',
} as const satisfies RuntimeOptionSpec;

const UNIT = {
  kind: 'string',
  labelId: 'widgetLabelUnit',
} as const satisfies RuntimeOptionSpec;

// The two ends of a level widget's scale. REQUIRED, with no default on the descriptor: a tank
// or a thermometer drawn against a range nobody chose reads a wrong value as a plausible one,
// so a widget without both ends says so instead of drawing (see level-reading.ts). The
// greater-than constraint on each descriptor keeps the pair ordered.
const SCALE_MIN = {
  kind: 'number',
  required: true,
  labelId: 'widgetLabelMin',
  helpId: 'widgetHintScaleMin',
} as const satisfies RuntimeOptionSpec;

const SCALE_MAX = {
  kind: 'number',
  required: true,
  labelId: 'widgetLabelMax',
  helpId: 'widgetHintScaleMax',
} as const satisfies RuntimeOptionSpec;

// The command a control sends. The three keys are the command-vocabulary triple the console's
// command picker writes at once (the command button declares the same three), so picking a
// command in the editor bakes its key, label and parameter schema here too.
const COMMAND_CONFIRMATION = {
  kind: 'boolean',
  labelId: 'widgetLabelCommandConfirmation',
  helpId: 'widgetHintCommandConfirmation',
} as const;

const COMMAND_ACTUAL_MEASUREMENT = {
  kind: 'string',
  control: 'command-actual-measurement',
  labelId: 'widgetLabelCommandActualMeasurement',
  helpId: 'widgetHintCommandActualMeasurement',
} as const;

const CONTROL_COMMAND_NAME = {
  kind: 'string',
  required: true,
  labelId: 'widgetCommandHeading',
  helpId: 'widgetCommandFieldHint',
  control: 'command-vocabulary',
} as const satisfies RuntimeOptionSpec;

const CONTROL_COMMAND_LABEL = {
  kind: 'string',
  labelId: 'widgetCommandHeading',
  helpId: 'widgetCommandFieldHint',
  control: 'command-vocabulary',
} as const satisfies RuntimeOptionSpec;

const CONTROL_PARAMETER_SCHEMA = {
  kind: 'string',
  format: 'json',
  labelId: 'widgetCommandHeading',
  helpId: 'widgetCommandFieldHint',
  control: 'command-vocabulary',
} as const satisfies RuntimeOptionSpec;

const CONTROL_PARAMETER = {
  kind: 'string',
  labelId: 'widgetLabelParameter',
  helpId: 'widgetHintControlParameter',
} as const satisfies RuntimeOptionSpec;

const MEASUREMENT = {
  kind: 'string',
  labelId: 'widgetLabelMeasurement',
  helpId: 'widgetHintMeasurement',
} as const satisfies RuntimeOptionSpec;

const ALARM_STATE = {
  kind: 'enum',
  values: ['ACTIVE', 'CLEARED'],
  labelId: 'widgetLabelState',
  helpId: 'widgetStateHint',
  valueLabelIds: { ACTIVE: 'widgetAlarmStateActive', CLEARED: 'widgetAlarmStateCleared' },
  placeholderId: 'widgetPlaceholderAny',
} as const satisfies RuntimeOptionSpec;

const ALARM_SEVERITY = {
  kind: 'enum',
  values: ['CRITICAL', 'MAJOR', 'MINOR', 'WARNING', 'INDETERMINATE'],
  labelId: 'widgetLabelSeverity',
  helpId: 'widgetSeverityHint',
  valueLabelIds: { CRITICAL: 'widgetAlarmSeverityCritical', MAJOR: 'widgetAlarmSeverityMajor', MINOR: 'widgetAlarmSeverityMinor', WARNING: 'widgetAlarmSeverityWarning', INDETERMINATE: 'widgetAlarmSeverityIndeterminate' },
  placeholderId: 'widgetPlaceholderAny',
} as const satisfies RuntimeOptionSpec;

// Stored as the STRING 'true'/'false', not a boolean — alarmSubscription() reads it with
// optString and maps it through parseAcknowledged, so a real boolean here is read as
// undefined and the filter silently disappears. Typed as an enum of those two strings so
// that mistake is an error rather than a no-op.
const ALARM_ACKNOWLEDGED = {
  kind: 'enum',
  values: ['true', 'false'],
  labelId: 'widgetLabelAcknowledged',
  helpId: 'widgetAcknowledgedHint',
  valueLabelIds: { true: 'widgetAlarmAckAcknowledged', false: 'widgetAlarmAckUnacknowledged' },
  placeholderId: 'widgetPlaceholderAny',
} as const satisfies RuntimeOptionSpec;

const SHOW_BAND_LABEL = {
  kind: 'boolean',
  labelId: 'widgetLabelShowBandLabel',
} as const satisfies RuntimeOptionSpec;

const BOARD_LINK_OPTIONS = {
  openBoard: { kind: 'string', labelId: 'widgetLabelOpenBoard' },
  openBoardSlot: { kind: 'string', labelId: 'widgetLabelOpenBoardSlot' },
} as const satisfies Record<string, RuntimeOptionSpec>;

const SELECTION_TARGET = {
  kind: 'string',
  labelId: 'widgetLabelTargetSlot',
  helpId: 'widgetTargetSlotHint',
  control: 'slot-target',
} as const satisfies RuntimeOptionSpec;


// Each widget's `layout` is its size contract, in SQUARE cells. A cell is never smaller than the
// grid's minCellSize (56 px by default; a narrower board reflows instead), so a span is a
// readable size by construction, and the minimums below are sized at that smallest cell, with
// 8 px gutters: n cells cover 64n - 8 px, so 2 is 120 px, 3 is 184 px and 4 is 248 px. On a wider
// screen the cells stretch and every widget only grows.
//
// The minimums are the smallest box in which the widget's parts all fit with room to spare:
// height is usually the binding constraint, since the frame header costs ~34-50 px before the
// widget's own content. The defaults are what a freshly added widget takes. A maximum is
// declared only where the content stops filling the box (a single value, a dial, a button, a
// one-line selector); a chart, table, map or image fills a whole wall, so it has none, and a
// label's column limit is set past any authored column count.

const VERSION = '1.0.0';
const ALL_SELECTORS = ['device', 'anchor', 'slot'] as const;
// A telemetry widget that shows readings keyed by measurement name shows ONE device: bound to a group,
// two devices reporting the same name would overwrite each other in it. Only the fleet widgets (the
// fleet table, a bar chart with one bar per device) take a group, and the runtime refuses a group
// that reaches any other one some other way (a host binding, a hand-edited definition).
const ONE_DEVICE = ['device', 'slot'] as const;
const NO_DATASOURCE = { mode: 'none' } as const;

// The alarm filters are read by both alarm widgets from the same option keys.
const ALARM_FILTERS = {
  state: { option: 'state' },
  severity: { option: 'severity' },
  acknowledged: { option: 'acknowledged' },
} as const;

// The timeseries chart's window, as a SPAN. Unset, the chart follows the board's time range (which
// a viewer can change from the header); set, it is PINNED to this span whatever the viewer picks,
// which is what a "last 5 minutes" strip on a wall board wants. The bounds are the board range's:
// a minute to a week.
// The timeseries chart's event markers: off unless asked, and optional with no default, so a chart
// saved before they existed needs no optionsVersion bump.
const MARK_ALARMS = {
  kind: 'boolean',
  labelId: 'widgetLabelMarkAlarms',
  helpId: 'widgetHintMarkAlarms',
} as const satisfies RuntimeOptionSpec;

// Which alarms the chart draws. Unset means 'device' (every alarm on the chart's device), which is
// what a chart saved before this option existed does; a chart added from the palette starts at
// 'series' (descriptor defaults below), so it draws only the alarms about what it charts.
const MARK_ALARMS_SCOPE = {
  kind: 'enum',
  values: ['series', 'device'],
  labelId: 'widgetLabelMarkAlarmsScope',
  helpId: 'widgetHintMarkAlarmsScope',
  valueLabelIds: { series: 'widgetMarkAlarmsScopeSeries', device: 'widgetMarkAlarmsScopeDevice' },
  placeholderId: 'widgetPlaceholderWholeDevice',
} as const satisfies RuntimeOptionSpec;

const MARK_COMMANDS = {
  kind: 'boolean',
  labelId: 'widgetLabelMarkCommands',
  helpId: 'widgetHintMarkCommands',
} as const satisfies RuntimeOptionSpec;

const MARK_NOTES = {
  kind: 'boolean',
  labelId: 'widgetLabelMarkNotes',
  helpId: 'widgetHintMarkNotes',
} as const satisfies RuntimeOptionSpec;

// The timeseries chart's value-axis ends: optional, with no default, so the axis is ECharts' own
// unless the author frames it. An end is reached, never clipped at: a reading beyond it widens the
// axis. A 92 °C engine on an axis from zero is a flat line at the top of an empty tile; framed at
// 70..130 it sits where its overheat edge can be seen above it.
const CHART_AXIS_MIN = {
  kind: 'number',
  labelId: 'widgetLabelMin',
  helpId: 'widgetHintChartAxisMin',
} as const satisfies RuntimeOptionSpec;

const CHART_AXIS_MAX = {
  kind: 'number',
  labelId: 'widgetLabelMax',
  helpId: 'widgetHintChartAxisMax',
} as const satisfies RuntimeOptionSpec;

// The compare mode's line limit: optional, no default stored (the chart's own applies), whole numbers.
// The ceiling (MAX_SERIES_LIMIT, 12) is the compare model's and is applied when the chart reads the
// option, not declared here: the editor's own test drives each number option with a value spaced by its
// position in the schema, which a ceiling this low cannot take.
const MAX_SERIES = {
  kind: 'number',
  integer: true,
  min: 1,
  labelId: 'widgetLabelMaxSeries',
  helpId: 'widgetHintMaxSeries',
} as const satisfies RuntimeOptionSpec;

const WINDOW_SECONDS = {
  kind: 'number',
  integer: true,
  min: 60,
  max: 604800,
  labelId: 'widgetLabelWindowSeconds',
  helpId: 'widgetHintWindowSeconds',
} as const satisfies RuntimeOptionSpec;

const EXACT_SEED = {
  kind: 'boolean',
  labelId: 'widgetLabelExactSeed',
  helpId: 'widgetHintExactSeed',
} as const satisfies RuntimeOptionSpec;

const PREVIOUS_PERIOD = {
  kind: 'boolean',
  labelId: 'widgetLabelPreviousPeriod',
  helpId: 'widgetHintPreviousPeriod',
} as const satisfies RuntimeOptionSpec;

const BUCKET_STATISTIC = {
  kind: 'enum',
  values: BUCKET_STATS,
  labelId: 'widgetLabelBucketStatistic',
  helpId: 'widgetHintBucketStatistic',
  valueLabelIds: { avg: 'widgetStatAvg', min: 'widgetStatMin', max: 'widgetStatMax', sum: 'widgetStatSum', count: 'widgetStatCount' },
  placeholderId: 'widgetPlaceholderDefault',
} as const satisfies RuntimeOptionSpec;

const BUCKET_RESOLUTION = {
  kind: 'enum',
  values: BUCKET_RESOLUTIONS,
  labelId: 'widgetLabelBucketResolution',
  helpId: 'widgetHintBucketResolution',
  valueLabels: BUCKET_RESOLUTION_LABELS,
  valueLabelIds: {
    '60': 'widgetBucketOneMinute',
    '300': 'widgetBucketFiveMinutes',
    '900': 'widgetBucketFifteenMinutes',
    '3600': 'widgetBucketOneHour',
    '21600': 'widgetBucketSixHours',
    '86400': 'widgetBucketOneDay',
  },
  placeholderId: 'widgetBucketAuto',
  placeholder: 'Automatic',
} as const satisfies RuntimeOptionSpec;

// The categorical charts' shared options. Both draw the latest reading of each measurement the
// datasource names: the order is the datasource's own unless a sort is set.
const CATEGORY_SORT = {
  kind: 'enum',
  values: ['none', 'ascending', 'descending'],
  labelId: 'widgetLabelSort',
  valueLabelIds: { none: 'widgetSortNone', ascending: 'widgetSortAscending', descending: 'widgetSortDescending' },
  placeholderId: 'widgetPlaceholderDefault',
} as const satisfies RuntimeOptionSpec;

// A fleet table's per-column and per-column-threshold entries NAME their measurement, because a list
// item holds scalars only: one flat list per concern keeps each editable as a row, and a column
// without an entry keeps the datasource's name, the board's formatting and no bands.
// The measurement column a fleet table's list entry (a format, a band) applies to.
const FLEET_MEASUREMENT = {
  kind: 'string',
  required: true,
  labelId: 'widgetLabelMeasurement',
} as const satisfies RuntimeOptionSpec;

const FLEET_COLUMNS = {
  kind: 'list',
  maxItems: 24,
  labelId: 'widgetLabelColumns',
  helpId: 'widgetHintColumns',
  item: {
    measurement: FLEET_MEASUREMENT,
    label: { kind: 'string', labelId: 'widgetLabelColumnHeading' },
    unit: { ...UNIT },
    precision: { ...PRECISION },
  },
} as const satisfies RuntimeOptionSpec;

const FLEET_DEVICE_COLUMNS = {
  kind: 'list',
  maxItems: 24,
  ordered: true,
  labelId: 'widgetLabelFleetDeviceColumns',
  helpId: 'widgetHintFleetDeviceColumns',
  item: {
    source: {
      kind: 'enum',
      required: true,
      values: ['presence', 'lastSeen', 'deviceType', 'location', 'area', 'metadata'],
      labelId: 'widgetLabelFleetColumnSource',
      valueLabelIds: {
        presence: 'widgetColumnSourcePresence',
        lastSeen: 'widgetColumnSourceLastSeen',
        deviceType: 'widgetColumnSourceDeviceType',
        location: 'widgetColumnSourceLocation',
        area: 'widgetColumnSourceArea',
        metadata: 'widgetColumnSourceMetadata',
      },
    },
    label: FLEET_COLUMNS.item.label,
    key: { kind: 'string', labelId: 'widgetLabelMetadataKey' },
  },
} as const satisfies RuntimeOptionSpec;

const FLEET_THRESHOLDS = {
  ...THRESHOLDS,
  item: {
    measurement: FLEET_MEASUREMENT,
    ...THRESHOLDS.item,
  },
} as const satisfies RuntimeOptionSpec;

const BUCKET_CHART_DISABLED_OPTIONS = ['markAlarms', 'markAlarmsScope', 'markCommands', 'markNotes', 'timeBrush', 'exactSeed'] as const;

export const builtinWidgetDescriptors = {
  'timeseries-chart': defineRuntimeDescriptor({
    id: 'timeseries-chart',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 2,
    display: { title: 'Timeseries chart', category: 'Telemetry', titleId: 'widgetTypeTimeseriesChart', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    // ALL_SELECTORS because of the compare mode (groupBy device): a group bound with the default mode
    // is refused in words at runtime, exactly as for the bar chart.
    datasource: { mode: 'required', selectors: ALL_SELECTORS },
    binding: { windowSeconds: { option: 'windowSeconds' }, members: { option: 'groupBy', equals: 'device' } },
    options: {
      title: TITLE,
      unit: UNIT,
      precision: PRECISION,
      thresholds: THRESHOLDS,
      staleAfterSeconds: STALE_AFTER_SECONDS,
      windowSeconds: WINDOW_SECONDS,
      groupBy: {
        kind: 'enum',
        values: ['measurement', 'device'],
        labelId: 'widgetLabelSeriesBy',
        helpId: 'widgetHintSeriesBy',
        valueLabelIds: { measurement: 'widgetGroupByMeasurement', device: 'widgetGroupByDevice' },
        placeholderId: 'widgetPlaceholderDefault',
      },
      measurement: MEASUREMENT,
      maxSeries: MAX_SERIES,
      markAlarms: MARK_ALARMS,
      markAlarmsScope: MARK_ALARMS_SCOPE,
      markCommands: MARK_COMMANDS,
      markNotes: MARK_NOTES,
      min: CHART_AXIS_MIN,
      max: CHART_AXIS_MAX,
      exactSeed: EXACT_SEED,
      bucketStatistic: BUCKET_STATISTIC,
      bucketResolution: BUCKET_RESOLUTION,
      seriesType: {
        kind: 'enum',
        values: TIME_SERIES_TYPES,
        disabledOptions: { bar: BUCKET_CHART_DISABLED_OPTIONS, area: BUCKET_CHART_DISABLED_OPTIONS },
        labelId: 'widgetLabelTimeSeriesType',
        helpId: 'widgetHintTimeSeriesType',
        placeholderId: 'widgetPlaceholderDefault',
        valueLabelIds: { line: 'widgetTimeSeriesLine', bar: 'widgetTimeSeriesBar', area: 'widgetTimeSeriesArea' },
      },
      compareTo: {
        kind: 'enum',
        values: TIME_SERIES_COMPARISONS,
        disabledOptions: {
          previousPeriod: BUCKET_CHART_DISABLED_OPTIONS, dayAgo: BUCKET_CHART_DISABLED_OPTIONS, weekAgo: BUCKET_CHART_DISABLED_OPTIONS,
        },
        labelId: 'widgetLabelCompareTo',
        helpId: 'widgetHintCompareTo',
        placeholderId: 'widgetPlaceholderNone',
        valueLabelIds: { previousPeriod: 'widgetComparePreviousPeriod', dayAgo: 'widgetCompareDayAgo', weekAgo: 'widgetCompareWeekAgo' },
      },
      pastDaysBand: { kind: 'boolean', labelId: 'widgetLabelPastDaysBand', helpId: 'widgetHintPastDaysBand' },
      pastDays: { kind: 'number', integer: true, min: MIN_PAST_DAYS, max: MAX_PAST_DAYS, labelId: 'widgetLabelPastDays', helpId: 'widgetHintPastDays' },
      timeBrush: { kind: 'boolean', labelId: 'widgetLabelTimeBrush', helpId: 'widgetHintTimeBrush' },
    },
    constraints: [{ kind: 'greater-than', key: 'max', than: 'min' }],
    defaults: { title: 'Timeseries chart', markAlarmsScope: 'series' },
    interactions: {},
    freshness: true,
    layout: { defaultSpan: { cols: 6, rows: 4 }, minSpan: { cols: 4, rows: 3 } },
  }),

  'latest-card': defineRuntimeDescriptor({
    id: 'latest-card',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Latest card', category: 'Telemetry', titleId: 'widgetTypeLatestCard', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { window: { option: 'window', min: 1 } },
    options: {
      ...BOARD_LINK_OPTIONS,
      title: TITLE_OR_MEASUREMENT,
      measurement: {
        kind: 'string',
        labelId: 'widgetLabelMeasurement',
        helpId: 'widgetHintMeasurement',
      },
      unit: UNIT,
      precision: PRECISION,
      thresholds: THRESHOLDS,
      showBandLabel: SHOW_BAND_LABEL,
      flashOnChange: FLASH_ON_CHANGE,
      staleAfterSeconds: STALE_AFTER_SECONDS,
      window: WINDOW,
      exactSeed: EXACT_SEED,
      previousPeriodDelta: PREVIOUS_PERIOD,
      selectionTarget: SELECTION_TARGET,
    },
    defaults: { title: 'Latest card' },
    interactions: { selection: true },
    freshness: true,
    layout: { defaultSpan: { cols: 3, rows: 2 }, minSpan: { cols: 3, rows: 2 }, maxSpan: { cols: 6, rows: 4 } },
  }),

  gauge: defineRuntimeDescriptor({
    id: 'gauge',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Gauge', category: 'Telemetry', titleId: 'widgetTypeGauge', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { window: { option: 'window', min: 1 } },
    options: {
      title: TITLE_OR_MEASUREMENT,
      measurement: {
        kind: 'string',
        labelId: 'widgetLabelMeasurement',
        helpId: 'widgetHintMeasurement',
      },
      min: {
        kind: 'number',
        labelId: 'widgetLabelMin',
      },
      max: {
        kind: 'number',
        labelId: 'widgetLabelMax',
      },
      unit: UNIT,
      precision: PRECISION,
      thresholds: THRESHOLDS,
      showBandLabel: SHOW_BAND_LABEL,
      flashOnChange: FLASH_ON_CHANGE,
      staleAfterSeconds: STALE_AFTER_SECONDS,
      window: WINDOW,
      exactSeed: EXACT_SEED,
    },
    constraints: [{ kind: 'greater-than', key: 'max', than: 'min' }],
    defaults: { title: 'Gauge' },
    interactions: {},
    freshness: true,
    layout: { defaultSpan: { cols: 3, rows: 3 }, minSpan: { cols: 3, rows: 3 }, maxSpan: { cols: 6, rows: 6 } },
  }),

  table: defineRuntimeDescriptor({
    id: 'table',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Table', category: 'Telemetry', titleId: 'widgetTypeTable', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { window: { option: 'window', min: 1 } },
    options: {
      ...BOARD_LINK_OPTIONS,
      title: TITLE,
      precision: PRECISION,
      flashOnChange: FLASH_ON_CHANGE,
      staleAfterSeconds: STALE_AFTER_SECONDS,
      window: WINDOW,
    },
    defaults: { title: 'Table' },
    interactions: {},
    freshness: true,
    layout: { defaultSpan: { cols: 6, rows: 3 }, minSpan: { cols: 4, rows: 2 } },
  }),

  // Label and image keep the static channel and ignore a legacy widget-level datasource.
  // Image hotspots can opt in to their own individual live readings.
  label: defineRuntimeDescriptor({
    id: 'label',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Label', category: 'Static', titleId: 'widgetTypeLabel', categoryId: 'widgetCategoryStatic' },
    channel: 'none',
    datasource: NO_DATASOURCE,
    binding: {},
    options: {
      title: TITLE,
      text: {
        kind: 'string',
        required: true,
        labelId: 'widgetLabelText',
      },
      align: {
        kind: 'enum',
        values: ['left', 'center', 'right'],
        labelId: 'widgetLabelAlign',
        valueLabelIds: { left: 'widgetAlignLeft', center: 'widgetAlignCenter', right: 'widgetAlignRight' },
        placeholderId: 'widgetPlaceholderDefault',
      },
      fontSize: {
        kind: 'number',
        min: 1,
        labelId: 'widgetLabelFontSize',
        helpId: 'widgetHintFontSize',
      },
    },
    defaults: { text: 'New label' },
    interactions: {},
    layout: { defaultSpan: { cols: 3, rows: 1 }, minSpan: { cols: 1, rows: 1 }, maxSpan: { cols: 24, rows: 3 } },
  }),

  image: defineRuntimeDescriptor({
    id: 'image',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Image', category: 'Static', titleId: 'widgetTypeImage', categoryId: 'widgetCategoryStatic' },
    channel: 'none',
    datasource: NO_DATASOURCE,
    binding: {},
    options: {
      title: TITLE,
      url: {
        kind: 'string',
        required: true,
        labelId: 'widgetLabelImageUrl',
      },
      alt: {
        kind: 'string',
        labelId: 'widgetLabelAltText',
      },
      fit: {
        kind: 'enum',
        values: ['contain', 'cover', 'fill'],
        labelId: 'widgetLabelFit',
        valueLabelIds: { contain: 'widgetFitContain', cover: 'widgetFitCover', fill: 'widgetFitFill' },
        placeholderId: 'widgetPlaceholderDefault',
      },
      hotspots: {
        kind: 'list',
        labelId: 'widgetLabelHotspots',
        helpId: 'widgetHintHotspots',
        control: 'stacked-list',
        maxItems: IMAGE_HOTSPOT_LIMIT,
        ordered: true,
        item: {
          x: { kind: 'number', min: 0, max: 1, required: true, labelId: 'widgetHotspotX' },
          y: { kind: 'number', min: 0, max: 1, required: true, labelId: 'widgetHotspotY' },
          label: { kind: 'string', labelId: 'widgetHotspotLabel' },
          labelMode: {
            kind: 'enum',
            values: ['none', 'name', 'value', 'both'],
            labelId: 'widgetHotspotLabelMode',
            valueLabelIds: {
              none: 'widgetHotspotTooltipOnly', name: 'widgetHotspotShowName',
              value: 'widgetHotspotShowValue', both: 'widgetHotspotShowBoth',
            },
            placeholderId: 'widgetHotspotTooltipOnly',
          },
          deviceToken: { kind: 'string', labelId: 'widgetHotspotDeviceToken' },
          measurement: { kind: 'string', labelId: 'widgetHotspotMeasurement' },
          unit: { kind: 'string', labelId: 'widgetLabelUnit' },
          warningAt: { kind: 'number', labelId: 'widgetHotspotWarningAt' },
          warningState: { kind: 'string', labelId: 'widgetHotspotWarningState' },
          action: {
            kind: 'enum',
            values: ['device', 'board', 'anchor', 'none'],
            labelId: 'widgetHotspotAction',
            valueLabelIds: {
              device: 'widgetGroupByDevice', board: 'widgetHotspotOpenBoard',
              anchor: 'widgetHotspotSelectAnchor', none: 'widgetHotspotNoAction',
            },
            placeholderId: 'widgetHotspotNoAction',
          },
          boardToken: { kind: 'string', labelId: 'widgetHotspotBoardToken' },
          relationship: { kind: 'string', labelId: 'widgetHotspotRelationship' },
          targetType: {
            kind: 'enum',
            values: ['area', 'asset', 'customer'],
            labelId: 'widgetHotspotTargetType',
            valueLabelIds: { area: 'widgetHotspotArea', asset: 'widgetHotspotAsset', customer: 'widgetHotspotCustomer' },
          },
          targetToken: { kind: 'string', labelId: 'widgetHotspotTargetToken' },
        },
      },
      selectionTarget: SELECTION_TARGET,
      openBoardSlot: BOARD_LINK_OPTIONS.openBoardSlot,
      thresholds: { ...FLEET_THRESHOLDS, helpId: 'widgetHintHotspotThresholds' },
    },
    defaults: { title: 'Image' },
    interactions: {},
    layout: { defaultSpan: { cols: 3, rows: 2 }, minSpan: { cols: 1, rows: 1 } },
  }),

  'alarm-table': defineRuntimeDescriptor({
    id: 'alarm-table',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Alarm table', category: 'Alarms', titleId: 'widgetTypeAlarmTable', categoryId: 'widgetCategoryAlarms' },
    channel: 'alarm',
    datasource: { mode: 'optional', selectors: ALL_SELECTORS },
    // groupBy 'deviceType' turns the table into one tab per device type (plus All).
    binding: { pageSize: { option: 'maxRows', default: 50, min: 1 }, ...ALARM_FILTERS, groupBy: { option: 'groupBy', equals: 'deviceType' } },
    options: {
      ...BOARD_LINK_OPTIONS,
      title: TITLE,
      state: ALARM_STATE,
      severity: ALARM_SEVERITY,
      acknowledged: ALARM_ACKNOWLEDGED,
      viewerFilters: {
        kind: 'boolean',
        labelId: 'widgetLabelViewerFilters',
        helpId: 'widgetHintViewerFilters',
      },
      groupBy: {
        kind: 'enum',
        values: ['none', 'deviceType'],
        labelId: 'widgetLabelAlarmGroupBy',
        helpId: 'widgetHintAlarmGroupBy',
        valueLabelIds: { none: 'widgetAlarmGroupByNone', deviceType: 'widgetAlarmGroupByDeviceType' },
        placeholderId: 'widgetPlaceholderDefault',
      },
      deviceTypes: {
        kind: 'list',
        maxItems: 24,
        ordered: true,
        labelId: 'widgetLabelAlarmDeviceTypes',
        helpId: 'widgetHintAlarmDeviceTypes',
        item: {
          token: { kind: 'string', control: 'device-type', labelId: 'widgetLabelAlarmDeviceTypeToken' },
        },
      },
      maxRows: {
        kind: 'number',
        integer: true,
        min: 1,
        labelId: 'widgetLabelMaxRows',
        helpId: 'widgetMaxRowsAlarmHint',
      },
      precision: PRECISION,
      flashOnChange: FLASH_ON_CHANGE,
      selectionTarget: SELECTION_TARGET,
    },
    defaults: { title: 'Alarm table', state: 'ACTIVE' },
    interactions: { alarmActions: true, selection: true },
    layout: { defaultSpan: { cols: 6, rows: 4 }, minSpan: { cols: 4, rows: 2 } },
  }),

  // The count shows the SERVER total and reads a page only to sample the worst loaded
  // severity, so its page size is a constant rather than an authorable option.
  'alarm-count': defineRuntimeDescriptor({
    id: 'alarm-count',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Alarm count', category: 'Alarms', titleId: 'widgetTypeAlarmCount', categoryId: 'widgetCategoryAlarms' },
    channel: 'alarm',
    datasource: { mode: 'optional', selectors: ALL_SELECTORS },
    binding: { pageSize: { const: 50 }, ...ALARM_FILTERS },
    // No maxRows: alarmSubscription() forces the default page size for a count, because the
    // number it shows is the SERVER total and the page is read only to sample the worst
    // loaded severity. An authored maxRows here would be read by nothing.
    options: {
      title: TITLE,
      state: ALARM_STATE,
      severity: ALARM_SEVERITY,
      acknowledged: ALARM_ACKNOWLEDGED,
      ...BOARD_LINK_OPTIONS,
      selectionTarget: SELECTION_TARGET,
    },
    defaults: { title: 'Alarm count', state: 'ACTIVE' },
    interactions: { selection: true },
    layout: { defaultSpan: { cols: 3, rows: 2 }, minSpan: { cols: 2, rows: 2 }, maxSpan: { cols: 6, rows: 4 } },
  }),

  // Alarms by severity, from ONE grouped count read (device-management's per-severity counts, every
  // originator, exact past any page). Not a mode of alarm-count: a different shape and size, and no
  // severity filter. `deviceType` narrows it to the alarms on one type's devices.
  'alarm-severity': defineRuntimeDescriptor({
    id: 'alarm-severity',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: {
      title: 'Alarm severity',
      category: 'Alarms',
      titleId: 'widgetTypeAlarmSeverity',
      categoryId: 'widgetCategoryAlarms',
    },
    channel: 'alarm',
    datasource: { mode: 'optional', selectors: ALL_SELECTORS },
    binding: {
      pageSize: { const: 1 },
      state: { option: 'state' },
      acknowledged: { option: 'acknowledged' },
      countBySeverity: { const: true },
      deviceType: { option: 'deviceType' },
    },
    options: {
      title: TITLE,
      state: ALARM_STATE,
      acknowledged: ALARM_ACKNOWLEDGED,
      deviceType: {
        kind: 'string',
        control: 'device-type',
        labelId: 'widgetLabelAlarmSeverityType',
        helpId: 'widgetHintAlarmSeverityType',
      },
      ...BOARD_LINK_OPTIONS,
      selectionTarget: SELECTION_TARGET,
    },
    defaults: { title: 'Alarm severity', state: 'ACTIVE' },
    interactions: { selection: true },
    layout: { defaultSpan: { cols: 4, rows: 2 }, minSpan: { cols: 3, rows: 2 }, maxSpan: { cols: 12, rows: 4 } },
  }),

  'command-button': defineRuntimeDescriptor({
    id: 'command-button',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Command button', category: 'Control', titleId: 'widgetTypeCommandButton', categoryId: 'widgetCategoryControl' },
    channel: 'control',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { pageSize: { option: 'maxRows', default: 20, min: 1 } },
    options: {
      title: TITLE,
      commandName: {
        kind: 'string',
        required: true,
        labelId: 'widgetCommandHeading',
        helpId: 'widgetCommandFieldHint',
        control: 'command-vocabulary',
      },
      commandLabel: {
        kind: 'string',
        labelId: 'widgetCommandHeading',
        helpId: 'widgetCommandFieldHint',
        control: 'command-vocabulary',
      },
      parameterSchema: {
        kind: 'string',
        format: 'json',
        labelId: 'widgetCommandHeading',
        helpId: 'widgetCommandFieldHint',
        control: 'command-vocabulary',
      },
      maxRows: {
        kind: 'number',
        integer: true,
        min: 1,
        labelId: 'widgetLabelMaxRows',
        helpId: 'widgetMaxRowsCommandHint',
      },
      confirmBeforeSend: COMMAND_CONFIRMATION,
      actualMeasurement: COMMAND_ACTUAL_MEASUREMENT,
    },
    defaults: { title: 'Command button' },
    interactions: { commandSend: true },
    layout: { defaultSpan: { cols: 3, rows: 3 }, minSpan: { cols: 3, rows: 2 }, maxSpan: { cols: 6, rows: 6 } },
  }),

  'entity-selector': defineRuntimeDescriptor({
    id: 'entity-selector',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Entity selector', category: 'Navigation', titleId: 'widgetTypeEntitySelector', categoryId: 'widgetCategoryNavigation' },
    channel: 'selection',
    datasource: NO_DATASOURCE,
    binding: {},
    options: {
      title: TITLE,
      selectionTarget: { ...SELECTION_TARGET, required: true },
    },
    defaults: { title: 'Entity selector' },
    interactions: { selection: true, candidates: true },
    // A select control is one line high, so its rows are pinned; it widens to fit long names.
    layout: { defaultSpan: { cols: 3, rows: 1 }, minSpan: { cols: 3, rows: 1 }, maxSpan: { cols: 12, rows: 1 }, resize: 'horizontal' },
  }),

  map: defineRuntimeDescriptor({
    id: 'map',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Map', category: 'Location', titleId: 'widgetTypeMap', categoryId: 'widgetCategoryLocation' },
    channel: 'location',
    datasource: { mode: 'required', selectors: ALL_SELECTORS },
    binding: {},
    // 🔴 tileUrl is NOT `required`, and that is the decision rather than an oversight.
    // `required` means "absent leaves the widget with nothing to show", and a map without
    // a basemap still shows every position it was asked to — on a plain panel, saying why
    // there is no map behind them. Marking it required would report a correctly-rendering
    // widget as broken on every board that names no provider of its own — which is most
    // of them, because the usual and recommended answer is to inherit the tenant's
    // basemap rather than to configure tiles per board.
    options: {
      ...BOARD_LINK_OPTIONS,
      title: TITLE,
      tileUrl: {
        kind: 'string',
        labelId: 'widgetLabelTileUrl',
        helpId: 'widgetTileUrlHint',
        control: 'basemap',
      },
      attribution: {
        kind: 'string',
        labelId: 'widgetLabelAttribution',
        helpId: 'widgetAttributionHint',
        control: 'basemap',
      },
      // Optional and additive: unset, a marker is only a mark. Set, clicking a marker re-points
      // that slot at the device, exactly as a fleet-table row does.
      selectionTarget: SELECTION_TARGET,
      colorBy: {
        kind: 'enum',
        values: ['none', 'measurement', 'alarmSeverity', 'presence'],
        label: 'Marker colour',
        labelId: 'widgetMapColour',
        placeholder: 'Default marker',
        placeholderId: 'widgetPlaceholderDefault',
        valueLabels: { none: 'Default marker', measurement: 'Measurement band', alarmSeverity: 'Active alarm severity', presence: 'Device presence' },
        valueLabelIds: {
          none: 'widgetMapColourNone',
          measurement: 'widgetMapColourMeasurement',
          alarmSeverity: 'widgetMapColourAlarmSeverity',
          presence: 'widgetMapColourPresence',
        },
      },
      measurement: MEASUREMENT,
      thresholds: THRESHOLDS,
      rotateByHeading: {
        kind: 'boolean',
        label: 'Show heading arrow',
        labelId: 'widgetMapHeading',
        helpId: 'widgetMapHeadingHint',
      },
      labelMeasurement: {
        kind: 'string',
        label: 'Marker label measurement',
        labelId: 'widgetMapLabelMeasurement',
        helpId: 'widgetMapLabelMeasurementHint',
      },
      showInstalledLocations: {
        kind: 'boolean',
        label: 'Show asset and area locations',
        labelId: 'widgetMapInstalledLocations',
        helpId: 'widgetMapInstalledLocationsHint',
      },
      clusterLocations: {
        kind: 'boolean',
        label: 'Cluster nearby fixes',
        labelId: 'widgetMapClusterLocations',
        helpId: 'widgetMapClusterLocationsHint',
      },
      fixStaleAfterSeconds: {
        ...STALE_AFTER_SECONDS,
        labelId: 'widgetMapFixStale',
        helpId: 'widgetMapFixStaleHint',
      },
      geofenceTokens: {
        kind: 'string',
        label: 'Geofence tokens',
        labelId: 'widgetMapGeofenceTokens',
        helpId: 'widgetMapGeofenceTokensHint',
      },
      tripPlayback: {
        kind: 'boolean',
        label: 'Trip playback',
        labelId: 'widgetMapTripPlayback',
        helpId: 'widgetMapTripPlaybackHint',
      },
    },
    defaults: { title: 'Map' },
    interactions: { selection: true },
    layout: { defaultSpan: { cols: 6, rows: 4 }, minSpan: { cols: 4, rows: 3 } },
  }),

  // ---- Levels and indicators ------------------------------------------------
  // DOM/SVG single-value widgets on the measurement channel. A threshold band colours the fill
  // or lamp; `normal` keeps the widget's neutral accent.

  'linear-gauge': defineRuntimeDescriptor({
    id: 'linear-gauge',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Linear gauge', category: 'Telemetry', titleId: 'widgetTypeLinearGauge', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { window: { option: 'window', min: 1 } },
    options: {
      title: TITLE_OR_MEASUREMENT,
      measurement: MEASUREMENT,
      min: SCALE_MIN,
      max: SCALE_MAX,
      style: {
        kind: 'enum',
        values: ['bar', 'thermometer'],
        labelId: 'widgetLabelLinearStyle',
        valueLabelIds: { bar: 'widgetLinearStyleBar', thermometer: 'widgetLinearStyleThermometer' },
        placeholderId: 'widgetPlaceholderDefault',
      },
      orientation: {
        kind: 'enum',
        values: ['horizontal', 'vertical'],
        labelId: 'widgetLabelOrientation',
        valueLabelIds: { horizontal: 'widgetOrientationHorizontal', vertical: 'widgetOrientationVertical' },
        placeholderId: 'widgetPlaceholderDefault',
      },
      unit: UNIT,
      precision: PRECISION,
      thresholds: THRESHOLDS,
      staleAfterSeconds: STALE_AFTER_SECONDS,
      window: WINDOW,
    },
    constraints: [{ kind: 'greater-than', key: 'max', than: 'min' }],
    defaults: { title: 'Linear gauge' },
    interactions: {},
    freshness: true,
    layout: { defaultSpan: { cols: 4, rows: 3 }, minSpan: { cols: 3, rows: 3 }, maxSpan: { cols: 8, rows: 8 } },
  }),

  'level-gauge': defineRuntimeDescriptor({
    id: 'level-gauge',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Level gauge', category: 'Telemetry', titleId: 'widgetTypeLevelGauge', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { window: { option: 'window', min: 1 } },
    options: {
      title: TITLE_OR_MEASUREMENT,
      measurement: MEASUREMENT,
      min: SCALE_MIN,
      max: SCALE_MAX,
      readout: {
        kind: 'enum',
        values: ['value', 'percent'],
        labelId: 'widgetLabelReadout',
        valueLabelIds: { value: 'widgetReadoutValue', percent: 'widgetReadoutPercent' },
        placeholderId: 'widgetPlaceholderDefault',
      },
      unit: UNIT,
      precision: PRECISION,
      thresholds: THRESHOLDS,
      staleAfterSeconds: STALE_AFTER_SECONDS,
      window: WINDOW,
    },
    constraints: [{ kind: 'greater-than', key: 'max', than: 'min' }],
    defaults: { title: 'Level gauge' },
    interactions: {},
    freshness: true,
    layout: { defaultSpan: { cols: 3, rows: 4 }, minSpan: { cols: 2, rows: 3 }, maxSpan: { cols: 6, rows: 8 } },
  }),

  battery: defineRuntimeDescriptor({
    id: 'battery',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Battery', category: 'Telemetry', titleId: 'widgetTypeBattery', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { window: { option: 'window', min: 1 } },
    options: {
      title: TITLE_OR_MEASUREMENT,
      measurement: MEASUREMENT,
      min: {
        kind: 'number',
        labelId: 'widgetLabelMin',
        helpId: 'widgetHintBatteryRange',
      },
      max: {
        kind: 'number',
        labelId: 'widgetLabelMax',
        helpId: 'widgetHintBatteryRange',
      },
      unit: UNIT,
      precision: PRECISION,
      thresholds: THRESHOLDS,
      staleAfterSeconds: STALE_AFTER_SECONDS,
      window: WINDOW,
    },
    constraints: [{ kind: 'greater-than', key: 'max', than: 'min' }],
    defaults: { title: 'Battery' },
    interactions: {},
    freshness: true,
    layout: { defaultSpan: { cols: 3, rows: 2 }, minSpan: { cols: 2, rows: 2 }, maxSpan: { cols: 6, rows: 4 } },
  }),

  'status-light': defineRuntimeDescriptor({
    id: 'status-light',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Status light', category: 'Telemetry', titleId: 'widgetTypeStatusLight', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { window: { option: 'window', min: 1 } },
    options: {
      title: TITLE_OR_MEASUREMENT,
      measurement: MEASUREMENT,
      onAt: {
        kind: 'number',
        labelId: 'widgetLabelOnAt',
        helpId: 'widgetHintOnAt',
      },
      unit: UNIT,
      precision: PRECISION,
      thresholds: THRESHOLDS,
      staleAfterSeconds: STALE_AFTER_SECONDS,
      window: WINDOW,
    },
    defaults: { title: 'Status light' },
    interactions: {},
    freshness: true,
    layout: { defaultSpan: { cols: 2, rows: 2 }, minSpan: { cols: 2, rows: 2 }, maxSpan: { cols: 4, rows: 4 } },
  }),

  'signal-bars': defineRuntimeDescriptor({
    id: 'signal-bars',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Signal bars', category: 'Telemetry', titleId: 'widgetTypeSignalBars', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { window: { option: 'window', min: 1 } },
    options: {
      title: TITLE_OR_MEASUREMENT,
      measurement: MEASUREMENT,
      unit: UNIT,
      precision: PRECISION,
      // One bar per threshold: the entries ARE the steps, so they are required.
      thresholds: {
        ...THRESHOLDS,
        maxItems: 8,
        required: true,
        helpId: 'widgetHintSignalThresholds',
      },
      staleAfterSeconds: STALE_AFTER_SECONDS,
      window: WINDOW,
    },
    defaults: { title: 'Signal bars' },
    interactions: {},
    freshness: true,
    layout: { defaultSpan: { cols: 2, rows: 2 }, minSpan: { cols: 2, rows: 2 }, maxSpan: { cols: 4, rows: 4 } },
  }),

  // ---- Radial family ----------------------------------------------------------
  // A heading on a full turn, and a ring filled between a configured min and max. The compass
  // draws on the registered gauge series; the ring is SVG. Both put their number in DOM text.

  compass: defineRuntimeDescriptor({
    id: 'compass',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Compass', category: 'Telemetry', titleId: 'widgetTypeCompass', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { window: { option: 'window', min: 1 } },
    options: {
      title: TITLE_OR_MEASUREMENT,
      measurement: MEASUREMENT,
      precision: {
        ...PRECISION,
      },
      thresholds: {
        ...THRESHOLDS,
      },
      staleAfterSeconds: STALE_AFTER_SECONDS,
      window: WINDOW,
    },
    defaults: { title: 'Compass' },
    interactions: {},
    freshness: true,
    layout: { defaultSpan: { cols: 4, rows: 4 }, minSpan: { cols: 3, rows: 3 }, maxSpan: { cols: 8, rows: 8 } },
  }),

  'progress-ring': defineRuntimeDescriptor({
    id: 'progress-ring',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Progress ring', category: 'Telemetry', titleId: 'widgetTypeProgressRing', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { window: { option: 'window', min: 1 } },
    options: {
      title: TITLE_OR_MEASUREMENT,
      measurement: MEASUREMENT,
      min: SCALE_MIN,
      max: SCALE_MAX,
      readout: {
        kind: 'enum',
        values: ['percent', 'value'],
        labelId: 'widgetLabelReadout',
        valueLabelIds: { percent: 'widgetReadoutPercent', value: 'widgetReadoutValue' },
        placeholderId: 'widgetPlaceholderDefault',
      },
      unit: UNIT,
      precision: PRECISION,
      thresholds: THRESHOLDS,
      staleAfterSeconds: STALE_AFTER_SECONDS,
      window: WINDOW,
    },
    constraints: [{ kind: 'greater-than', key: 'max', than: 'min' }],
    defaults: { title: 'Progress ring' },
    interactions: {},
    freshness: true,
    layout: { defaultSpan: { cols: 3, rows: 3 }, minSpan: { cols: 2, rows: 2 }, maxSpan: { cols: 6, rows: 6 } },
  }),

  'command-slider': defineRuntimeDescriptor({
    id: 'command-slider',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Command slider', category: 'Control', titleId: 'widgetTypeCommandSlider', categoryId: 'widgetCategoryControl' },
    channel: 'control',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    // The control reads its last-sent value off this history, so it asks for a long one.
    binding: { pageSize: { const: 50 } },
    options: {
      title: TITLE,
      commandName: CONTROL_COMMAND_NAME,
      commandLabel: CONTROL_COMMAND_LABEL,
      parameterSchema: CONTROL_PARAMETER_SCHEMA,
      parameter: CONTROL_PARAMETER,
      min: {
        kind: 'number',
        labelId: 'widgetLabelMin',
        helpId: 'widgetHintSliderRange',
      },
      max: {
        kind: 'number',
        labelId: 'widgetLabelMax',
        helpId: 'widgetHintSliderRange',
      },
      step: {
        kind: 'number',
        min: 0,
        labelId: 'widgetLabelStep',
        helpId: 'widgetHintSliderStep',
      },
      mode: {
        kind: 'enum',
        values: ['slider', 'stepper'],
        labelId: 'widgetLabelControlMode',
        valueLabelIds: { slider: 'widgetControlModeSlider', stepper: 'widgetControlModeStepper' },
        placeholderId: 'widgetPlaceholderDefault',
      },
      confirmBeforeSend: COMMAND_CONFIRMATION,
      actualMeasurement: COMMAND_ACTUAL_MEASUREMENT,
    },
    constraints: [{ kind: 'greater-than', key: 'max', than: 'min' }],
    defaults: { title: 'Command slider' },
    interactions: { commandSend: true },
    layout: { defaultSpan: { cols: 4, rows: 2 }, minSpan: { cols: 3, rows: 2 }, maxSpan: { cols: 8, rows: 3 } },
  }),

  'command-toggle': defineRuntimeDescriptor({
    id: 'command-toggle',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Command toggle', category: 'Control', titleId: 'widgetTypeCommandToggle', categoryId: 'widgetCategoryControl' },
    channel: 'control',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { pageSize: { const: 50 } },
    options: {
      title: TITLE,
      commandName: CONTROL_COMMAND_NAME,
      commandLabel: CONTROL_COMMAND_LABEL,
      parameterSchema: CONTROL_PARAMETER_SCHEMA,
      parameter: CONTROL_PARAMETER,
      confirmBeforeSend: COMMAND_CONFIRMATION,
      actualMeasurement: COMMAND_ACTUAL_MEASUREMENT,
    },
    defaults: { title: 'Command toggle' },
    interactions: { commandSend: true },
    layout: { defaultSpan: { cols: 3, rows: 2 }, minSpan: { cols: 2, rows: 2 }, maxSpan: { cols: 6, rows: 3 } },
  }),
  'stat-card': defineRuntimeDescriptor({
    id: 'stat-card',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Stat card', category: 'Telemetry', titleId: 'widgetTypeStatCard', categoryId: 'widgetCategoryTelemetry' },
    channel: 'aggregate',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { windowSeconds: { option: 'windowSeconds' } },
    options: {
      title: TITLE_OR_MEASUREMENT,
      measurement: MEASUREMENT,
      stat: {
        kind: 'enum',
        values: ['avg', 'min', 'max', 'sum', 'count', 'last'],
        labelId: 'widgetLabelStat',
        helpId: 'widgetHintStat',
        valueLabelIds: {
          avg: 'widgetStatAvg',
          min: 'widgetStatMin',
          max: 'widgetStatMax',
          sum: 'widgetStatSum',
          count: 'widgetStatCount',
          last: 'widgetStatLast',
        },
        placeholderId: 'widgetPlaceholderDefault',
      },
      unit: UNIT,
      precision: PRECISION,
      thresholds: THRESHOLDS,
      showBandLabel: SHOW_BAND_LABEL,
      sparkline: {
        kind: 'boolean',
        labelId: 'widgetLabelSparkline',
        helpId: 'widgetHintSparkline',
      },
      windowSeconds: WINDOW_SECONDS,
      exactSeed: EXACT_SEED,
      previousPeriodDelta: PREVIOUS_PERIOD,
      deltaPolarity: {
        kind: 'enum',
        values: ['higherIsBetter', 'lowerIsBetter', 'neutral'],
        labelId: 'widgetLabelDeltaPolarity',
        helpId: 'widgetHintDeltaPolarity',
        placeholderId: 'widgetPlaceholderDefault',
        valueLabelIds: {
          higherIsBetter: 'widgetDeltaHigherIsBetter',
          lowerIsBetter: 'widgetDeltaLowerIsBetter',
          neutral: 'widgetDeltaNeutral',
        },
      },
      bucketResolution: BUCKET_RESOLUTION,
      ...BOARD_LINK_OPTIONS,
      selectionTarget: SELECTION_TARGET,
    },
    defaults: { title: 'Stat card' },
    interactions: { selection: true },
    layout: { defaultSpan: { cols: 3, rows: 3 }, minSpan: { cols: 3, rows: 2 }, maxSpan: { cols: 6, rows: 4 } },
  }),

  // A fleet total is a widget of its own, not a mode of the stat card: a viewer that predates it
  // finds no such type in its catalog and shows the unsupported-widget placeholder, in the live
  // viewer and in the synthetic preview alike, where a card that merely carried a different data
  // source would be drawn as a single device's reading.
  'fleet-total': defineRuntimeDescriptor({
    id: 'fleet-total',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Fleet total', category: 'Telemetry', titleId: 'widgetTypeFleetTotal', categoryId: 'widgetCategoryTelemetry' },
    channel: 'aggregate',
    datasource: { mode: 'required', selectors: ['fleet'] },
    binding: {},
    options: {
      title: TITLE_OR_MEASUREMENT,
      measurement: MEASUREMENT,
      stat: {
        kind: 'enum',
        values: ['sum', 'avg', 'min', 'max', 'count'],
        labelId: 'widgetLabelStat',
        helpId: 'widgetHintFleetStat',
        valueLabelIds: {
          sum: 'widgetStatSum',
          avg: 'widgetStatAvg',
          min: 'widgetStatMin',
          max: 'widgetStatMax',
          count: 'widgetStatCount',
        },
        placeholderId: 'widgetPlaceholderDefault',
      },
      precision: PRECISION,
      thresholds: THRESHOLDS,
      showBandLabel: SHOW_BAND_LABEL,
      fleetMaxAgeSeconds: FLEET_MAX_AGE,
    },
    defaults: { title: 'Fleet total' },
    interactions: {},
    layout: { defaultSpan: { cols: 3, rows: 3 }, minSpan: { cols: 3, rows: 3 }, maxSpan: { cols: 6, rows: 4 } },
  }),

  'bar-chart': defineRuntimeDescriptor({
    id: 'bar-chart',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Bar chart', category: 'Telemetry', titleId: 'widgetTypeBarChart', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ALL_SELECTORS },
    // One bar per measurement of a device, or (groupBy device) one bar per member of an anchor.
    binding: { members: { option: 'groupBy', equals: 'device' } },
    options: {
      title: TITLE,
      groupBy: {
        kind: 'enum',
        values: ['measurement', 'device'],
        labelId: 'widgetLabelGroupBy',
        helpId: 'widgetHintGroupBy',
        valueLabelIds: { measurement: 'widgetGroupByMeasurement', device: 'widgetGroupByDevice' },
        placeholderId: 'widgetPlaceholderDefault',
      },
      measurement: MEASUREMENT,
      unit: UNIT,
      precision: PRECISION,
      sort: CATEGORY_SORT,
    },
    defaults: { title: 'Bar chart' },
    interactions: {},
    layout: { defaultSpan: { cols: 6, rows: 4 }, minSpan: { cols: 4, rows: 3 } },
  }),

  'pie-chart': defineRuntimeDescriptor({
    id: 'pie-chart',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Pie chart', category: 'Telemetry', titleId: 'widgetTypePieChart', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: {},
    options: { title: TITLE, unit: UNIT, precision: PRECISION, sort: CATEGORY_SORT },
    defaults: { title: 'Pie chart' },
    interactions: {},
    layout: { defaultSpan: { cols: 4, rows: 4 }, minSpan: { cols: 3, rows: 3 }, maxSpan: { cols: 8, rows: 8 } },
  }),

  // A new widget rather than a mode of `table`: that one is one device's measurements as rows, on a
  // channel that keys its values by name; this one is a fleet, a row per member and a column per
  // measurement, and reads its data by device.
  'fleet-table': defineRuntimeDescriptor({
    id: 'fleet-table',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Fleet table', category: 'Telemetry', titleId: 'widgetTypeFleetTable', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ALL_SELECTORS },
    binding: { windowSeconds: { option: 'windowSeconds' }, members: { const: true } },
    options: {
      ...BOARD_LINK_OPTIONS,
      title: TITLE,
      columns: FLEET_COLUMNS,
      deviceColumns: FLEET_DEVICE_COLUMNS,
      thresholds: FLEET_THRESHOLDS,
      staleAfterSeconds: STALE_AFTER_SECONDS,
      ageLagSeconds: {
        kind: 'number',
        integer: true,
        min: 1,
        labelId: 'widgetLabelAgeLag',
        helpId: 'widgetHintAgeLag',
      },
      sortBy: {
        kind: 'string',
        labelId: 'widgetLabelSortBy',
        helpId: 'widgetHintSortBy',
      },
      sortDescending: { kind: 'boolean', labelId: 'widgetLabelSortDescending' },
      pageSize: {
        kind: 'number',
        integer: true,
        min: 5,
        max: 100,
        labelId: 'widgetLabelPageSize',
      },
      selectionTarget: SELECTION_TARGET,
      windowSeconds: WINDOW_SECONDS,
    },
    defaults: { title: 'Fleet table' },
    // The frame shows the age of the newest reading in the fleet; each cell shows its own.
    freshness: true,
    interactions: { selection: true },
    layout: { defaultSpan: { cols: 12, rows: 6 }, minSpan: { cols: 6, rows: 3 } },
  }),

  // Counts a fleet rather than listing it: how many of its devices are in an abnormal band of one
  // measurement ("3 of 21"), or how many devices it has. A new widget rather than a mode of the
  // fleet table, which is a grid; this is the figure above one.
  'fleet-count': defineRuntimeDescriptor({
    id: 'fleet-count',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Fleet count', category: 'Telemetry', titleId: 'widgetTypeFleetCount', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ALL_SELECTORS },
    binding: { windowSeconds: { option: 'windowSeconds' }, members: { const: true } },
    options: {
      title: TITLE,
      show: {
        kind: 'enum',
        values: ['attention', 'devices'],
        labelId: 'widgetLabelFleetShow',
        helpId: 'widgetHintFleetShow',
        valueLabelIds: { attention: 'widgetFleetShowAttention', devices: 'widgetFleetShowDevices' },
        placeholderId: 'widgetPlaceholderDefault',
      },
      measurement: {
        ...MEASUREMENT,
      },
      thresholds: THRESHOLDS,
      staleAfterSeconds: STALE_AFTER_SECONDS,
      windowSeconds: WINDOW_SECONDS,
      ...BOARD_LINK_OPTIONS,
      selectionTarget: SELECTION_TARGET,
    },
    defaults: { title: 'Fleet count' },
    freshness: true,
    interactions: { selection: true },
    layout: { defaultSpan: { cols: 3, rows: 3 }, minSpan: { cols: 3, rows: 3 }, maxSpan: { cols: 6, rows: 4 } },
  }),

  // One device's connectivity: Online or Offline, and when it was last seen. It reads device-state
  // (`binding.presence`), not the device's readings, and shows one device, so it takes no group.
  'device-status': defineRuntimeDescriptor({
    id: 'device-status',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Device status', category: 'Telemetry', titleId: 'widgetTypeDeviceStatus', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { presence: { const: true } },
    options: { title: TITLE, staleAfterSeconds: STALE_AFTER_SECONDS },
    defaults: { title: 'Device status' },
    // The frame's age is the status's: when device-state was last read, not the device's last activity.
    freshness: true,
    interactions: {},
    layout: { defaultSpan: { cols: 3, rows: 3 }, minSpan: { cols: 3, rows: 3 }, maxSpan: { cols: 6, rows: 4 } },
  }),

  // How many of a group's devices are online: a ring of online, offline and no status yet. A new
  // widget rather than a mode of the pie chart, which is shares of readings; this reads device-state.
  'online-doughnut': defineRuntimeDescriptor({
    id: 'online-doughnut',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Online doughnut', category: 'Telemetry', titleId: 'widgetTypeOnlineDoughnut', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ALL_SELECTORS },
    binding: { presence: { const: true } },
    options: {
      title: TITLE,
      staleAfterSeconds: STALE_AFTER_SECONDS,
      ...BOARD_LINK_OPTIONS,
      selectionTarget: SELECTION_TARGET,
    },
    defaults: { title: 'Online doughnut' },
    // The frame's age is the status's: when device-state was last read for the group.
    freshness: true,
    interactions: { selection: true },
    layout: { defaultSpan: { cols: 4, rows: 4 }, minSpan: { cols: 3, rows: 3 }, maxSpan: { cols: 8, rows: 8 } },
  }),

  // One device's stored history as rows: a row per time bucket over the span, a column per
  // measurement, each cell the bucket's AVERAGE (the table says "avg per 5m"). It reads the store's
  // buckets (`binding.history`), never the live feed, so it is time-ranged and takes one device.
  'history-table': defineRuntimeDescriptor({
    id: 'history-table',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'History table', category: 'Telemetry', titleId: 'widgetTypeHistoryTable', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { windowSeconds: { option: 'windowSeconds' }, history: { const: true } },
    options: {
      title: TITLE,
      columns: FLEET_COLUMNS,
      precision: PRECISION,
      oldestFirst: { kind: 'boolean', labelId: 'widgetLabelOldestFirst' },
      pageSize: {
        kind: 'number',
        integer: true,
        min: 5,
        max: 100,
        labelId: 'widgetLabelRowsPerPage',
      },
      staleAfterSeconds: STALE_AFTER_SECONDS,
      windowSeconds: WINDOW_SECONDS,
    },
    defaults: { title: 'History table' },
    // The frame's age is the table's: when its buckets were last read.
    freshness: true,
    interactions: {},
    layout: { defaultSpan: { cols: 6, rows: 5 }, minSpan: { cols: 4, rows: 3 } },
  }),

  // A process symbol (pump, valve, tank, motor, fan, pipe, sensor, breaker, light) in the state one
  // measurement puts it in.
  'scada-symbol': defineRuntimeDescriptor({
    id: 'scada-symbol',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Scada symbol', category: 'Telemetry', titleId: 'widgetTypeScadaSymbol', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { window: { option: 'window', min: 1 } },
    options: {
      title: TITLE_OR_MEASUREMENT,
      measurement: MEASUREMENT,
      symbol: {
        kind: 'enum',
        values: ['pump', 'valve', 'tank', 'motor', 'fan', 'pipe', 'sensor', 'breaker', 'light'],
        labelId: 'widgetLabelScadaSymbol',
        helpId: 'widgetHintScadaSymbol',
        valueLabelIds: {
          pump: 'widgetScadaPump',
          valve: 'widgetScadaValve',
          tank: 'widgetScadaTank',
          motor: 'widgetScadaMotor',
          fan: 'widgetScadaFan',
          pipe: 'widgetScadaPipe',
          sensor: 'widgetScadaSensor',
          breaker: 'widgetScadaBreaker',
          light: 'widgetScadaLight',
        },
        placeholderId: 'widgetPlaceholderDefault',
      },
      energySymbol: {
        kind: 'enum',
        values: ENERGY_SYMBOLS,
        labelId: 'widgetLabelEnergySymbol',
        helpId: 'widgetHintEnergySymbol',
        placeholderId: 'widgetPlaceholderDefault',
        valueLabelIds: {
          'solar-panel': 'widgetScadaSolarPanel',
          'wind-turbine': 'widgetScadaWindTurbine',
          generator: 'widgetScadaGenerator',
          transformer: 'widgetScadaTransformer',
          inverter: 'widgetScadaInverter',
          grid: 'widgetScadaGrid',
          meter: 'widgetScadaMeter',
          'heat-pump': 'widgetScadaHeatPump',
          filter: 'widgetScadaFilter',
        },
      },
      onAt: { kind: 'number', labelId: 'widgetLabelOnAt', helpId: 'widgetHintScadaOnAt' },
      orientation: {
        kind: 'enum',
        values: ['horizontal', 'vertical'],
        labelId: 'widgetLabelOrientation',
        valueLabelIds: { horizontal: 'widgetOrientationHorizontal', vertical: 'widgetOrientationVertical' },
        placeholderId: 'widgetPlaceholderDefault',
      },
      min: { kind: 'number', labelId: 'widgetLabelMin' },
      max: { kind: 'number', labelId: 'widgetLabelMax' },
      unit: UNIT,
      precision: PRECISION,
      thresholds: THRESHOLDS,
      staleAfterSeconds: STALE_AFTER_SECONDS,
      window: WINDOW,
      ...BOARD_LINK_OPTIONS,
      selectionTarget: SELECTION_TARGET,
    },
    constraints: [{ kind: 'greater-than', key: 'max', than: 'min' }],
    defaults: { title: 'Scada symbol' },
    interactions: { selection: true },
    freshness: true,
    layout: { defaultSpan: { cols: 3, rows: 3 }, minSpan: { cols: 2, rows: 2 }, maxSpan: { cols: 8, rows: 8 } },
  }),

  // A tile per device of a fleet for one measurement, coloured by its threshold band.
  'status-grid': defineRuntimeDescriptor({
    id: 'status-grid',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Status grid', category: 'Telemetry', titleId: 'widgetTypeStatusGrid', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ALL_SELECTORS },
    binding: { windowSeconds: { option: 'windowSeconds' }, members: { const: true } },
    options: {
      title: TITLE,
      measurement: MEASUREMENT,
      unit: UNIT,
      precision: PRECISION,
      thresholds: THRESHOLDS,
      worstFirst: { kind: 'boolean', labelId: 'widgetLabelWorstFirst', helpId: 'widgetHintWorstFirst' },
      staleAfterSeconds: STALE_AFTER_SECONDS,
      windowSeconds: WINDOW_SECONDS,
    },
    defaults: { title: 'Status grid' },
    freshness: true,
    interactions: {},
    layout: { defaultSpan: { cols: 6, rows: 4 }, minSpan: { cols: 3, rows: 3 } },
  }),

  // Discrete states over time: one lane per measurement, the threshold bands as the states.
  'state-timeline': defineRuntimeDescriptor({
    id: 'state-timeline',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'State timeline', category: 'Telemetry', titleId: 'widgetTypeStateTimeline', categoryId: 'widgetCategoryTelemetry' },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ONE_DEVICE },
    binding: { windowSeconds: { option: 'windowSeconds' }, history: { const: true } },
    options: {
      title: TITLE,
      thresholds: { ...THRESHOLDS, required: true, helpId: 'widgetHintStateThresholds' },
      staleAfterSeconds: STALE_AFTER_SECONDS,
      windowSeconds: WINDOW_SECONDS,
    },
    defaults: { title: 'State timeline' },
    freshness: true,
    interactions: {},
    layout: { defaultSpan: { cols: 8, rows: 3 }, minSpan: { cols: 4, rows: 2 } },
  }),

  // Preview: may change in a minor release. The saved board holds the building's ID and a title only; its
  // rooms, devices and names are read for whoever looks at the board.
  building: defineRuntimeDescriptor({
    id: 'building',
    version: VERSION,
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Building', category: 'Location', titleId: 'widgetTypeBuilding', categoryId: 'widgetCategoryLocation' },
    channel: 'none',
    datasource: NO_DATASOURCE,
    binding: {},
    options: {
      title: TITLE,
      buildingToken: { kind: 'string', required: true, control: 'building-token', labelId: 'widgetLabelBuilding', helpId: 'widgetHintBuilding' },
    },
    defaults: { title: 'Building' },
    interactions: {},
    layout: { defaultSpan: { cols: 8, rows: 5 }, minSpan: { cols: 3, rows: 3 } },
  }),
} as const satisfies Record<BuiltinWidgetId, WidgetDescriptor>;

// The catalog the headless validators read. Constructed at module load, so a built-in that
// fails its own validation fails every consumer of this package on import — loudly, and not
// only in a test.
export const builtinWidgetCatalog = createWidgetCatalog(Object.values(builtinWidgetDescriptors));
