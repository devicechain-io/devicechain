// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// ConnectedWidget is the one place the imperative DashboardHub meets the pure widget
// contract. It looks the widget up in the host's REGISTRY and dispatches on the registered
// descriptor's data CHANNEL: a measurement widget subscribes its datasource (windowed per its
// binding policy); an alarm widget subscribes its scope+filters through the hub's alarm
// channel; and so on. Either way it resolves the data and renders the registered component
// with { widget, data }. A dashboard renderer maps over its widgets rendering one
// ConnectedWidget each.
//
// Each widget renders inside its own containment (widget-containment.tsx): a throw shows a
// local diagnostic with a reset control and the siblings keep rendering. A widget the
// registry cannot resolve (an unknown or unavailable package, a version it cannot read) is a
// placeholder with a specific reason: it reads nothing — no channel, no availability query —
// and is handed no actions.

import { sharedStrings, unresolvedWidgetDetail } from './shared-strings';
import {
  DEFAULT_TIME_RANGE_SECONDS,
  UNKNOWN_WIDGET_TYPE,
  type MeasurementSample,
  type UnresolvedWidgetReason,
  type MeasurementStreamState,
  type WidgetActions,
  type WidgetDataSource,
  type WidgetDescriptor,
  type WidgetInstance,
} from '@devicechain/dashboards';
import {
  newestSampleTime,
  optBoolean,
  resolveStaleAfterSeconds,
  WidgetCandidatesProvider,
  WidgetDeclaredMetricsProvider,
  WidgetFreshnessProvider,
  WidgetSelectProvider,
  useWidgetScale,
  useWidgetTimeRange,
  type WidgetFreshness,
  type WidgetRegistry,
} from '@devicechain/widget-sdk';
import { isForbiddenError } from '@devicechain/client';
import { useCallback, useContext, useEffect, useMemo, useState, type ComponentType, type ReactNode } from 'react';

import { alarmSubscription, commandSubscription, distributionMode, drawsSpan, groupsAlarmsByDeviceType, historyMode, hostReadsDatasource, incidentHistoryMode, measurementSpan, measurementIsMembersOnly, measurementWindow, memberHistoryMode, membersMode, presenceMode, wantsEventMarkers } from './binding-policy';
import { useHeld } from './use-held';
import { accessStrings } from './access-strings';
import { defaultWidgetRegistry } from './default-registry';
import {
  css,
  fontVar,
  optString,
  pickSample,
  primaryMeasurementName,
  spaceVar,
  useAlarmStream,
  useCommandStream,
  useDatasourceAvailability,
  useLocationStream,
  useMeasurementStream,
  useWidgetCandidates,
  useWidgetSelect,
  useWidgetSubject,
  WidgetSubjectProvider,
  WidgetFrame,
} from '@devicechain/widget-sdk';
import { WidgetContainment, useReportRejection } from './widget-containment';
import { ChunkLoadingFrame, lazyChunk } from './widgets/lazy-chunk';
import type { AggregateFeedProps } from './aggregate-feed';
import { newestActual, readingStrings, useChartBuckets, useExactSeed, useStoredLatest } from './reading-feeds';
import { readsPeriodHistory } from './period-history';
import { chartHistory, chartPresentation, comparesPeriods, seedNames, wantsExactSeed } from './reading-options';
import { usePeriodDelta } from './period-delta';
import type { GroupedAlarmProps } from './widgets/alarm-grouped';
import type { EventMarkersFeedProps } from './event-markers-feed';
import type { FleetFeedProps } from './fleet-feed';
import type { FleetTotalFeedProps } from './fleet-total-feed';
import type { HistoryFeedProps } from './history-feed';
import type { PresenceFeedProps } from './presence-feed';
import { narrowActions, narrowCandidates, narrowSelect } from './widget-host';
import { MapDataSourceContext } from './map-runtime-context';
import { DeviceInfoSource } from './device-info-source';
import { WidgetDataSourceContext } from './widget-data-source';
import { BoardCommandAttempts, BoardCommandAttemptsContext, CommandHostActionsContext, useCommandActionIdentity } from './command-attempt';
import { CommandActualStateFeed } from './command-actual-state';
import { Tooltip } from './controls/tooltip';

export interface ConnectedWidgetProps {
  widget: WidgetInstance;
  hub: WidgetDataSource;
  // The registry that resolves the widget's component, channel and binding policy. Omitted =
  // the built-in registry. A host composing extension packages passes the SAME registry it
  // parsed the definition with.
  registry?: WidgetRegistry;
  // The action seam (writes). Narrowed per widget to the interactions its descriptor
  // declares; undefined = read-only.
  actions?: WidgetActions;
  // Optional history backfill for this widget (from bucketedMeasurements), seeded
  // under the live tail so a chart isn't blank until the first live sample. Ignored by
  // every channel but measurement (the others reconcile from a query, not a history seed).
  initialSamples?: MeasurementSample[];
  // When `initialSamples` was read up to (epoch ms). A seed read after the live feed resumed from an
  // interruption replaces what the widget held from before it (useMeasurementStream).
  initialSamplesAsOf?: number;
  // Called when the widget's live feed resumes after an interruption: the host reads its history
  // again. Omitted: the outage stays drawn as a gap.
  onReconnect?: () => void;
}

