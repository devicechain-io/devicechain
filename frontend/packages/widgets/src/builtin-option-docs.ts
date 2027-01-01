// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The authoring documentation of every built-in widget option -- the `doc` text each option spec
// carries for the config panel's help and the published "available widgets" page.
//
// 🔴 WHY THIS IS NOT IN builtin-descriptors.ts. A `doc` is read by nothing that RENDERS a board,
// only by authoring surfaces, yet it is prose, and prose is the most expensive thing per byte that
// a descriptor carries: kept inline it shipped in the first download of every host (the replay
// player's was ~2 KB gzip, growing with each widget). So the runtime descriptors
// (builtin-descriptors.ts) carry none, and `builtinWidgetDescriptors` / `builtinWidgetCatalog` as
// PUBLIC exports are rebuilt from them plus this table (documented-descriptors.ts), which a host that
// never imports those two drops from its bundle.
//
// Keys are option PATHS: `thresholds` for an option, `thresholds.value` for a list option's item
// field. `OPTION_DOCS` is the text an option has on most widgets; `OPTION_DOC_OVERRIDES` is where a
// widget words one differently. A built-in option with no doc here fails
// documented-descriptors.test.ts, which is where the "every option is documented" rule that
// validateWidgetDescriptor applies to extensions is enforced for the built-ins.

