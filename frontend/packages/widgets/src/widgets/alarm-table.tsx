// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useDeviceNavigation } from '../board-navigation';

// alarm-table — the raised alarms in the widget's scope (ADR-041), newest first, with
// a severity stripe per row. When the runtime supplies an action seam AND the viewer
// holds alarm:write, each active row gets Acknowledge / Clear controls; otherwise the
// table is read-only. Bound through the hub's alarm channel, so it renders identically
// from live data or the synthetic preview source.

import { formatUnit, type AlarmRow, type AlarmTypeTab, type WidgetActions } from '@devicechain/dashboards';
import { Fragment, useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react';

import {
  type AlarmStreamState,
  css,
  fontVar,
  FlashValue,
  formatDateTime,
  optBoolean,
  optNumber,
  optString,
  spaceVar,
  useElementSize,
  useSeverityColors,
  useWidgetSelect,
  useWidgetTimeZone,
  WidgetFrame,
  type WidgetProps,
} from '@devicechain/widget-sdk';

import { alarmStrings, type AlarmStrings } from '../alarm-strings';
import { AlarmTypeTabsStrip, panelDomId, tabDomId } from './alarm-type-tabs';
import { activeAlarmSeverity, severityColor, severityLabel } from './severity';
import { Button } from '../controls/base';
import { Tooltip, TooltipButton } from '../controls/tooltip';

const cell: CSSProperties = { padding: '6px 10px', textAlign: 'left', whiteSpace: 'nowrap' };
const headCell: CSSProperties = {
  ...cell,
  position: 'sticky',
  top: 0,
  background: css('card'),
  fontSize: fontVar('xs'),
  fontWeight: 600,
  textTransform: 'uppercase',
  letterSpacing: '0.04em',
  color: css('muted-foreground'),
  borderBottom: `1px solid ${css('border')}`,
  zIndex: 1,
};
// The row's actions stay at the right edge while the rest scrolls under them.
const stickyActions: CSSProperties = {
  position: 'sticky',
  right: 0,
  textAlign: 'right',
  background: css('card'),
  boxShadow: `inset 1px 0 ${css('border')}`,
};

// statusLabel collapses the 4-state model (state × acknowledged) into the one signal an
// operator reads, matching the console's alarm badges: cleared wins regardless of the
// acknowledged flag; an active alarm is "Acknowledged" once owned, else "Active".
// Below this measured width the table drops its lowest-value columns (Status, Raised) rather
// than clipping or scrolling sideways: severity, originator, alarm and value are what an
// operator reads at a glance, and the text columns wrap instead of pushing the value off the
// right edge (a phone's single column is ~390 px). Unmeasured (first frame, jsdom) keeps every
// column on one line.
//
// At or above it the width alone decides nothing: whether seven columns fit a half-width card
// depends on what is in them, so the table measures what its columns ask for and gives up only
// the ones that do not fit (fitAlarmColumns).
export const ALARM_TABLE_NARROW_PX = 480;

// The columns a table can do without, in the order it gives them up: the device type first (its
// tab says it too), then the status (the row's actions and the alarm's presence say most of
// it), and the time it was raised last, because when an alarm started is the one of the three an
// operator cannot read anywhere else on the row.
export const ALARM_OPTIONAL_COLUMNS = ['type', 'status', 'raised'] as const;
export type AlarmOptionalColumn = (typeof ALARM_OPTIONAL_COLUMNS)[number];

export interface AlarmColumnFit {
  // The optional columns left out.
  hidden: readonly AlarmOptionalColumn[];
  // Even without them the row is wider than the table: the text columns wrap (the narrow
  // layout), since a cut-off value is worse than a two-line alarm key.
  wrap: boolean;
}

const FITS: AlarmColumnFit = { hidden: [], wrap: false };

// A rendered width is a fraction of a pixel; a column set within this of the room it has fits.
const FIT_SLACK_PX = 0.5;

// fitAlarmColumns decides which optional columns a table `available` px wide can show. `demand`
// is what the row asks for with every column on one line, and `optional` what each optional
// column that is present contributes to it. Columns go in ALARM_OPTIONAL_COLUMNS order until the
// rest fits; nothing is given up that does not have to be.
export function fitAlarmColumns(
  available: number,
  demand: number,
  optional: Partial<Record<AlarmOptionalColumn, number>>,
): AlarmColumnFit {
  const hidden: AlarmOptionalColumn[] = [];
  let need = demand;
  for (const column of ALARM_OPTIONAL_COLUMNS) {
    if (need <= available + FIT_SLACK_PX) break;
    const width = optional[column];
    if (width === undefined) continue;
    hidden.push(column);
    need -= width;
  }
  return { hidden, wrap: need > available + FIT_SLACK_PX };
}

// Everything on a row that sets a column's width. A change in any of it re-measures the table.
function rowDemandKey(alarm: AlarmRow): string {
  return [
    alarm.token,
    alarm.severity,
    alarm.state,
    alarm.acknowledged,
    alarm.originatorType,
    alarm.originatorToken,
    alarm.originatorName,
    alarm.deviceType ? (alarm.deviceType.name ?? alarm.deviceType.token) : '',
    alarm.alarmKey,
    alarm.alarmName,
    alarm.lastValue,
    alarm.unit,
    alarm.raisedTime,
  ].join('\u0001');
}

// A counter that moves when a font finishes loading: text measured in the fallback face is not
// the width it will be drawn at.
function useFontsLoaded(): number {
  const [loaded, setLoaded] = useState(0);
  useEffect(() => {
    const fonts = typeof document === 'undefined' ? undefined : document.fonts;
    if (!fonts || typeof fonts.addEventListener !== 'function') return undefined;
    const bump = () => setLoaded((n) => n + 1);
    fonts.addEventListener('loadingdone', bump);
    return () => fonts.removeEventListener('loadingdone', bump);
  }, []);
  return loaded;
}

// A narrow table's text cells: tighter padding, and a long originator or alarm key wraps
// across lines rather than widening the table past its box. Identifiers break at their
// hyphens first (see hyphenBreaks); `break-word` splits inside a word only when a single
// segment is wider than the cell. `anywhere` is deliberately NOT used: it also lowers the
// column's min-content width, so a squeezed column was split mid-word ("engine-overhea|t")
// instead of at a hyphen.
const narrowCell: CSSProperties = {
  ...cell,
  padding: '6px 6px',
  whiteSpace: 'normal',
  overflowWrap: 'break-word',
  wordBreak: 'normal',
};

// hyphenBreaks renders an identifier with a break opportunity after each hyphen, so a
// hyphenated key ("tyre-pressure-low") wraps as "tyre-/pressure-/low". The <wbr> also keeps
// the column's min-content width at the longest segment, which is what lets the table
// shrink at 390 px without pushing the Value column off the edge.
export function hyphenBreaks(text: string): ReactNode {
  // Split after each hyphen, keeping it on the left part. Not a lookbehind regex: this is a
  // published package, and a lookbehind literal is a parse error in older WebKit.
  const parts = text.split('-').map((p, i, all) => (i < all.length - 1 ? `${p}-` : p));
  return parts.map((part, i) => (
    <Fragment key={i}>
      {i > 0 ? <wbr /> : null}
      {part}
    </Fragment>
  ));
}

// The tabs a type-grouping table shows. By default every device type with an active alarm; an
// authored `deviceTypes` list (`[{ token }]`) pins WHICH types and their ORDER instead, and a type
// not listed is under All only. A pinned type with no active alarm still gets its tab (at no badge),
// named by its token when no alarm has told us its name.
export function shownTabs(discovered: readonly AlarmTypeTab[], pinned: readonly string[]): AlarmTypeTab[] {
  if (pinned.length === 0) return [...discovered];
  const byToken = new Map(discovered.map((t) => [t.token, t]));
  const seen = new Set<string>();
  const out: AlarmTypeTab[] = [];
  for (const token of pinned) {
    if (seen.has(token)) continue;
    seen.add(token);
    out.push(byToken.get(token) ?? { token, name: null, active: 0, worstSeverity: null });
  }
  return out;
}

function pinnedTypes(widget: WidgetProps<AlarmStreamState>['widget']): string[] {
  const list = widget.options?.deviceTypes;
  if (!Array.isArray(list)) return [];
  return list.flatMap((item) => {
    const token = (item as { token?: unknown } | null)?.token;
    return typeof token === 'string' && token !== '' ? [token] : [];
  });
}

function statusLabel(alarm: AlarmRow, strings: AlarmStrings['rows']): string {
  if (alarm.state === 'CLEARED') return strings.cleared;
  return alarm.acknowledged ? strings.acknowledged : strings.active;
}

function FilterChips({ label, choices, selected, setSelected }: {
  label: string;
  choices: Record<string, string>;
  selected: string | undefined;
  setSelected: (value: string | undefined) => void;
}) {
  return (
    <div role="group" aria-label={label} style={{ display: 'flex', flexWrap: 'wrap', gap: spaceVar(1), alignItems: 'center' }}>
      <span style={{ fontSize: fontVar('sm') }}>{label}</span>
      {Object.entries(choices).map(([key, word]) => (
        <Button
          key={key}
          type="button"
          aria-pressed={selected === key}
          onClick={() => setSelected(selected === key ? undefined : key)}
          style={{
            fontSize: fontVar('sm'), color: css('foreground'), background: css(selected === key ? 'muted' : 'card'),
            border: '1px solid ' + css(selected === key ? 'foreground' : 'border'), borderRadius: spaceVar(3),
            fontWeight: selected === key ? 700 : 400, padding: spaceVar(1) + ' ' + spaceVar(2),
          }}
        >
          {word}
        </Button>
      ))}
    </div>
  );
}

export function AlarmTable({ widget, data, actions }: WidgetProps<AlarmStreamState>) {
  const { total, loading } = data;
  const strings = alarmStrings();
  const rowStrings = strings.rows;
  const viewerFilters = optBoolean(widget.options, 'viewerFilters');
  const [filterSeverity, setFilterSeverity] = useState<string>();
  const [filterState, setFilterState] = useState<string>();
  const filtering = viewerFilters && (filterSeverity !== undefined || filterState !== undefined);
  const failed = data.error != null;
  // Narrow the authorized, authored page already in view. Keep the server total to identify caps.
  // Once its read fails, a filterable table cannot make previously hidden rows visible.
  const visiblePage = viewerFilters && failed ? [] : data.alarms;
  const alarms = filtering ? visiblePage.filter((alarm) =>
    (filterSeverity === undefined || alarm.severity === filterSeverity) &&
    (filterState === undefined || alarm.state === filterState)) : visiblePage;
  const capped = total > data.alarms.length;
  // Actions render only when the runtime supplies a seam AND the viewer may write.
  const canAct = actions?.can('alarm:write') ?? false;
  const [sizeRef, size] = useElementSize<HTMLDivElement>();
  const severity = useSeverityColors();
  const tableRef = useRef<HTMLTableElement>(null);
  const fontsLoaded = useFontsLoaded();
  const tooNarrow = size.width > 0 && size.width < ALARM_TABLE_NARROW_PX;
  // Grouped by device type: a tab strip above the table. `typeTabs` is set only for a table whose
  // descriptor groups, so an ungrouped one runs none of this and renders exactly as it always has.
  const typeTabs = data.typeTabs;
  const tabs = typeTabs ? shownTabs(typeTabs.tabs, pinnedTypes(widget)) : [];
  const stripShown = typeTabs !== undefined && tabs.length > 0;
  const selectTab = typeTabs?.select;
  const selectedType = typeTabs?.selected ?? null;
  // A selection the pin dropped must not leave the table filtered to a tab the viewer cannot see.
  const dropped = stripShown && selectedType !== null && !tabs.some((t) => t.token === selectedType);
  useEffect(() => {
    if (dropped) selectTab?.(null);
  }, [dropped, selectTab]);
  const idBase = useId();
  // Round the triggering value to a fixed precision when configured; unset keeps the raw
  // value (formatValue's default), matching the table widget. An alarm's raw lastValue is
  // otherwise a full-width float (e.g. 31.19073834583732).
  const precision = optNumber(widget.options, 'precision');
  const timeZone = useWidgetTimeZone();
  // The type column is redundant inside a type's own tab.
  const typeWanted = stripShown && selectedType === null;

  // Which columns fit. The table is first laid out with every column on one line; if that row is
  // wider than the table, the columns' own rendered widths (in an overflowing table each is
  // exactly what its content asks for) say which to give up, and it is drawn again without them
  // before the browser paints. The decision belongs to one state of the table (`fitKey`: its
  // width and everything that sets a column's width), so any change measures afresh, with every
  // column back, rather than judging a new row by the columns an old one left.
  const fitKey = [
    size.width,
    fontsLoaded,
    canAct,
    typeWanted,
    precision,
    timeZone,
    loading,
    ...alarms.map(rowDemandKey),
  ].join('\u0002');
  const [measured, setMeasured] = useState<{ key: string; fit: AlarmColumnFit } | null>(null);
  const fit = measured !== null && measured.key === fitKey ? measured.fit : FITS;
  useLayoutEffect(() => {
    // Under the threshold the narrow layout is chosen outright; a decision already made for
    // this state stands (the table now shows the reduced set, which is not what to measure).
    if (tooNarrow || (measured !== null && measured.key === fitKey)) return;
    const box = sizeRef.current;
    const table = tableRef.current;
    if (!box || !table) return;
    const available = box.clientWidth;
    // Nothing laid out (jsdom, a detached or hidden board): keep every column.
    if (available <= 0) return;
    const demand = table.getBoundingClientRect().width;
    if (demand <= available + FIT_SLACK_PX) return;
    const optional: Partial<Record<AlarmOptionalColumn, number>> = {};
    for (const column of ALARM_OPTIONAL_COLUMNS) {
      const head = table.querySelector(`th[data-column="${column}"]`);
      if (head) optional[column] = head.getBoundingClientRect().width;
    }
    setMeasured({ key: fitKey, fit: fitAlarmColumns(available, demand, optional) });
  }, [fitKey, measured, tooNarrow, sizeRef]);

  const narrow = tooNarrow || fit.wrap;
  const shows = (column: AlarmOptionalColumn) => !narrow && !fit.hidden.includes(column);
  const statusColumn = shows('status');
  const raisedColumn = shows('raised');
  const typeColumn = typeWanted && shows('type');
  const columns = 5 + (statusColumn ? 1 : 0) + (raisedColumn ? 1 : 0) + (typeColumn ? 1 : 0) + (canAct ? 1 : 0);
  const text = narrow ? narrowCell : cell;
  const compactHead = narrow ? { ...headCell, padding: narrowCell.padding, whiteSpace: narrowCell.whiteSpace } : headCell;
  // Opt-in directional flash on the triggering value, per row (keyed by alarm token).
  const flash = optBoolean(widget.options, 'flashOnChange');
  // Drill: when a `selectionTarget` slot is configured AND the renderer wired a selection
  // callback (view mode, a host that supports it), a device originator becomes a link that
  // re-points that slot — driving the per-device widgets to the clicked thermostat
  // (ADR-039 selection amendment). Absent either, the originator is plain text.
  const select = useWidgetSelect();
  const selectionTarget = optString(widget.options, 'selectionTarget');
  const navigation = useDeviceNavigation(widget);
  const openBoard = navigation?.run;
  const drillTo = openBoard ?? (select && selectionTarget
    ? (deviceToken: string) => select({ slot: selectionTarget, binding: { kind: 'device', deviceToken } })
    : undefined);
  const title = optString(widget.options, 'title');
  const tab = tabs.find(({ token }) => token === selectedType);

  return (
    <WidgetFrame title={title} severity={failed ? undefined : activeAlarmSeverity(alarms)} flush boardExportRows={loading || dropped || failed || (filtering && capped) ? undefined : async () => {
      const { roundTo } = await import('../history-model');
      return {
        name: [title || widget.id, tab?.name ?? tab?.token].filter(Boolean).join('-'),
        columns: [
          rowStrings.severity, rowStrings.status, rowStrings.originator,
          ...(typeColumn ? [strings.deviceType] : []),
          rowStrings.alarm, rowStrings.value, rowStrings.raised,
        ],
        rows: alarms.map((alarm) => [
          strings.severity[alarm.severity] ?? severityLabel(alarm.severity),
          statusLabel(alarm, rowStrings),
          alarm.originatorToken ?? alarm.originatorType,
          ...(typeColumn ? [alarm.deviceType?.name ?? alarm.deviceType?.token] : []),
          alarm.alarmKey, alarm.lastValue === null ? null : roundTo(alarm.lastValue, precision), alarm.raisedTime,
        ]),
      };
    }}>
      <div style={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
        {stripShown && typeTabs ? (
          <AlarmTypeTabsStrip
            tabs={tabs}
            selected={dropped ? null : selectedType}
            onSelect={typeTabs.select}
            idBase={idBase}
          />
        ) : null}
        <div
          ref={sizeRef}
          tabIndex={0}
          style={{ flex: 1, minHeight: 0, overflow: 'auto' }}
          {...(stripShown
            ? { role: 'tabpanel', id: panelDomId(idBase), 'aria-labelledby': tabDomId(idBase, dropped ? null : selectedType) }
            : { role: 'region', 'aria-label': rowStrings.scrollLabel })}
        >
          {viewerFilters ? (
            <div style={{ display: 'grid', gap: spaceVar(1), padding: spaceVar(2), color: css('foreground') }}>
              <FilterChips label={rowStrings.severity} choices={strings.severity} selected={filterSeverity} setSelected={setFilterSeverity} />
              <FilterChips label={rowStrings.status} choices={{ ACTIVE: rowStrings.active, CLEARED: rowStrings.cleared }} selected={filterState} setSelected={setFilterState} />
            </div>
          ) : null}
          <table
            ref={tableRef}
            style={{
              width: '100%',
              borderCollapse: 'collapse',
              fontSize: fontVar('md'),
              color: css('foreground'),
              fontVariantNumeric: 'tabular-nums',
            }}
          >
            <thead>
              <tr>
                <th style={{ ...headCell, width: 4, padding: 0 }} aria-hidden="true" />
                <th scope="col" style={compactHead}>
                  {rowStrings.severity}
                </th>
                {statusColumn ? (
                  <th scope="col" data-column="status" style={headCell}>
                    {rowStrings.status}
                  </th>
                ) : null}
                <th scope="col" style={compactHead}>
                  {rowStrings.originator}
                </th>
                {typeColumn ? (
                  <th scope="col" data-column="type" style={headCell}>
                    {strings.deviceType}
                  </th>
                ) : null}
                <th scope="col" style={compactHead}>
                  {rowStrings.alarm}
                </th>
                <th scope="col" style={{ ...compactHead, textAlign: 'right' }}>
                  {rowStrings.value}
                </th>
                {raisedColumn ? (
                  <th scope="col" data-column="raised" style={headCell}>
                    {rowStrings.raised}
                  </th>
                ) : null}
                {canAct ? (
                  <th scope="col" style={{ ...compactHead, ...stickyActions, zIndex: 2 }}>
                    {rowStrings.actions}
                  </th>
                ) : null}
              </tr>
            </thead>
            <tbody>
              {alarms.length === 0 ? (
                <tr>
                  <td colSpan={columns} style={{ ...cell, textAlign: 'center', color: css('muted-foreground') }}>
                    {failed ? rowStrings.readFailed : loading ? rowStrings.loading
                      : filtering ? capped ? rowStrings.noLoadedMatches : rowStrings.noMatches
                      : capped ? rowStrings.noLoadedMatches : rowStrings.empty}
                  </td>
                </tr>
              ) : (
                alarms.map((alarm) => {
                  const color = severityColor(severity, alarm.severity);
                  return (
                    <tr key={alarm.token} style={{ borderBottom: `1px solid ${css('border')}` }}>
                      <td aria-hidden="true" style={{ padding: 0, width: 4, background: color }} />
                      <td style={text}>
                        <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                          <span
                            aria-hidden="true"
                            style={{ width: 8, height: 8, borderRadius: '50%', background: color, flexShrink: 0 }}
                          />
                          {strings.severity[alarm.severity] ?? severityLabel(alarm.severity)}
                        </span>
                      </td>
                      {statusColumn ? <td style={{ ...cell, color: css('muted-foreground') }}>{statusLabel(alarm, rowStrings)}</td> : null}
                      <td style={text}>
                        <OriginatorCell alarm={alarm} drillTo={drillTo} navigationLabel={navigation?.label} strings={rowStrings} />
                      </td>
                      {typeColumn ? (
                        <td style={{ ...cell, color: css('muted-foreground') }}>
                          {alarm.deviceType ? (alarm.deviceType.name ?? alarm.deviceType.token) : '—'}
                        </td>
                      ) : null}
                      <Tooltip text={alarm.alarmKey}><td style={text}>
                        {hyphenBreaks(alarm.alarmName?.trim() || alarm.alarmKey)}
                      </td></Tooltip>
                      <td style={{ ...text, textAlign: 'right' }}>
                        <FlashValue
                          value={alarm.lastValue}
                          precision={precision}
                          unit={formatUnit(alarm.unit) || undefined}
                          enabled={flash}
                          identity={alarm.token}
                        />
                      </td>
                      {raisedColumn ? (
                        <td style={{ ...cell, color: css('muted-foreground') }}>
                          {formatDateTime(alarm.raisedTime, timeZone)}
                        </td>
                      ) : null}
                      {canAct ? (
                        <td style={{ ...cell, ...(narrow && { padding: narrowCell.padding }), ...stickyActions }}>
                          {/* actions is defined whenever canAct is true. */}
                          <AlarmRowActions alarm={alarm} actions={actions as WidgetActions} strings={rowStrings} stacked={narrow} />
                        </td>
                      ) : null}
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
        {failed || (viewerFilters && !loading) || capped ? (
          <div
            role={viewerFilters || failed ? 'status' : undefined}
            style={{
              padding: '4px 10px',
              fontSize: fontVar('xs'),
              color: css('muted-foreground'),
              borderTop: `1px solid ${css('border')}`,
            }}
          >
            {failed ? rowStrings.readFailed
              : filtering && capped ? rowStrings.filteredPage(alarms.length, data.alarms.length, total)
              : capped ? rowStrings.shown(alarms.length, total)
              : strings.breakdown.total(alarms.length)}
          </div>
        ) : null}
      </div>
    </WidgetFrame>
  );
}

// OriginatorCell renders the alarm's originator. When drill is wired AND the originator
// is a device (it carries a token), it is a link that re-points the target slot to that
// device; otherwise it is plain text (the token, or the originator type when tokenless).
// The drill target is a device binding — a building-scoped alarm table's originators are
// already members of the context, so the drill stays in-context.
function OriginatorCell({
  alarm,
  drillTo,
  navigationLabel,
  strings,
}: {
  alarm: AlarmRow;
  drillTo: ((deviceToken: string) => void) | undefined;
  navigationLabel?: string;
  strings: AlarmStrings['rows'];
}) {
  const token = alarm.originatorToken ?? alarm.originatorType;
  const label = alarm.originatorName?.trim() || token;
  if (drillTo && alarm.originatorType === 'device' && alarm.originatorToken) {
    return (
      <TooltipButton
        type="button"
        onClick={() => drillTo(token)}
        tip={navigationLabel ? `${navigationLabel} · ${token}` : strings.drill(token)}
        style={{
          padding: 0,
          border: 'none',
          background: 'none',
          font: 'inherit',
          color: css('primary'),
          cursor: 'pointer',
          textDecoration: 'underline',
          textUnderlineOffset: 2,
        }}
      >
        {hyphenBreaks(label)}
      </TooltipButton>
    );
  }
  return <Tooltip text={token}><span>{hyphenBreaks(label)}</span></Tooltip>;
}

const actionButton: CSSProperties = {
  padding: '2px 8px',
  fontSize: fontVar('sm'),
  lineHeight: 1.4,
  borderRadius: 4,
  border: `1px solid ${css('border')}`,
  background: css('card'),
  color: css('foreground'),
  cursor: 'pointer',
};

// AlarmRowActions owns the pending/error state for one row's Acknowledge / Clear. Only
// an ACTIVE alarm is actionable (a cleared — or any future non-active — state shows
// "—"); an acknowledged one still shows Clear. After a successful mutation the hub
// reconciles the table, so the row updates itself.
function AlarmRowActions({ alarm, actions, strings, stacked }: {
  alarm: AlarmRow;
  actions: WidgetActions;
  strings: AlarmStrings['rows'];
  /** One button above the other, where the table has no room for both side by side. */
  stacked: boolean;
}) {
  const severity = useSeverityColors();
  const [pending, setPending] = useState<'ack' | 'clear' | null>(null);
  const [failed, setFailed] = useState(false);

  if (alarm.state !== 'ACTIVE') {
    return <span style={{ color: css('muted-foreground') }}>—</span>;
  }

  const run = (kind: 'ack' | 'clear', op: () => Promise<void>) => {
    setPending(kind);
    setFailed(false);
    // Call op() synchronously (so an immediate dispatch is observable) but guard a
    // synchronous throw too, so a misbehaving seam can't leave the row stuck-disabled.
    let promise: Promise<void>;
    try {
      promise = op();
    } catch {
      setFailed(true);
      setPending(null);
      return;
    }
    promise.catch(() => setFailed(true)).finally(() => setPending(null));
  };

  return (
    <span style={{ display: 'inline-flex', gap: 6, justifyContent: 'flex-end', ...(stacked ? { flexDirection: 'column' } : { alignItems: 'center' }) }}>
      {failed ? (
        <Tooltip text={strings.failed}><span
          role="img"
          aria-label={strings.failed}
          style={{ color: severityColor(severity, 'CRITICAL'), fontSize: fontVar('sm') }}
        >
          ⚠
        </span></Tooltip>
      ) : null}
      {!alarm.acknowledged ? (
        <Button
          type="button"
          style={{ ...actionButton, opacity: pending ? 0.6 : 1 }}
          disabled={pending !== null}
          aria-busy={pending === 'ack'}
          aria-label={strings.acknowledgeAlarm(alarm.alarmKey)}
          onClick={() => run('ack', () => actions.acknowledgeAlarm(alarm.token))}
        >
          {pending === 'ack' ? '…' : strings.acknowledge}
        </Button>
      ) : null}
      <Button
        type="button"
        style={{ ...actionButton, opacity: pending ? 0.6 : 1 }}
        disabled={pending !== null}
        aria-busy={pending === 'clear'}
        aria-label={strings.clearAlarm(alarm.alarmKey)}
        onClick={() => run('clear', () => actions.clearAlarm(alarm.token))}
      >
        {pending === 'clear' ? '…' : strings.clear}
      </Button>
    </span>
  );
}