export function ConnectedWidget(props: ConnectedWidgetProps) {
  const { widget, actions } = props;
  const registry = props.registry ?? defaultWidgetRegistry();
  const board = useContext(BoardCommandAttemptsContext);
  const actionIdentity = useCommandActionIdentity(actions);
  const { id, type } = widget;
  // A standalone host owns one widget here. Keep its attempts above the content
  // branches that can remount when the binding changes or the widget recovers.
  const attempts = useMemo(
    () => ({ actionIdentity, id, type, store: board ?? (actionIdentity.send ? new BoardCommandAttempts() : null) }),
    [board, actionIdentity, id, type],
  ).store;
  // A change to what the widget is configured with retries a widget that threw on the old one.
  const resetKey = JSON.stringify([widget.type, widget.options ?? null, widget.datasource ?? null]);
  return (
    <BoardCommandAttemptsContext.Provider value={attempts}>
      <CommandHostActionsContext.Provider value={actions}>
        <WidgetContainment title={optString(widget.options, 'title')} resetKey={resetKey}>
          <ConnectedWidgetBody {...props} registry={registry} />
        </WidgetContainment>
      </CommandHostActionsContext.Provider>
    </BoardCommandAttemptsContext.Provider>
  );
}

type BodyProps = ConnectedWidgetProps & { registry: WidgetRegistry };

// The component a registration renders. Its props are erased in the registry (one registry
// holds components of every channel); the channel adapters below supply the matching data.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
type AnyWidgetComponent = ComponentType<any>;

function ConnectedWidgetBody({ widget, hub, registry, actions, initialSamples, initialSamplesAsOf, onReconnect }: BodyProps) {
  const range = useWidgetTimeRange();
  const unresolved = widget.type === UNKNOWN_WIDGET_TYPE;
  const descriptor = unresolved ? undefined : registry.descriptor(widget.type);
  const implementation = unresolved ? undefined : registry.implementation(widget.type);

  // A widget bound to a since-deleted device (its stable token no longer resolves)
  // shows an "unavailable" pane rather than a blank one — checked optimistically, so a
  // valid widget renders from its stream without waiting on this. An unresolved widget asks
  // nothing: it is never given a datasource to check. Nor does a widget whose descriptor
  // binds none (label, image, the selector): a datasource left on its stored JSON is one it
  // never reads, so it must not turn the widget into an "unavailable" pane.
  const readsDatasource = descriptor !== undefined && descriptor.datasource.mode !== 'none';
  const availability = useDatasourceAvailability(hub, readsDatasource ? widget.datasource : undefined);
  const supported = useDatasourceSupported(hub, readsDatasource ? widget.datasource : undefined);
  const subject = useWidgetSubject();
  const deviceToken = widget.datasource?.kind === 'device' ? widget.datasource.deviceToken : undefined;
  const deviceName = readsDatasource && deviceToken ? hub.loadedDeviceName?.(deviceToken)?.trim() : undefined;
  if (!supported) {
    return <WidgetNotForCustomerUsersFrame widget={widget} />;
  }
  if (availability === 'unavailable') {
    return <WidgetUnavailableFrame widget={widget} />;
  }

  if (widget.type === UNKNOWN_WIDGET_TYPE) {
    return <UnresolvedWidgetFrame storedType={widget.raw.type} reason={widget.reason} />;
  }
  if (!descriptor || !implementation) {
    // Parsed against a catalog this registry does not hold: say so rather than render nothing.
    return (
      <UnresolvedWidgetFrame
        storedType={widget.type}
        reason={{ code: 'unregistered', message: `"${widget.type}" is not registered in this host's widget registry` }}
      />
    );
  }

  const body = (
    <DeclaredScope hub={hub} datasource={widget.datasource}>
    <HostScope descriptor={descriptor} actions={actions}>
      {(hostActions) => (
        <ChannelBody
          widget={widget}
          hub={hub}
          descriptor={descriptor}
          Component={implementation.component}
          actions={hostActions}
          initialSamples={initialSamples}
          initialSamplesAsOf={initialSamplesAsOf}
          onReconnect={onReconnect}
        />
      )}
    </HostScope>
    </DeclaredScope>
  );
  const content = (
    <DeviceInfoSource.Provider value={hub}>
      {range?.absolute !== undefined && showsCurrentStateOnly(descriptor, widget) ? <CurrentStateBadge>{body}</CurrentStateBadge> : body}
    </DeviceInfoSource.Provider>
  );
  if (!readsDatasource || !deviceToken) return content;
  const label = subject && subject !== deviceToken ? subject : deviceName || deviceToken;
  return <WidgetSubjectProvider label={label} token={deviceToken}>{content}</WidgetSubjectProvider>;
}