export const OPTION_DOCS: Readonly<Record<string, string>> = {
  openBoard: 'Token of the published dashboard to open for this device. Leave blank to keep the existing widget interaction.',
  openBoardSlot: 'Name of the device slot on the destination dashboard. Both the dashboard token and slot are required.',
  title: 'Heading shown in the widget frame. Blank hides the frame heading.',
  unit: 'Unit suffix shown beside the value.',
  precision: 'Decimal places to round displayed values to. Unset rounds to at most 3 decimals (4 significant digits under 1).',
  thresholds: 'Severity bands over the value. Each entry starts a band at its value that runs to the next entry; below the first, and in a normal band, the widget keeps its own colour.',
  'thresholds.value': 'The value at which this band starts.',
  'thresholds.level': 'The severity of this band. The theme decides the colour; normal has none.',
  'thresholds.label': 'Text shown on the chart line for this threshold. Defaults to its value.',
  staleAfterSeconds: 'Seconds after which the newest sample is called stale: the value is greyed out and badged. Unset shows the sample age only and never marks the widget stale.',
  windowSeconds: 'Seconds of history the widget covers, back from now. Leave unset to follow the board’s time range; set it to pin this widget to a fixed span that the viewer’s range picker does not change. 60 to 604800.',
  measurement: 'Which measurement to display. Defaults to the first the datasource selects.',
  flashOnChange: 'Briefly tint a value green on a rise and red on a fall when it changes.',
  window: "Samples retained across ALL of the widget's measurements before the oldest are dropped. Bounds memory; only the chart draws them. Default 300.",
  min: 'Value at the empty end of the scale. Required: the widget does not guess a range.',
  max: 'Value at the full end of the scale. Required, and above min.',
  text: 'The text to show. Rendered as plain text — markup is never interpreted.',
  align: 'Horizontal alignment of the text. Default center.',
  fontSize: 'Text size in pixels at the comfortable density; it scales with the board density. Default 16.',
  url: 'Source URL of the image.',
  alt: 'Alternative text describing the image for assistive technology.',
  fit: 'How the image fills its box. Default contain.',
  hotspots: 'Markers positioned on the source image. Each can show a live reading and request navigation from the host.',
  'hotspots.x': 'Horizontal fraction of the image, from 0 at the left edge to 1 at the right edge.',
  'hotspots.y': 'Vertical fraction of the image, from 0 at the top edge to 1 at the bottom edge.',
  'hotspots.label': 'Equipment name shown with its reading.',
  'hotspots.labelMode': 'Show the name, the reading, or both beside the marker. Tooltip only is the default.',
  'hotspots.deviceToken': 'Device token used to read live measurements and pass device context on activation.',
  'hotspots.measurement': 'Exact key of the numeric measurement or text state reported by the device.',
  'hotspots.unit': 'Optional suffix for a numeric reading, such as °C.',
  'hotspots.warningAt': 'A numeric reading at or above this boundary uses the theme warning color.',
  'hotspots.warningState': 'A text reading exactly matching this state uses the theme warning color.',
  'hotspots.action': 'Select a device or anchor in the target slot, or open a published board. Availability depends on the viewer.',
  'hotspots.boardToken': 'Published board token for the board action.',
  'hotspots.relationship': 'Relationship that links member devices to the selected anchor.',
  'hotspots.targetType': 'Kind of entity to select for an anchor action.',
  'hotspots.targetToken': 'Token of the area, asset or customer to select.',
  state: 'Show only alarms in this state. Unset shows every state.',
  severity: 'Show only alarms at this severity. Unset shows every severity.',
  acknowledged: "Show only acknowledged ('true') or unacknowledged ('false') alarms. Unset shows both.",
  groupBy: 'deviceType: a tab per device type.',
  deviceType: 'Only alarms on devices of this type (token).',
  deviceTypes: 'Types to tab, in order; unset tabs all.',
  'deviceTypes.token': 'Type token.',
  maxRows: 'Alarms loaded into the table. Default 50.',
  showBandLabel: 'Show the active threshold label below the value when a label is available.',
  viewerFilters: 'Let viewers narrow the loaded alarm rows by severity and state for this session.',
  selectionTarget: 'Name of the slot this widget re-points when the viewer picks an entity.',
  commandName: 'Command key issued to the target device. Without it the control cannot send.',
  commandLabel: 'Name of the control for assistive technology. Defaults to the command key.',
  parameterSchema: "The command's parameter descriptors, baked in as JSON at author time. Gives the control its range and its refusals.",
  confirmBeforeSend: 'Require the operator to review the device, command and payload before sending. Leave off to send directly.',
  actualMeasurement: 'Exact name of a telemetry measurement to show with the time it was observed. Leave blank to hide actual state.',
  tileUrl: "Raster tile URL template, e.g. https://tiles.example.com/{z}/{x}/{y}.png. Leave empty to inherit the tenant's basemap; setting one overrides it for this board only.",
  attribution: 'Credit line the tile source requires, shown on the map. Set whatever the provider you chose asks for.',
  style: 'A plain bar (default) or a thermometer: a vertical tube with a bulb. A thermometer is always vertical.',
  markAlarms: 'Mark this device’s alarms on the chart, from raise to clear.',
  markAlarmsScope: 'Which alarms to mark: only those about what this chart plots (series, the default for a new chart), or every alarm on the device. An alarm with no known measurement is never marked in series mode; it is listed under the chart as another alarm on the device. A chart saved before this option marks the whole device.',
  markCommands: 'Mark the commands sent to this device on the chart.',
  markNotes: 'Mark the notes people pinned to this dashboard or this device on the chart.',
  orientation: 'Direction of a bar: horizontal (default) or vertical. Ignored by a thermometer.',
  readout: 'What the readout shows: the value with its unit (default) or the percent of the scale.',
  onAt: 'For an on/off signal: the lamp is lit at or above this value and dark below it. Unset keeps the lamp lit while a value is present, coloured by its threshold band.',
  parameter: 'Which parameter of the command this control sets. May be left blank when the command has exactly one parameter of the right type.',
  step: 'Distance between values. Defaults to 1 for a whole-number parameter, else a hundredth of the range.',
  mode: 'Slider (default) or stepper: − / + and Send.',
  stat: 'Which figure to show. Default average.',
  sparkline: 'Draw the measurement’s trend over the span under the figure. Default off.',
  fleetMaxAgeSeconds: 'The oldest a device’s latest reading may be, in seconds, and still count toward the total. Older readings are counted as stale in the coverage line under the figure. 60 to 604800; default 3600.',
  exactSeed: 'Start with the latest recorded reading. For a fixed range, use the latest reading within that range. On a stat card this applies to Latest.',
  previousPeriodDelta: 'Compare with the preceding period of the same length. Latest comparisons use exact readings.',
  deltaPolarity: 'Color the previous-period change by whether higher or lower is better. Neutral leaves the change uncolored. Default: higher is better.',
  bucketStatistic: 'Use a server statistic for each bucket. An explicit choice draws a bucket-only series.',
  bucketResolution: 'Choose the width of the history buckets. Leave unset to choose the width from the span.',
  timeBrush: 'Select a range from a single-device chart that follows the board time range and apply it to the board.',
  sort: 'Order of the categories. Default: as the data source lists them.',
  columns: 'Heading, unit and precision per measurement column; a column with none shows its name.',
  'columns.measurement': 'The measurement column this entry applies to.',
  'columns.label': 'Column heading. Defaults to the measurement name.',
  'columns.unit': 'Unit suffix shown beside the value.',
  'columns.precision': 'Decimal places to round displayed values to. Unset rounds to at most 3 decimals (4 significant digits under 1).',
  deviceColumns: 'Device fields to append after the measurement columns, in order.',
  'deviceColumns.source': 'Which device field to show. Presence and last seen report current state.',
  'deviceColumns.key': 'Exact top-level key in the device metadata JSON object. Required when the source is metadata.',
  'deviceColumns.label': 'Column heading. Defaults to the metadata key or translated device field name.',
  'thresholds.measurement': 'The measurement column this entry applies to.',
  ageLagSeconds: "Show a reading's age under it only when the reading is at least this many seconds older than the newest reading in the table (or stale). Unset shows every reading's age.",
  sortBy: 'The measurement the table is ordered by. Blank orders by device name.',
  sortDescending: 'Largest first.',
  oldestFirst: 'List the oldest bucket first. Unset lists the newest first.',
  pageSize: 'Devices per page. Default 20.',
  maxSeries: 'Most lines drawn when the chart shows one line per device. Default 5, at most 12. Each line costs one stored-history read, and the chart colours repeat after five; a group larger than this shows the first devices of the group and says how many it left out.',
  show: 'What to count: devices in an abnormal band of the measurement (default), or all devices.',
};