// The widgets that read CURRENT state, with no history to read for a past window: alarms (the
// active set now), positions (the last fix), and presence (online now). Under a fixed window the
// rest of the board shows that window, so each of these says, on itself, that it does not --
// a table of today's active alarms under "Fixed window: yesterday 02:00-04:00" would otherwise
// read as the alarms that were active then.
function showsCurrentStateOnly(descriptor: WidgetDescriptor, widget: WidgetInstance): boolean {
  // A map that plays back one device's trip shows the board's window.
  const trip = widget.options?.tripPlayback === true && widget.datasource?.kind === 'device';
  return descriptor.channel === 'alarm' || (descriptor.channel === 'location' && !trip) || presenceMode(descriptor) || readsFleetTotal(descriptor);
}

// A fleet total is the latest reading of each device now: it has no figure for a past window.
function readsFleetTotal(descriptor: WidgetDescriptor): boolean {
  return descriptor.channel === 'aggregate' && (descriptor.datasource as { selectors?: readonly string[] }).selectors?.includes('fleet') === true;
}

function CurrentStateBadge({ children }: { children: ReactNode }) {
  const words = sharedStrings();
  return (
    <div data-current-state="" style={{ position: 'relative', width: '100%', height: '100%', minWidth: 0, minHeight: 0 }}>
      {children}
      <Tooltip text={words.currentState}><span
        data-current-state-badge=""
        role="note"
        aria-label={words.currentState}
        style={{
          position: 'absolute',
          // Bottom LEFT: a map keeps its attribution bottom right, and a chart its span badge top right.
          bottom: spaceVar(1),
          left: spaceVar(2),
          padding: `0 ${spaceVar(1)}`,
          fontSize: fontVar('xs'),
          fontWeight: 600,
          whiteSpace: 'nowrap',
          color: css('background'),
          background: css('foreground'),
          borderRadius: 4,
          zIndex: 1,
        }}
      >
        {words.now}
      </span></Tooltip>
    </div>
  );
}