export const OPTION_DOC_OVERRIDES: Readonly<Record<string, Readonly<Record<string, string>>>> = {
  image: {
    openBoardSlot: 'Optional device slot on the destination board. When set, a board action passes the hotspot’s device into that slot.',
    selectionTarget: 'Slot on this board to re-point when selecting a hotspot’s device or anchor. Its type must match the action.',
    'thresholds.measurement': 'Exact measurement key shared by hotspots that use this band.',
    'thresholds.label': 'Band name included in the hotspot tooltip and accessible text. Defaults to the severity name.',
    'hotspots.warningAt': 'A numeric reading at or above this boundary uses the theme warning color when its measurement has no bands.',
  },
  map: {
    colorBy: 'Colour device markers by a measurement band, the most severe active device alarm, or online/offline status. Unset keeps the default marker.',
    measurement: 'The measurement used for bands. Unset uses the first measurement on the datasource.',
    thresholds: 'Bands for marker colour by measurement. Each threshold starts a band at its value.',
    rotateByHeading: 'Draw an arrow pointing in the direction reported by the device fix. A fix without heading stays a dot.',
    labelMeasurement: 'The measurement whose value is printed beside each device marker. A one-minute average from stored history is prefixed with ≈ until a live reading arrives. Blank hides the label.',
    showInstalledLocations: 'Add visible installed asset positions and area boundary markers. Requires installed location access and a data source that supports the layer.',
    clusterLocations: 'Group nearby fixes at the current zoom and show fix age when a device is selected.',
    fixStaleAfterSeconds: 'With clustering enabled, highlight fix age after this many seconds. Defaults to 300 seconds.',
    geofenceTokens: 'Comma-separated tokens of current geofences to overlay. Requires device read access.',
    tripPlayback: 'For a map bound to one device: draw its path over the dashboard time range (up to 31 days and 5,000 positions), with a control to play it. Off by default.',
  },
  'fleet-table': {
    'thresholds.measurement': 'The measurement or numeric metadata column to colour. Use metadata:<key> for metadata.',
    sortBy: 'Measurement name, presence, lastSeen, deviceType, location, area, or metadata:<key>. Blank orders by device name.',
  },
  'latest-card': {
    title: 'Heading shown in the widget frame. Defaults to the displayed measurement name.',
  },
  gauge: {
    title: 'Heading shown in the widget frame. Defaults to the displayed measurement name.',
    min: 'Low end of the gauge scale. Default 0.',
    max: 'High end of the gauge scale. Default 100.',
  },
  'linear-gauge': {
    title: 'Heading shown in the widget frame. Defaults to the displayed measurement name.',
  },
  'level-gauge': {
    title: 'Heading shown in the widget frame. Defaults to the displayed measurement name.',
  },
  battery: {
    title: 'Heading shown in the widget frame. Defaults to the displayed measurement name.',
    min: 'Value of an empty battery. Default 0 (the scale is percent unless you set min and max).',
    max: 'Value of a full battery. Default 100 (the scale is percent unless you set min and max).',
  },
  'status-light': {
    title: 'Heading shown in the widget frame. Defaults to the displayed measurement name.',
  },
  'signal-bars': {
    title: 'Heading shown in the widget frame. Defaults to the displayed measurement name.',
    thresholds: 'The steps of the signal, lowest first: one bar per entry, lit once the value reaches it and coloured by its level. At least two, at most eight.',
  },
  compass: {
    title: 'Heading shown in the widget frame. Defaults to the displayed measurement name.',
    precision: 'Decimal places of the heading. Default 0 (whole degrees). The heading is rounded first, then folded onto 0 to 360, so it never reads 360.',
    thresholds: 'Severity bands over the heading in degrees (0 to 360, after folding). Each entry starts a band at its value that runs to the next entry; below the first, and in a normal band, the needle keeps its own colour.',
  },
  'progress-ring': {
    title: 'Heading shown in the widget frame. Defaults to the displayed measurement name.',
    readout: 'What the middle of the ring shows: the percent of the scale (default) or the value with its unit.',
  },
  'stat-card': {
    title: 'Heading shown in the widget frame. Defaults to the displayed measurement name.',
  },
  'fleet-total': {
    title: 'Heading shown in the widget frame. Defaults to the displayed measurement name.',
    stat: 'Which total to show: the sum, average, minimum or maximum of each device’s latest reading, or how many devices contributed. Default sum.',
    precision: 'Decimal places of the figure. A count is always whole.',
  },
  'device-status': {
    staleAfterSeconds: 'Marks the card stale once its status has not been read for longer than this many seconds (it is re-read every 15 seconds, so only reads that keep failing make it stale). A device that is merely silent is not stale: whether it is online is the status itself. Unset, the age is shown and nothing is marked stale.',
  },
  'online-doughnut': {
    staleAfterSeconds: 'Marks the ring stale once the status of its devices has not been read for longer than this many seconds (it is re-read every 15 seconds, so only reads that keep failing make it stale). Unset, the age is shown and nothing is marked stale.',
  },
  'history-table': {
    columns: 'Which measurements are columns, in order, with a heading, unit and precision each. With none, the columns are the datasource’s measurements (or, when it names none, every measurement the device reported in the range). Every figure is the average of the readings in a time bucket.',
    precision: 'Decimal places to round displayed averages to, for a column that sets none. Unset rounds to at most 3 decimals (4 significant digits under 1). The CSV export is rounded the same way.',
    pageSize: 'Rows per page. Default 10. The CSV export holds every row, not just the page.',
    staleAfterSeconds: 'Marks the table stale once its history has not been read for longer than this many seconds (it is re-read at the end of each time bucket, so only reads that keep failing make it stale). Unset, the age is shown and nothing is marked stale.',
  },
  'scada-symbol': {
    symbol: 'Which process symbol to draw. Default pump.',
    energySymbol: 'Optional energy symbol to draw. Older packs draw the configured process symbol or the default pump.',
    onAt: 'The value at or above which the symbol is on (pump or motor running, valve open, breaker closed, light lit). Default 1. For a pipe, the smallest flow that counts; a negative flow shows the reverse direction. Not used by a tank or a sensor.',
    title: 'Heading shown in the widget frame. Defaults to the displayed measurement name.',
    measurement: 'The signal that drives the symbol. A 0/1 signal needs nothing else; a speed or current is read against On at.',
    min: 'Value of an empty tank. Used by the tank symbol only; set it with Max.',
    max: 'Value of a full tank. Used by the tank symbol only; set it with Min.',
    thresholds: 'Severity bands over the value. A value in a major or critical band shows the symbol as faulted, in that band’s colour; a tank takes its liquid colour from the band it is in.',
  },
  'status-grid': {
    worstFirst: 'Put the devices in the most severe band first (top-left). Off keeps the fleet’s own order.',
    measurement: 'The measurement each tile shows. Defaults to the first the datasource selects.',
    thresholds: 'Severity bands over the measurement. A tile takes the colour of the band its device’s latest reading is in; a reading outside every band, or in a normal band, keeps the neutral colour. A device with no reading is drawn hollow, never as OK.',
    staleAfterSeconds: 'Marks the grid stale once its newest reading in the fleet is older than this many seconds. Unset, the age is shown and nothing is marked stale.',
  },
  'state-timeline': {
    thresholds: 'The states of the measurement, lowest first: each entry starts a state at its value that lasts until the next entry. Give each a label and a level that colours it. Below the first entry the lane reads Normal. Each stretch is the state of the average of a time bucket, not an exact moment of change.',
    staleAfterSeconds: 'Marks the timeline stale once its history has not been read for longer than this many seconds (it is re-read at the end of each time bucket). Unset, the age is shown and nothing is marked stale.',
  },
  building: {
    buildingToken: 'Preview: may change in a minor release. The ID of the building to show, and nothing else of it. Its name, rooms and devices are read when the board is open, as far as the person looking at it may see them. Not available on a public link.',
  },
  'fleet-count': {
    measurement: 'The measurement whose bands flag a device. Defaults to the first the datasource selects.',
  },
  'command-slider': {
    min: "Lowest value, used only when the command's parameter declares no minimum.",
    max: "Highest value, used only when the command's parameter declares no maximum.",
  },
  'timeseries-chart': {
    seriesType: 'Bar and area use stored time buckets for one device grouped by measurement. These modes support threshold bands and CSV, including in the wallboard download. Alarm, command and note markers, time brush, exact readings and PNG are unavailable.',
    compareTo: 'Overlay an earlier window for one device grouped by measurement. Previous period shifts by the board span, day ago by 24 hours and week ago by 168 hours. The same export and chart controls apply as in bar and area mode.',
    pastDaysBand: 'Shade the lowest to highest bucket value at the same time on the past days, for one device and one measurement over a chart range of up to 24 hours. It is a comparison with those days, not a forecast or an alarm limit. The same export and chart controls apply as in bar and area mode. Off by default.',
    pastDays: 'How many past days the band compares with, from 2 to 7 (default 7). Each day costs one history read.',
    bucketStatistic: 'Statistic applied to readings in each time bucket. For a cumulative counter, a daily sum adds the recorded counter values. Use interval consumption readings to sum daily usage.',
    min: 'Low end of the value axis. Unset, the axis starts where the chart picks. A reading or threshold below it still shows: the axis widens to take it in.',
    max: 'High end of the value axis, above min. Unset, the chart picks. A reading or threshold above it still shows: the axis widens to take it in.',
    groupBy: 'One line per measurement of one device (the default), or one line per device of a group for the measurement set below. Per device, stored history is drawn as the average of each time bucket (the chart says so), and thresholds are reference lines over it.',
    measurement: 'The measurement compared across the group. Defaults to the first the datasource selects. Used only with one line per device.',
    markAlarms: 'Mark this device’s alarms on the chart, from raise to clear. Not drawn with one line per device.',
    markCommands: 'Mark the commands sent to this device on the chart. Not drawn with one line per device.',
    markNotes: 'Mark the notes people pinned to this dashboard or this device on the chart. Shown when the board is viewed in the console or /dash. Not drawn with one line per device or on a public link.',
  },
  'bar-chart': {
    groupBy: 'One bar per measurement (the default), or per device of the group for the measurement set below.',
  },
  'command-button': {
    maxRows: 'Recent commands shown in the history. Default 20.',
    commandName: 'Command key issued to the target device. Without it the widget cannot send.',
    commandLabel: 'Text on the send button. Defaults to the command key.',
    parameterSchema: "The command's parameter descriptors, baked in as JSON at author time. Drives the typed form.",
  },
};