// useDatasourceSupported asks the source whether the viewer is offered the widget's binding at
// all (WidgetDataSource.isDatasourceSupported). Optimistic like the availability check: the
// widget renders from its channel meanwhile, and a source without the method supports every
// binding. Re-asked when the binding changes (value-compared).
function useDatasourceSupported(hub: WidgetDataSource, datasource: WidgetInstance['datasource']): boolean {
  const key = datasource ? JSON.stringify(datasource) : null;
  const [refused, setRefused] = useState<string | null>(null);
  useEffect(() => {
    if (!datasource || !hub.isDatasourceSupported) return;
    let cancelled = false;
    hub.isDatasourceSupported(datasource).then(
      (ok) => {
        if (!cancelled) setRefused(ok ? null : key);
      },
      () => {
        if (!cancelled) setRefused(null);
      },
    );
    return () => {
      cancelled = true;
    };
    // `datasource` is intentionally read via `key` (value identity), not reference.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hub, key]);
  // A refusal belongs to the binding it was given for; a changed binding is supported until asked.
  return refused === null || refused !== key;
}

// DeclaredScope answers, for a single-device widget with nothing to draw, "does this device's profile
// declare what you asked for?". Nothing is read until a widget in the scope asks (an empty state
// does), so a board whose widgets have data costs no lookup; the answer is the hub's shared one per
// device type. A binding that is not one device (a group, an unbound slot) has nothing to look up.
function DeclaredScope({ hub, datasource, children }: { hub: WidgetDataSource; datasource: WidgetInstance['datasource']; children: ReactNode }) {
  const token = datasource?.kind === 'device' && datasource.deviceToken ? datasource.deviceToken : undefined;
  const [asked, setAsked] = useState(false);
  const [got, setGot] = useState<{ token: string; names: readonly string[] | null }>();
  const ask = useCallback(() => setAsked(true), []);
  useEffect(() => {
    if (!asked || !token || !hub.declaredMetricsForDevice) return;
    let live = true;
    hub.declaredMetricsForDevice(token).then(
      (names) => live && setGot({ token, names }),
      () => undefined,
    );
    return () => {
      live = false;
    };
  }, [asked, token, hub]);
  const declared = got && got.token === token ? got.names : undefined;
  const value = useMemo(() => ({ declared, ask }), [declared, ask]);
  return <WidgetDeclaredMetricsProvider value={value}>{children}</WidgetDeclaredMetricsProvider>;
}

// HostScope hands ONE widget only the interactions it declared: a narrowed action seam, and
// the ambient selection / candidate providers re-provided so an undeclared capability
// reads as "not wired" to a widget that asks.
function HostScope({
  descriptor,
  actions,
  children,
}: {
  descriptor: WidgetDescriptor;
  actions: WidgetActions | undefined;
  children: (actions: WidgetActions | undefined) => ReactNode;
}) {
  const report = useReportRejection();
  const select = useWidgetSelect();
  const candidates = useWidgetCandidates();
  const narrowed = useMemo(() => narrowActions(actions, descriptor, report), [actions, descriptor, report]);
  const narrowedSelect = useMemo(() => narrowSelect(select, descriptor), [select, descriptor]);
  const narrowedCandidates = useMemo(
    () => narrowCandidates(candidates, descriptor, report),
    [candidates, descriptor, report],
  );
  return (
    <WidgetSelectProvider select={narrowedSelect}>
      <WidgetCandidatesProvider candidates={narrowedCandidates}>{children(narrowed)}</WidgetCandidatesProvider>
    </WidgetSelectProvider>
  );
}

interface ChannelProps {
  widget: WidgetInstance;
  hub: WidgetDataSource;
  descriptor: WidgetDescriptor;
  Component: AnyWidgetComponent;
  actions: WidgetActions | undefined;
  initialSamples?: MeasurementSample[];
  initialSamplesAsOf?: number;
  onReconnect?: () => void;
}

// The channel is the only thing the runtime branches on — never the widget id.
function ChannelBody(props: ChannelProps) {
  switch (props.descriptor.channel) {
    case 'alarm':
      return <AlarmConnectedWidget {...props} />;
    case 'control':
      return <ControlConnectedWidget {...props} />;
    case 'location':
      return <LocationConnectedWidget {...props} />;
    case 'aggregate':
      return <AggregateConnectedWidget {...props} />;
    case 'selection':
    case 'none':
      return <StaticConnectedWidget {...props} />;
    case 'measurement':
      return <MeasurementConnectedWidget {...props} />;
  }
}

// Widgets that manage their own reads use the same source as the board.
function StaticConnectedWidget({ widget, hub, Component, actions, data = null }: ChannelProps & { data?: MeasurementStreamState | null }) {
  return (
    <WidgetDataSourceContext.Provider value={hub}>
      <Component widget={widget} data={data} actions={actions} />
    </WidgetDataSourceContext.Provider>
  );
}

// The fleet feed is its own chunk (fleet-feed.tsx), like the aggregate feed: a board without a fleet
// table or a per-device bar chart never downloads it. A chunk that fails to load is thrown to the
// widget's containment, which shows the failure, and its Reset fetches it again (lazyChunk).
const FleetFeed = lazyChunk<typeof import('./fleet-feed')>(() => import('./fleet-feed')).component<never, FleetFeedProps>('default', undefined, ChunkLoadingFrame);

// The presence feed (presence-feed.tsx) loads with the presence widgets, in their chunk: a board
// without a device status card or an online doughnut never downloads it.
const PresenceFeed = lazyChunk<typeof import('./widgets/presence-widgets')>(() => import('./widgets/presence-widgets')).component<never, PresenceFeedProps>('PresenceFeed');

// The history feed (history-feed.tsx) loads with the history table, in its chunk: a board without one
// never downloads it.
const HistoryFeed = lazyChunk<typeof import('./widgets/history-widgets')>(() => import('./widgets/history-widgets')).component<never, HistoryFeedProps>('HistoryFeed');

const EMPTY_READINGS: MeasurementStreamState = { latest: {}, samples: [], error: null };
function DistributionConnectedWidget({ hub, widget, Component, mode }: ChannelProps & { mode?: 'raw' | 'daily' }) {
  const source = useMemo(() => ({
    now: hub.now?.bind(hub),
    rawMeasurementValues: hub.rawMeasurementValues?.bind(hub),
    bucketMeasurements: hub.bucketMeasurements?.bind(hub),
    latestMeasurements: hub.latestMeasurements?.bind(hub),
    readMembers: hub.readMembers?.bind(hub),
    boardRefresh: hub.boardRefresh,
  }), [hub]);
  return <Component widget={widget} data={{ latest: {}, samples: [], error: null }} source={source} mode={mode} />;
}

function MeasurementConnectedWidget(props: ChannelProps) {
  const distribution = distributionMode(props.descriptor);
  if (distribution || memberHistoryMode(props.descriptor)) {
    return <DistributionConnectedWidget {...props} mode={distribution} />;
  }
  if (hostReadsDatasource(props.descriptor)) {
    const { widget, Component, actions } = props;
    return <Component widget={widget} data={{ latest: {}, samples: [], error: null }} actions={actions} />;
  }
  if (incidentHistoryMode(props.descriptor)) return <StaticConnectedWidget {...props} data={EMPTY_READINGS} />;
  // A presence widget reads device-state, not readings: its own feed, whatever it is bound to (the
  // widget itself says so when a card meant for one device is bound to a group).
  if (presenceMode(props.descriptor)) {
    return (
      <PresenceFeed hub={props.hub} widget={props.widget} descriptor={props.descriptor} Component={props.Component} actions={props.actions} ErrorFrame={WidgetErrorFrame} />
    );
  }
  // Read member by member, or as one stream keyed by measurement name: decided by the descriptor
  // and the widget's options, never by the widget id.
  //
  // Keyed by measurement name, a group's devices would overwrite one another and the widget would
  // show whichever spoke last as if it were the answer. So a group reaching a widget that is not
  // reading member by member is refused in words (the fleet chunk says so), whatever brought it
  // here: a host binding, an older definition. The editor offers a group only to the fleet widgets.
  const { widget, hub, descriptor, Component, actions } = props;
  if (readsPeriodHistory(descriptor) && chartPresentation(widget).bucketed) {
    return <StaticConnectedWidget {...props} data={EMPTY_READINGS} />;
  }
  const members = membersMode(descriptor, widget);
  if (members || widget.datasource?.kind === 'anchor') {
    return (
      <FleetFeed hub={hub} widget={widget} descriptor={descriptor} Component={Component} actions={actions} ErrorFrame={WidgetErrorFrame} refuse={!members} />
    );
  }
  // One device's stored history, in buckets (after the group check above, so a group is refused in words).
  if (historyMode(descriptor)) {
    return <HistoryFeed hub={hub} widget={widget} descriptor={descriptor} Component={Component} actions={actions} />;
  }
  return <StreamConnectedWidget {...props} />;
}

function StreamConnectedWidget({ widget, hub, descriptor, Component, actions, initialSamples, initialSamplesAsOf, onReconnect }: ChannelProps) {
  // The board's time range (D-1). A widget that declares `binding.windowSeconds` draws a SPAN: its
  // own pinned one, else the board's. Every measurement widget honors the pause, because a frozen
  // board must freeze its cards and gauges too -- a number that kept moving under a "Paused"
  // badge would be the worst possible answer.
  const range = useWidgetTimeRange();
  // The source's own clock (a recorded run is dated by the run), else the wall clock.
  const now = useMemo(() => (hub.now ? () => hub.now!() : Date.now), [hub]);
  const span = measurementSpan(descriptor, widget, range?.spanSeconds);
  const pausedAt = range?.paused ? range.pausedAt : undefined;
  const ds = widget.datasource;
  const chart = 'bucketStatistic' in descriptor.options;
  const spec = chartHistory(widget);
  const exact = wantsExactSeed(descriptor, widget);
  // A widget that draws no span of time shows current values (a card, a gauge, a table of them).
  const current = !exact && !chart && !drawsSpan(descriptor);
  const [reconnects, setReconnects] = useState(0);
  const exactSeed = useExactSeed(hub, exact && ds?.kind === 'device' ? ds.deviceToken : undefined, seedNames(descriptor, widget),
    span ?? range?.spanSeconds ?? DEFAULT_TIME_RANGE_SECONDS, pausedAt, reconnects);
  const buckets = useChartBuckets(hub, ds, span ?? DEFAULT_TIME_RANGE_SECONDS, pausedAt,
    { ...spec, selected: chart && spec.selected,
      exactWindow: range?.absolute !== undefined && optBoolean(widget.options, 'timeBrush') === true }, reconnects);
  const seed = useMemo(() => {
    if (!exact) return initialSamples;
    const readings = exactSeed?.status === 'ready' ? exactSeed.samples : [];
    return chart && !spec.selected ? [...(initialSamples ?? []), ...readings] : readings;
  }, [exact, exactSeed, initialSamples, chart, spec.selected]);
  const stream = useMeasurementStream(hub, ds, {
    window: measurementWindow(descriptor, widget),
    windowSeconds: span,
    pausedAt,
    now,
    initialSamples: seed,
    initialSamplesAsOf,
    onReconnect: () => {
      if (exact || current || (chart && spec.selected)) setReconnects((n) => n + 1);
      onReconnect?.();
    },
  });
  const stored = useStoredLatest(hub, ds, current, pausedAt, reconnects, stream);
  const latest = useMemo(() => exact
    ? newestActual(pausedAt, stream.samples, Object.values(stream.latest), seed ?? [])
    : stored.latest, [exact, stream, seed, pausedAt, stored.latest]);
  const sample = pickSample(latest, primaryMeasurementName(widget));
  const comparison = usePeriodDelta(hub, comparesPeriods(descriptor, widget), ds,
    range?.spanSeconds ?? DEFAULT_TIME_RANGE_SECONDS, pausedAt, 'last',
    sample?.value == null ? undefined : { name: sample.name, value: sample.value, time: sample.occurredTime });
  const data = exact || buckets || comparison ? {
    ...stream, latest, comparison, exactSeed, buckets,
    ...(buckets ? { samples: buckets.status === 'ready' ? buckets.samples : [], gaps: undefined, truncatedBefore: undefined } : {}),
  } : current ? { ...stream, latest } : stream;

  // Opt-in through the descriptor. The age is of the newest sample among the measurements this
  // widget shows (its pinned one, else its datasource's, else whatever has arrived) -- right for
  // a chart or a table, which time every point or row. A single-value widget narrows it to the
  // sample it actually shows by passing that sample's time to its WidgetFrame (`sampleTime`).
  // The threshold is the widget's own option, and absent means age only.
  const freshness = useMemo<WidgetFreshness | undefined>(() => {
    if (descriptor.freshness !== true) return undefined;
    // A `measurement` that only the widget's members mode reads (a chart's compared measurement) is
    // not what it draws here, one device at a time: it narrows nothing.
    const pinned = measurementIsMembersOnly(descriptor) ? undefined : optString(widget.options, 'measurement');
    const names = pinned ? [pinned] : widget.datasource?.measurements;
    return {
      at: newestSampleTime(data.latest, names),
      staleAfterSeconds: resolveStaleAfterSeconds(widget.options),
    };
  }, [descriptor, widget.options, widget.datasource, data.latest]);

  if (data.error) return <WidgetErrorFrame widget={widget} error={data.error} />;
  if (!chart && exactSeed?.status === 'unavailable') return <WidgetErrorFrame widget={widget} error={readingStrings().unsupported} />;
  if (!chart && !sample && exactSeed?.status === 'failed') return <WidgetErrorFrame widget={widget} error={exactSeed.error} />;
  if (!chart && !sample && exactSeed?.status === 'loading') return <ChunkLoadingFrame widget={widget} />;
  if (stored.loading) return <ChunkLoadingFrame widget={widget} />;
  return (
    <WidgetFreshnessProvider freshness={freshness}>
      {wantsEventMarkers(descriptor, widget) ? (
        <EventMarkersFeed hub={hub} widget={widget} descriptor={descriptor} data={data} Component={Component} actions={actions} />
      ) : (
        <Component widget={widget} data={data} actions={actions} />
      )}
    </WidgetFreshnessProvider>
  );
}

// The event-marker feed (alarms, commands and notes on a chart) is its own chunk, like the feeds below: a
// board whose charts have the markers off never downloads it.
const EventMarkersFeed = lazyChunk<typeof import('./event-markers-feed')>(() => import('./event-markers-feed')).component<never, EventMarkersFeedProps>('default');

// The aggregate feed is its own chunk (aggregate-feed.tsx): a board without an aggregate widget
// never downloads it. Nothing renders until it arrives, and a chunk that fails to load is thrown to
// the widget's containment, which shows the failure, and its Reset fetches it again.
const AggregateFeed = lazyChunk<typeof import('./aggregate-feed')>(() => import('./aggregate-feed')).component<never, AggregateFeedProps>('default');

// The fleet total feed (fleet-total-feed.tsx): a board with no fleet total never downloads it.
const FleetTotalFeed = lazyChunk<typeof import('./fleet-total-feed')>(() => import('./fleet-total-feed')).component<never, FleetTotalFeedProps>('default', undefined, ChunkLoadingFrame);

function AggregateConnectedWidget(channel: ChannelProps) {
  // A widget that declares a fleet datasource reads one total over a target's devices, not a stream.
  if (channel.widget.datasource?.kind === 'fleet' && (channel.descriptor.datasource as { selectors?: readonly string[] }).selectors?.includes('fleet')) {
    return <FleetTotalFeed hub={channel.hub} widget={channel.widget} descriptor={channel.descriptor} Component={channel.Component} actions={channel.actions} />;
  }
  // An aggregate names one device's measurements, so a group is refused as above.
  const props = { ...channel, ErrorFrame: WidgetErrorFrame };
  return channel.widget.datasource?.kind === 'anchor' ? <FleetFeed {...props} refuse /> : <AggregateFeed {...props} />;
}

// An alarm widget grouped by device type is its own part of the alarm chunk (widgets/alarm-grouped.tsx):
// a board without one never downloads the tab logic, and the eager code carries only this switch.
const GroupedAlarm = lazyChunk<typeof import('./widgets/alarm-widgets')>(() => import('./widgets/alarm-widgets')).component<
  never,
  GroupedAlarmProps
>('GroupedAlarm');

// The unchosen-device sentence of an alarm widget: its words are fetched with the other explained
// empty states, never in the first download.
const UnboundEmpty = lazyChunk<typeof import('./no-reading')>(() => import('./no-reading')).component<never, Record<string, never>>('UnboundAlarmEmpty');

function AlarmConnectedWidget(props: ChannelProps) {
  return groupsAlarmsByDeviceType(props.descriptor, props.widget) ? (
    <GroupedAlarm
      hub={props.hub}
      widget={props.widget}
      base={alarmSubscription(props.descriptor, props.widget)}
      useHeld={useHeld}
      Component={props.Component}
      actions={props.actions}
      ErrorFrame={WidgetErrorFrame}
    />
  ) : (
    <PlainAlarmConnectedWidget {...props} />
  );
}

function PlainAlarmConnectedWidget({ widget, hub, descriptor, Component, actions }: ChannelProps) {
  // Frozen while the board is paused: the snapshot on screen at the pause (or the first one to land,
  // when the board opened paused) stays, and the live one is shown again on resume.
  const range = useWidgetTimeRange();
  const live = useAlarmStream(hub, alarmSubscription(descriptor, widget));
  const data = useHeld(live, range?.paused === true, (s) => !s.loading);

  // Show the error pane ONLY when there's nothing to display (the initial load failed).
  // Once a snapshot has loaded, a later transient poll/query error keeps the last-good
  // rows on screen — the channel re-queries every 30s and self-heals, so blanking a
  // populated table on one blip is the exact blink the console page avoids.
  if (data.error && data.alarms.length === 0 && data.total === 0) {
    return <WidgetErrorFrame widget={widget} error={data.error} />;
  }
  // A missing device is unknown. Synthetic preview can still supply example alarms.
  if (widget.datasource?.kind === 'unbound' && data.total === 0) {
    return <WidgetFrame title={optString(widget.options, 'title')}><UnboundEmpty /></WidgetFrame>;
  }
  return <Component widget={widget} data={data} actions={actions} />;
}

function ControlConnectedWidget({ widget, hub, descriptor, Component, actions }: ChannelProps) {
  const data = useCommandStream(hub, commandSubscription(descriptor, widget));

  // Unlike the read-only widgets, a command widget is NEVER replaced by the error pane:
  // its primary control is the send form (a separate authority from reading history), so
  // a history poll error must not tear the form down. The widget surfaces the error
  // inline instead.
  const control = <Component widget={widget} data={data} actions={actions} />;
  const measurement = descriptor.options['actualMeasurement']?.control === 'command-actual-measurement'
    ? optString(widget.options, 'actualMeasurement')?.trim()
    : undefined;
  if (!measurement) return control;
  return (
    <CommandActualStateFeed
      hub={hub}
      deviceToken={widget.datasource?.kind === 'device' ? widget.datasource.deviceToken : undefined}
      measurement={measurement}
    >
      {control}
    </CommandActualStateFeed>
  );
}

function LocationConnectedWidget({ widget, hub, Component, actions }: ChannelProps) {
  // The tile source lives in the widget's options, not here — it is a rendering choice, not
  // part of what the widget asks the platform for.
  const range = useWidgetTimeRange();
  const live = useLocationStream(hub, { datasource: widget.datasource });
  const held = useHeld(live, range?.paused === true, (s) => !s.loading && !s.forbidden);
  const data = live.forbidden ? live : held;

  // Same rule as the alarm channel: show the error pane ONLY when there is nothing to
  // display. Once a snapshot has loaded, a later transient poll error keeps the last
  // known positions on screen — the channel re-polls and self-heals, and blanking a
  // populated map on one blip is worse than a marker being a few seconds stale.
  //
  // 🔴 A REFUSAL IS NOT AN ERROR AND MUST NOT REACH THIS BRANCH. The hub delivers it as
  // a snapshot state with `error` null, so the widget renders its own permission copy —
  // if it were surfaced as an error, every ordinary member would see "Data unavailable"
  // where the platform is working exactly as designed.
  if (data.error && data.locations.length === 0) {
    return <WidgetErrorFrame widget={widget} error={data.error} />;
  }
  return (
    <MapDataSourceContext.Provider value={hub}>
      <Component widget={widget} data={data} actions={actions} />
    </MapDataSourceContext.Provider>
  );
}

// The body of every state pane below: a centered, muted column.
const STATE_STYLE = {
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 4,
  width: '100%',
  height: '100%',
  padding: 12,
  boxSizing: 'border-box',
  textAlign: 'center',
  color: 'hsl(var(--muted-foreground))',
} as const;

// The placeholder for a widget this build cannot resolve. It names the stored type and says
// WHY (not installed, no version metadata, a settings or SDK generation it cannot read); the
// stored object is otherwise untouched (the serializer writes it back verbatim).
function UnresolvedWidgetFrame({
  storedType: stored,
  reason,
}: {
  storedType: unknown;
  reason: UnresolvedWidgetReason | undefined;
}): ReactNode {
  const storedType = typeof stored === 'string' ? stored : '';
  const detail = reason ? unresolvedWidgetDetail(reason) : undefined;
  const heading =
    (reason?.code ?? 'unregistered') === 'unregistered'
      ? sharedStrings().newerViewer
      : sharedStrings().cannotShow;
  return (
    <WidgetFrame>
      <div
        style={STATE_STYLE}
      >
        <div style={{ fontSize: 13, fontWeight: 600 }}>{heading}</div>
        {storedType && !detail?.includes(storedType) && (
          <div style={{ fontSize: 11, opacity: 0.8 }}>{sharedStrings().widgetType(storedType)}</div>
        )}
        {detail && <div style={{ fontSize: 11, opacity: 0.8, wordBreak: 'break-word' }}>{detail}</div>}
      </div>
    </WidgetFrame>
  );
}

// The one body of the settled panes below (refused, gone, not offered, source error): a neutral,
// muted state that says what it is. None of them borrows an alarm glyph or colour, since on a
// board that means an alarm. `data-empty-state` names the kind for the tests and the screenshots.
function StatePane({
  widget,
  kind,
  glyph,
  title,
  detail,
}: {
  widget: WidgetInstance;
  kind: string;
  glyph: string;
  title: string;
  detail?: string;
}): ReactNode {
  return (
    <WidgetFrame title={optString(widget.options, 'title')}>
      <StateBody kind={kind} glyph={glyph} title={title} detail={detail} />
    </WidgetFrame>
  );
}

// The pane's content, which gives way to the title as the widget shrinks (the glyph first, then the
// explanation), so a small widget never draws it clipped. Unmeasured, it shows everything.
function StateBody({ kind, glyph, title, detail }: { kind: string; glyph: string; title: string; detail?: string }): ReactNode {
  const { height } = useWidgetScale().size;
  const measured = height > 0;
  return (
    <div role="status" data-empty-state={kind} style={STATE_STYLE}>
      {!measured || height >= 84 ? <div style={{ fontSize: 20, lineHeight: 1 }} aria-hidden="true">{glyph}</div> : null}
      <div style={{ fontSize: 13, fontWeight: 600 }}>{title}</div>
      {detail && (!measured || height >= 64) ? <div style={{ fontSize: 11, opacity: 0.8, wordBreak: 'break-word' }}>{detail}</div> : null}
    </div>
  );
}

// Shown when the platform refused the widget's read for the viewer.
function WidgetForbiddenFrame({ widget }: { widget: WidgetInstance }): ReactNode {
  return <StatePane widget={widget} kind="forbidden" glyph="⊘" title={accessStrings().forbidden} />;
}

// Shown when a widget's bound device no longer exists (a deleted device's stable token). Distinct
// from the error frame: not a transient failure to retry, but a settled "this entity is gone".
function WidgetUnavailableFrame({ widget }: { widget: WidgetInstance }): ReactNode {
  return <StatePane widget={widget} kind="gone" glyph="⊘" title={sharedStrings().deviceUnavailable} detail={sharedStrings().deviceGone} />;
}

// Shown when the platform does not offer the widget's binding to the viewer at all: a member limited
// to some customers viewing a widget bound to something the platform still declines to resolve for
// them (a group, say; areas and assets resolve through anchorDevices). A settled state, not a failure to
// retry, and not "no access" either, since nothing the member could be granted would change it -- so
// the dashboard's author knows to bind it otherwise.
function WidgetNotForCustomerUsersFrame({ widget }: { widget: WidgetInstance }): ReactNode {
  return (
    <StatePane
      widget={widget}
      kind="unsupported"
      glyph="⊘"
      title={sharedStrings().notForCustomers}
      detail={sharedStrings().customerBinding}
    />
  );
}

// A resolution/socket error surfaces as a muted state rather than a blank pane. Shared by the
// measurement and alarm channels.
//
// A REFUSAL is not such an error: a member limited to part of the tenant, viewing a widget bound to a
// customer or device outside it, is refused by design. It reads as the same plain state the fleet
// widgets show ("You do not have access to this data"), never as "Data unavailable" over the
// server's raw "forbidden: missing required authority".
function WidgetErrorFrame({ widget, error }: { widget: WidgetInstance; error: unknown }): ReactNode {
  if (isForbiddenError(error)) return <WidgetForbiddenFrame widget={widget} />;
  return <StatePane widget={widget} kind="error" glyph="…" title={sharedStrings().dataUnavailable} detail={String(error)} />;
}
