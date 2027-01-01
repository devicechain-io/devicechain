// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useDeviceNavigation } from '../board-navigation';

// map — the bound devices' last-known positions, on the location channel.
//
// Three rules shape everything here, and each of them is a state some other design
// would have collapsed into "the map is empty":
//
// 🔴 REFUSED IS NOT EMPTY. Position is gated on its own `location:read` authority,
// deliberately absent from the read-only viewer baseline, so an ordinary member with
// full telemetry access is routinely refused. "No devices to show" and "you are not
// allowed to see this" are opposite facts and only one of them is actionable, so the
// refusal gets its own copy and its own look — never a blank map.
//
// 🔴 NO TILE SOURCE IS NOT A BROKEN MAP. This package hardcodes no tile URL (see
// rasterStyleFor) and inherits one from the tenant (ADR-079), whose instance-wide
// default now ships a real provider — so in practice this branch is rare. It is not
// dead, though: an operator can empty that default, an air-gapped install can have no
// route to any provider at all, and a viewer can be looking at a board on either.
//
// That case renders a REAL MapLibre map against the BUNDLED public-domain world
// (loadLandStyle) — continents and country outlines, compiled into this package.
//
// 🔴 Be precise about what survives of the old promise, because an earlier version of
// this comment was not. It said the widget "issues no request to any host" and backed
// that with "loads no map library", and the second half is now FALSE: this path loads
// the renderer and the geometry, two chunks, from the app's OWN origin. What is still
// true — and is the part that ever mattered — is that it contacts no THIRD-PARTY host,
// because it has been given none it would be entitled to ask. What it no longer does
// is show a void that reads as breakage.
//
// 🔴 ABSENT IS NOT ZERO. A marker describes only what its device reported; an
// unreported heading is not due north. See describePosition.

import { inLanguage } from '../in-language';
import { sharedStrings } from '../shared-strings';
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react';
import { renderableBasemap, resolveBasemap } from '@devicechain/client';

import { useTenantBasemap } from '../basemap-context';
import { useMapRuntime, type MapRuntime } from '../map-runtime-context';
import {
  css,
  bandAt,
  fontVar,
  formatValue,
  defineWidget,
  levelColor,
  type LocationStreamState,
  optBoolean,
  optString,
  optThresholds,
  optNumber,
  useNow,
  useSeverityColors,
  useWidgetSelect,
  useWidgetThemeRoot,
  useWidgetTimeRange,
  viewerLocale,
  WidgetFrame,
  type WidgetProps,
} from '@devicechain/widget-sdk';

import { builtinWidgetDescriptors } from '../builtin-descriptors';
import {
  describePosition,
  formatDegrees,
  loadLandStyle,
  placeable,
  projectToPanel,
  rasterStyleFor,
  themeLandStyle,
} from './map-geometry';
import { useMapEntityLocations, useMarkerSignals, type MapColour } from './map-data';
import { alarmStrings } from '../alarm-strings';
import { presenceStrings } from '../presence-strings';
import { statusGridStrings } from '../status-grid-strings';
import { severityColor } from './severity';
import { Button } from '../controls/base';
import { TooltipScope } from '../controls/tooltip';
import { setTripLayer, TripBar, useTripPlayback, type TripPlayback } from './map-trip';
import { clusterMapFixes, fixAge, fleetMapWords, longitudeNear, setGeofenceLayer, useMapGeofences } from './map-fleet';

// The MapLibre pieces this widget drives. A TYPE-only import is erased at build time,
// so naming them here creates no static dependency on the library — the value only ever
// arrives through the dynamic import below.
import type { Map as MapLibreMap, Marker as MapLibreMarker } from 'maplibre-gl';

// 🔴 THE LIBRARY IS LOADED LAZILY, BY CONSTRUCTION. MapLibre is ~200 KB gzipped, and
// only a dashboard that actually contains a map widget may pay for it — a console user
// who never opens a board with a map must not download a map renderer. The dynamic
// import is what puts it in its own chunk; a top-level `import 'maplibre-gl'` anywhere
// in this package would fold it into the main bundle for every viewer, and nothing
// about the widget's behaviour would change to reveal it.
//
// MapLibre's STYLESHEET is no longer imported here at all — it is the host's, along with
// the worker URL, for the reason set out below and in map-runtime-context. A host may hand
// back a loader for it (`MapRuntime.loadStyles`) to keep it on this same lazy chunk, or
// import it eagerly and pay 83 KB (10.7 KB gzipped) in its main stylesheet. That is the
// host's call, and both are reasonable; what a LIBRARY cannot do is decide it for them in
// one bundler's dialect.
//
// Loaded once and memoized: several map widgets on one board share the fetch.
type MapLibreRuntime = Pick<typeof import('maplibre-gl'), 'Map' | 'Marker' | 'LngLatBounds' | 'setWorkerUrl'>;
let mapLibrePromise: Promise<MapLibreRuntime> | undefined;

// 🔴 THE WORKER HAS TO BE ASKED FOR BY NAME, and getting this wrong produces a map
// that builds, type-checks, passes every test and then renders nothing. MapLibre
// otherwise derives the worker's URL at runtime from its own module URL, which is a
// string no bundler can follow — nothing emits the file, the browser 404s it, and
// `new Worker()` does not throw on a 404: the failure arrives later as an async error
// event, so the map simply sits there having loaded no tiles.
//
// 🔴 THE URL COMES FROM THE HOST, and this package no longer computes it. Emitting a
// worker entry is a bundler-specific act — Vite spells it `?worker&url`, webpack and
// Rollup spell it differently — so a library that writes one dialect works under that
// bundler and silently renders a blank map under every other. See map-runtime-context
// for the full argument; the short version is that the specifier is externalized, so
// no build anywhere reports the breakage.
//
// Memoized for the whole module, and FIRST CALLER WINS: several map widgets on one
// board share the fetch, and `setWorkerUrl` is global state in MapLibre, so a second
// caller with a different URL could not be honoured even if we tried. In practice
// there is one provider at the top of the tree and therefore one URL.
function loadMapLibre(runtime: MapRuntime): Promise<MapLibreRuntime> {
  if (!mapLibrePromise) {
    // The stylesheet rides the SAME dynamic boundary as the renderer, which is why a host
    // may pass a loader rather than importing it at module scope: it is 83 KB raw, 10.7 KB
    // gzipped (maplibre-gl 6.6.0), and a viewer who opens no map should download none of
    // it. Optional — a host that imports the stylesheet itself is doing the ordinary thing.
    //
    // 🔴 `Promise.resolve().then(...)` IS NOT CEREMONY. `loadStyles()` is host code, and a
    // host CAN throw synchronously — `loadStyles: () => require('…css')` on a bundler with
    // no CSS loader is the realistic form. Called while building the argument array, that
    // throw escapes loadMapLibre entirely, propagates through the caller's own
    // `Promise.all` argument evaluation, and lands in React's commit phase where the
    // effect's `.catch` cannot see it: React 19 unmounts the tree, so one misconfigured
    // host loader takes down the whole dashboard instead of degrading to the plain panel.
    // Deferring the call puts it inside the promise chain, where the existing catch works.
    mapLibrePromise = Promise.all([
      // Name the exports we use so the bundler can drop unused controls and helpers.
      import('maplibre-gl').then(({ Map, Marker, LngLatBounds, setWorkerUrl }) => ({ Map, Marker, LngLatBounds, setWorkerUrl })),
      Promise.resolve().then(() => runtime.loadStyles?.()),
    ]).then(([mod]) => {
      mod.setWorkerUrl(runtime.workerUrl);
      return mod;
    });
  }
  return mapLibrePromise;
}

// The zoom a single-device map opens at — close enough to read a site, wide enough that
// a lone marker is not floating in featureless tiles. A multi-device map ignores it and
// fits the fleet's bounds instead.
const SINGLE_DEVICE_ZOOM = 14;

export function MapWidget({ widget, data }: WidgetProps<LocationStreamState>) {
  const title = optString(widget.options, 'title');
  const playback = useTripPlayback(!data.forbidden && optBoolean(widget.options, 'tripPlayback') === true, widget.datasource);
  // Along a trip the marker stands where the device was. A past range with no path has no position.
  const replaying = playback !== undefined && (playback.fix !== undefined || playback.past);
  const positions = data.forbidden ? [] : replaying ? (playback.fix ? [playback.fix] : []) : placeable(data.locations);
  const colorBy = optString(widget.options, 'colorBy');
  // Colours and labels tell the present state, so a marker in the past goes without them.
  const colour: MapColour = replaying ? 'none' : colorBy === 'measurement' || colorBy === 'alarmSeverity' || colorBy === 'presence'
    ? colorBy : 'none';
  const measurement = optString(widget.options, 'measurement') || widget.datasource?.measurements[0];
  const labelMeasurement = (!replaying && optString(widget.options, 'labelMeasurement')?.trim()) || undefined;
  const heading = optBoolean(widget.options, 'rotateByHeading') === true;
  const installed = optBoolean(widget.options, 'showInstalledLocations') === true;
  const clustered = optBoolean(widget.options, 'clusterLocations') === true;
  const fences = useMapGeofences(data.forbidden && !installed ? undefined : optString(widget.options, 'geofenceTokens'));
  const enhanced = clustered || fences !== undefined || playback !== undefined;
  const thresholds = optThresholds(widget.options, 'thresholds');
  const signals = useMarkerSignals(widget.datasource, [...new Set(positions.map((p) => p.deviceToken))], colour, measurement, labelMeasurement);
  const layer = useMapEntityLocations(installed);
  const colors = useSeverityColors();
  const words = mapWords();
  const bandWords = statusGridStrings();
  const presenceWords = presenceStrings();
  const alarmWords = alarmStrings();
  const styled = colour !== 'none' || heading || labelMeasurement !== undefined;

  // The host's bundler-produced MapLibre runtime. Read unconditionally, with the other
  // hooks, because a hook cannot live behind one of the early returns below.
  const runtime = useMapRuntime();

  // A marker click re-points the target slot at that device, so the widgets bound to it follow
  // (the same linked-selection seam a fleet-table row uses). Undefined unless the author named a
  // target slot AND the host wires selection: with either missing a marker is only a mark, and
  // it neither looks nor behaves clickable. Hook order: read before the early returns below.
  const select = useWidgetSelect();
  const selectionTarget = optString(widget.options, 'selectionTarget');
  const navigation = useDeviceNavigation(widget);
  const openBoard = navigation?.run;
  const openAction = navigation?.label;
  const pick: PickDevice | undefined = openBoard ??
    (select && selectionTarget
      ? (deviceToken) => select({ slot: selectionTarget, binding: { kind: 'device', deviceToken } })
      : undefined);

  // Precedence is per-widget override → tenant → no basemap (ADR-079 §9). The
  // per-widget options are kept, not replaced: they are how someone tries a provider
  // on one board before committing it tenant-wide.
  //
  // 🔴 resolveBasemap is NOT `override ?? tenant` per field. A widget that names its
  // own tile URL does not inherit the tenant's credit line, because that would credit
  // the tenant's provider for tiles it did not serve. The SDK owns that rule so the
  // fence editor and the /dash app cannot disagree with this widget about it.
  const basemap = renderableBasemap(
    resolveBasemap(
      {
        tileUrl: optString(widget.options, 'tileUrl'),
        attribution: optString(widget.options, 'attribution'),
      },
      useTenantBasemap(),
    ),
  );

  // The refusal is checked FIRST and unconditionally: it is a fact about the caller, so
  // it outranks anything about the data, and it must not be reachable only through some
  // "no positions" branch that a later edit could reorder past.
  if (data.forbidden && !installed) {
    return (
      <WidgetFrame title={title}>
        <MapNotice
          glyph="🔒"
          heading={sharedStrings().locationDenied}
          detail={sharedStrings().locationPermission}
        />
      </WidgetFrame>
    );
  }

  // 🔴 AND THE HOST'S OWN WIRING IS CHECKED SECOND, for the same reason the refusal is
  // checked first: it is a fact about the environment rather than about the data, so it
  // outranks every "nothing to show" branch below. Checking it later would hide it behind
  // "No devices selected" on exactly the board a developer is using to find it.
  //
  // There is no fallback to take. The only alternative to a host-supplied worker URL is
  // MapLibre's runtime derivation, which is the silent blank map this seam exists to
  // prevent — so an unwired host is told, in the widget, what it has to install.
  if (!runtime) {
    return (
      <WidgetFrame title={title}>
        <MapNotice
          glyph="🧩"
          heading={sharedStrings().noMapRuntime}
          detail={sharedStrings().mapRuntimeHint}
        />
      </WidgetFrame>
    );
  }

  const points: MapPoint[] = positions.map((position) => {
    const reading = signals.readings?.get(position.deviceToken);
    const bandSample = measurement ? reading?.get(measurement) : undefined;
    const labelSample = labelMeasurement ? reading?.get(labelMeasurement) : undefined;
    const value = bandSample?.value;
    const labelValue = labelSample?.value;
    const label = typeof labelValue === 'number' && Number.isFinite(labelValue)
      ? `${labelSample?.bucketSeconds ? '≈' : ''}${formatValue(labelValue)}` : undefined;
    const labelDetail = label === undefined ? undefined : [
      labelMeasurement, label, labelSample?.bucketSeconds ? words.minuteAverage : undefined,
    ].filter(Boolean).join(' ');
    let color: string | undefined;
    let detail: string | undefined;
    let hollow = false;
    if (colour === 'measurement') {
      const band = bandAt(thresholds, typeof value === 'number' ? value : undefined);
      color = levelColor(colors, band?.level);
      detail = typeof value === 'number' && Number.isFinite(value)
        ? [`${measurement} ${formatValue(value)}`, bandSample?.bucketSeconds ? words.minuteAverage : undefined,
          band?.label, band && bandWords.levels[band.level]].filter(Boolean).join(' · ')
        : bandWords.none;
      hollow = typeof value !== 'number' || !Number.isFinite(value);
    } else if (colour === 'alarmSeverity') {
      const severity = signals.alarms?.get(position.deviceToken);
      color = severity && severityColor(colors, severity);
      detail = severity ? alarmWords.severity[severity] ?? alarmWords.severity.INDETERMINATE
        : signals.alarms ? alarmWords.rows.empty : words.alarmUnknown;
      hollow = !signals.alarms;
    } else if (colour === 'presence') {
      const presence = signals.presence?.get(position.deviceToken);
      detail = presence ? (presence.active ? presenceWords.online : presenceWords.offline)
        : signals.presence ? presenceWords.unknown : presenceWords.failed;
      color = presence?.active ? css('primary') : css('muted-foreground');
      hollow = presence?.active !== true;
    }
    return {
      ...position,
      key: `device:${position.deviceToken}`,
      description: [openAction ? `${openAction} — ${describePosition(position)}` : describePosition(position), detail,
        colour !== 'measurement' || labelMeasurement !== measurement ? labelDetail : undefined]
        .filter(Boolean).join(' · '),
      color,
      hollow,
      pointing: heading && position.heading != null && Number.isFinite(position.heading) ? position.heading : undefined,
      label,
      interactive: styled || clustered,
      ...(clustered ? { occurredTime: position.occurredTime } : {}),
    };
  });
  if (installed && layer && (layer.status === 'ready' || layer.status === 'partial')) {
    for (const point of layer.locations) {
      if (!Number.isFinite(point.latitude) || Math.abs(point.latitude) > 90 ||
          !Number.isFinite(point.longitude) || Math.abs(point.longitude) > 180) continue;
      const label = point.name || point.token;
      points.push({
        ...point,
        key: `${point.kind}:${point.token}`,
        description: `${label} · ${words[point.kind]} · ${formatDegrees(point.latitude)}, ${formatDegrees(point.longitude)}`,
        color: css('foreground'),
        label,
        interactive: true,
      });
    }
  }

  if (!enhanced && !installed && data.loading && positions.length === 0) {
    return (
      <WidgetFrame title={title}>
        <MapNotice heading={sharedStrings().loading} />
      </WidgetFrame>
    );
  }

  if (!enhanced && !installed && positions.length === 0) {
    // Two different empty states, because they call for two different actions: bind the
    // widget, or wait for a device to report.
    return (
      <WidgetFrame title={title}>
        <MapNotice
          heading={data.deviceTokens.length === 0 ? sharedStrings().noDevices : sharedStrings().noPositions}
          detail={
            data.deviceTokens.length === 0
              ? sharedStrings().bindLocation
              : sharedStrings().positionsEmpty
          }
        />
      </WidgetFrame>
    );
  }

  const notices = installed ? [
    data.forbidden ? sharedStrings().locationPermission : data.error ? sharedStrings().dataUnavailable : undefined,
    !layer ? sharedStrings().loading : layer.status === 'ready'
      ? (points.some((point) => point.kind) ? undefined : words.empty)
      : words[layer.status],
  ].filter(Boolean).join(' · ') : enhanced && positions.length === 0
    ? (playback?.notice ? undefined : data.loading ? sharedStrings().loading : data.error ? sharedStrings().dataUnavailable : sharedStrings().noPositions)
    : undefined;
  if (!enhanced && points.length === 0) {
    return <WidgetFrame title={title}><MapNotice heading={notices || sharedStrings().noPositions} /></WidgetFrame>;
  }
  return (
    <WidgetFrame title={title} flush>
      <LiveMap
        basemap={basemap}
        positions={points}
        runtime={runtime}
        pick={pick}
        heading={heading}
        clustered={clustered}
        staleAfter={Math.max(1, optNumber(widget.options, 'fixStaleAfterSeconds') ?? 300)}
        fences={fences}
        notice={[playback?.notice, notices].filter(Boolean).join(' · ') || undefined}
        playback={playback}
        cameraKey={JSON.stringify([widget.datasource, installed && layer !== undefined, playback?.trip && 'trip'])}
      />
    </WidgetFrame>
  );
}

// ---- The tile-less panel ----------------------------------------------------

// PlainPanel draws the positions on a themed background with no basemap at all.
//
// 🔴 IT HAS EXACTLY ONE JOB LEFT, AND IT IS NOT THE UNCONFIGURED CASE. Since the
// bundled world basemap landed, an unconfigured widget renders a REAL MapLibre map
// against public-domain geometry — so this panel is reached only when the map could
// not be BUILT at all. Three ways in, not one: the MapLibre chunk fails to load, the
// bundled-geometry chunk fails to load, or the Map constructor throws (a browser or a
// context with no usable WebGL). They share a catch because they share an answer.
//
// It survives because on that path it is strictly better than an error box. The
// question a map widget answers is "where is my fleet, relative to each other",
// and this still answers it when the renderer cannot load. That is also why
// projectToPanel exists at all, and why deleting either would look like tidying up
// dead code right until someone's dashboard went blank behind a proxy.
function PlainPanel({
  positions,
  note,
  choose,
  selectable,
  selected,
  openCluster,
}: {
  positions: MapPoint[];
  note: string;
  choose: (key: string, members?: readonly string[]) => void;
  selectable: boolean;
  selected: string | undefined;
  openCluster?: string;
}) {
  const points = projectToPanel(positions);
  return (
    <div
      data-testid="map-plain-panel"
      style={{
        position: 'relative',
        width: '100%',
        height: '100%',
        overflow: 'hidden',
        background: css('muted'),
      }}
    >
      {positions.map((position, i) => (
        <Marker
          key={position.key}
          position={position}
          choose={choose}
          selectable={selectable}
          selected={selected === position.key}
          expanded={openCluster === position.key}
          style={{
            position: 'absolute',
            left: `${points[i].x * 100}%`,
            top: `${points[i].y * 100}%`,
            transform: 'translate(-50%, -50%)',
          }}
        />
      ))}
      <div
        data-testid="map-no-tiles-note"
        style={{
          position: 'absolute',
          left: 0,
          right: 0,
          bottom: 0,
          padding: '4px 8px',
          fontSize: fontVar('sm'),
          lineHeight: 1.3,
          textAlign: 'center',
          color: css('muted-foreground'),
          background: css('card'),
          opacity: 0.9,
        }}
      >
        {note}
      </div>
    </div>
  );
}

// ---- The map ----------------------------------------------------------------

type MapStatus = 'loading' | 'ready' | 'unavailable';

// LiveMap renders MapLibre for BOTH basemap states.
//
// The branch is over the STYLE, not over whether there is a map: a configured tile
// source gets a raster style, and no tile source gets the bundled public-domain
// world. Everything downstream of that — the projection, the markers, the fit, the
// teardown — is the same code on both paths, which is the point. When the two were
// different components, "unconfigured" was a second rendering path that could drift
// away from the real one without any test noticing.
// `runtime` is a required prop rather than a context read, so that LiveMap cannot be
// constructed without one. The null case is handled once, in MapWidget, and this
// component never has to reason about it.
function LiveMap({
  basemap,
  positions,
  runtime,
  pick,
  heading,
  notice,
  cameraKey,
  clustered,
  staleAfter,
  fences,
  playback,
}: {
  basemap: { tileUrl: string; attribution: string | null } | null;
  positions: MapPoint[];
  runtime: MapRuntime;
  pick: PickDevice | undefined;
  heading: boolean;
  notice: string | undefined;
  cameraKey: string;
  clustered: boolean;
  staleAfter: number;
  fences: ReturnType<typeof useMapGeofences>;
  playback: TripPlayback | undefined;
}) {
  const containerRef = useRef<HTMLDivElement>(null);
  const bodyRef = useRef<HTMLDivElement>(null);
  const themeRoot = useWidgetThemeRoot();
  const themeRootRef = useRef(themeRoot);
  themeRootRef.current = themeRoot;
  const mapRef = useRef<{ map: MapLibreMap; renderer: MapLibreRuntime } | null>(null);
  const fenceMap = useRef<MapLibreMap | null>(null);
  const markersRef = useRef(new Map<string, {
    marker: MapLibreMarker;
    element: HTMLElement;
    latitude: number;
    longitude: number;
    appearance: string;
    members: readonly string[];
  }>());
  const fitted = useRef<string | undefined>(undefined);
  const [status, setStatus] = useState<MapStatus>('loading');
  // Counts the maps built. A rebuild's 'loading' and 'ready' can land in one render, leaving
  // `status` unchanged, so whatever draws on the map keys on this too.
  const [mapGeneration, setMapGeneration] = useState(0);
  const [selected, setSelected] = useState<string | undefined>();
  const [opened, setOpened] = useState<{ key: string; members: readonly string[]; cameraKey: string }>();
  const [viewport, setViewport] = useState(0);
  const firstMemberRef = useRef<HTMLButtonElement>(null);
  const openCluster = clustered && opened?.cameraKey === cameraKey ? opened : undefined;
  const members = openCluster?.members.flatMap((key) => positions.find((point) => point.key === key) ?? []);
  const enhanced = clustered || fences !== undefined || playback !== undefined;
  const lines = playback?.trip?.lines;
  const words = fleetMapWords();
  const range = useWidgetTimeRange();
  // Fixes are the latest known positions, so an absolute window (which pauses at its end)
  // is no reference for their age: that stays the wall clock. An ordinary pause freezes it.
  const pausedAt = range?.absolute ? undefined : range?.pausedAt;
  const clock = useNow(15_000, clustered && pausedAt === undefined);
  const now = pausedAt ?? clock;
  const selectable = pick !== undefined;
  const describe = (point: MapPoint) => clustered && point.deviceToken
    ? `${point.description} · ${fixAge(point.occurredTime, now, staleAfter)}`
    : point.description;
  const selectedPoint = positions.find((point) => point.key === selected && point.interactive);
  const detail = selectedPoint && describe(selectedPoint);
  const choose = (key: string, members?: readonly string[]) => {
    if (members) {
      setOpened({ key, members, cameraKey });
      return;
    }
    const point = positions.find((candidate) => candidate.key === key);
    if (!point) return;
    if (point.interactive) setSelected((previous) => previous === key ? undefined : key);
    if (point.deviceToken !== undefined) pick?.(point.deviceToken);
  };
  const chooseRef = useRef(choose);
  chooseRef.current = choose;

  useLayoutEffect(() => {
    if (openCluster) firstMemberRef.current?.focus();
  }, [openCluster]);

  useLayoutEffect(() => {
    if (opened && (!openCluster || !members?.length)) setOpened(undefined);
  }, [opened, openCluster, members?.length]);

  const closeCluster = () => {
    const markers = markersRef.current;
    const liveTrigger = openCluster && (markers.get(openCluster.key) ?? [...markers.values()].find(
      ({ members }) => members.some((key) => openCluster.members.includes(key)),
    ))?.element;
    const trigger = liveTrigger ?? bodyRef.current?.querySelector<HTMLElement>('[role="button"][aria-expanded="true"]');
    setOpened(undefined);
    if (trigger) trigger.focus();
    else containerRef.current?.querySelector<HTMLElement>('canvas')?.focus();
  };

  const tileUrl = basemap?.tileUrl ?? null;
  const attribution = basemap?.attribution ?? null;
  const landAttribution = sharedStrings().naturalEarth;

  // Source changes rebuild the map. Theme changes repaint the existing layers.
  useEffect(() => {
    let cancelled = false;
    let stopWatchingTheme: (() => void) | undefined;
    setStatus('loading');

    // 🔴 The bundled style is FETCHED, not built inline: its geometry sits behind a
    // dynamic import so a configured viewer never downloads a world map they will
    // not look at. Resolved alongside the renderer so the Map is still constructed
    // once, with the palette in scope when those imports finish.
    Promise.all([
      loadMapLibre(runtime),
      tileUrl ? rasterStyleFor(tileUrl, attribution ?? undefined) : loadLandStyle(landAttribution),
    ])
      .then(([maplibre, style]) => {
        const el = containerRef.current;
        if (cancelled || !el) return;
        const root = themeRootRef.current;
        const scope = root && !root.contains(el) ? root : el.parentElement ?? el;
        const theme = tileUrl ? undefined : themeLandStyle(style, scope);
        const map = new maplibre.Map({
          container: el,
          style: theme?.style ?? (style as never),
          center: [0, 0],
          zoom: 1,
        });
        mapRef.current = { map, renderer: maplibre };
        stopWatchingTheme = theme?.watch(map);
        setStatus('ready');
        setMapGeneration((value) => value + 1);
      })
      .catch(() => {
        // The renderer or the bundled geometry could not be fetched (offline viewer,
        // a CSP that blocks the chunk). Fall back to the plain panel rather than to
        // nothing: the positions are what the operator came for, and the basemap is
        // the part that failed.
        if (!cancelled) setStatus('unavailable');
      });

    return () => {
      cancelled = true;
      stopWatchingTheme?.();
      for (const { marker } of markersRef.current.values()) marker.remove();
      markersRef.current.clear();
      fitted.current = undefined;
      mapRef.current?.map.remove();
      mapRef.current = null;
      fenceMap.current = null;
    };
    // 🔴 Keyed on runtime.workerUrl, NOT on `runtime`. A host that builds the runtime
    // inline in JSX hands a new object every render; depending on the object would tear the
    // map down and rebuild it each time, which looks like flicker and loses view state. The
    // URL is the only part of it this effect's outcome depends on.
    //
    // `runtime.loadStyles` is used inside and is deliberately not a dependency: loadMapLibre
    // memoizes at module scope, first caller wins, so only the first runtime's loader is
    // ever invoked and a later one could not take effect however this array were written.
    // That is the documented contract, not an oversight — and no eslint config in this repo
    // lints packages/*, so a disable comment here would suppress nothing and merely look
    // like the question had been settled by a linter.
  }, [tileUrl, attribution, landAttribution, runtime.workerUrl]);

  useEffect(() => {
    const map = mapRef.current?.map;
    const container = containerRef.current;
    if (status !== 'ready' || !heading || !map || !container) return;
    const rotate = () => container.style.setProperty('--dc-map-bearing', `${map.getBearing()}deg`);
    map.on('rotate', rotate);
    rotate();
    return () => { map.off('rotate', rotate); };
  }, [status, mapGeneration, heading]);

  useLayoutEffect(() => {
    const map = mapRef.current?.map;
    if (!clustered || status !== 'ready' || !map) return;
    const moved = () => setViewport((value) => value + 1);
    map.on('moveend', moved);
    map.on('resize', moved);
    return () => {
      map.off('moveend', moved);
      map.off('resize', moved);
    };
  }, [clustered, status, mapGeneration]);

  const fenceData = fences?.data;
  useEffect(() => {
    const map = mapRef.current?.map;
    if (status !== 'ready' || !map || (!fenceData && fenceMap.current !== map)) return;
    const update = () => {
      setGeofenceLayer(map, fenceData ?? { type: 'FeatureCollection', features: [] });
      fenceMap.current = map;
    };
    // Not 'load': it fires once, and may have fired while the style still reads as loading.
    if (fenceMap.current === map || map.isStyleLoaded()) update();
    else map.once('idle', update);
    return () => { map.off('idle', update); };
  }, [status, mapGeneration, JSON.stringify(fenceData)]);

  const tripMap = useRef<MapLibreMap | null>(null);
  useEffect(() => {
    const map = mapRef.current?.map;
    if (status !== 'ready' || !map || (!lines && tripMap.current !== map)) return;
    const update = () => {
      setTripLayer(map, lines ?? []);
      tripMap.current = map;
    };
    if (tripMap.current === map || map.isStyleLoaded()) update();
    else map.once('idle', update);
    return () => { map.off('idle', update); };
  }, [status, mapGeneration, JSON.stringify(lines)]);

  // Position and presentation can change independently. Keep each DOM element so a
  // viewer focused on its marker remains there while either feed updates.
  useLayoutEffect(() => {
    const loaded = mapRef.current;
    if (status !== 'ready' || !loaded) return;
    const { map, renderer } = loaded;
    const markers = markersRef.current;
    const visible = clustered ? clusterPoints(positions, (point) => map.project([
      longitudeNear(point.longitude, map.getCenter().lng), point.latitude,
    ])) : positions;
    const keys = new Set(visible.map((p) => p.key));
    let focusedMembers: readonly string[] | undefined;
    // Regrouping (zoom, pan, a fix moving) can dissolve or reshape the open cluster. A list
    // that no longer matches a current cluster exactly is closed, and focus follows its members.
    const memberKey = (list: readonly string[]) => [...list].sort().join('\u0000');
    const reshaped = openCluster !== undefined && !visible.some(
      (point) => point.members !== undefined && memberKey(point.members) === memberKey(openCluster.members));
    if (reshaped) {
      focusedMembers = openCluster.members;
      setOpened(undefined);
    }
    for (const [key, entry] of markers) {
      if (!keys.has(key)) {
        if (enhanced && entry.element === entry.element.ownerDocument.activeElement) focusedMembers = entry.members;
        entry.marker.remove();
        markers.delete(key);
      }
    }
    for (const position of visible) {
      const { key, latitude, longitude } = position;
      const expanded = !reshaped && openCluster?.key === key;
      const appearance = JSON.stringify([position.description, position.color, position.hollow, position.pointing,
        position.label, position.interactive, selectable, selected === key, enhanced, expanded]);
      const entry = markers.get(key);
      if (entry) {
        if (entry.appearance !== appearance) {
          drawMarker(entry.element, position, selectable, selected === key, expanded);
          entry.appearance = appearance;
        }
        if (entry.latitude !== latitude || entry.longitude !== longitude) {
          entry.marker.setLngLat([longitude, latitude]);
          Object.assign(entry, { latitude, longitude });
        }
        continue;
      }
      const element = document.createElement('div');
      drawMarker(element, position, selectable, selected === key, expanded);
      wireMarker(element, () => chooseRef.current(key, position.members));
      const marker = new renderer.Marker({ element }).setLngLat([longitude, latitude]).addTo(map);
      markers.set(key, { marker, element, latitude, longitude, appearance, members: position.members ?? [key] });
    }
    if (focusedMembers) {
      const replacement = [...markers.values()].find(({ members }) => members.some((key) => focusedMembers.includes(key)));
      (replacement?.element ?? containerRef.current?.querySelector('canvas'))?.focus();
    }

    if (fitted.current === cameraKey || (positions.length === 0 && !lines?.length)) return;
    fitted.current = cameraKey;
    if (lines?.length) {
      // The control under the map has just taken some of its height.
      map.resize();
      const bounds = new renderer.LngLatBounds();
      const [reference] = lines[0]![0]!;
      for (const line of lines) for (const [longitude, latitude] of line) bounds.extend([longitudeNear(longitude, reference), latitude]);
      map.fitBounds(bounds, { padding: 40, animate: false, maxZoom: SINGLE_DEVICE_ZOOM + 2 });
    } else if (positions.length === 1) {
      map.jumpTo({ center: [positions[0].longitude, positions[0].latitude], zoom: SINGLE_DEVICE_ZOOM });
    } else if (positions.length > 1) {
      const bounds = new renderer.LngLatBounds();
      for (const p of positions) bounds.extend([
        clustered ? longitudeNear(p.longitude, positions[0].longitude) : p.longitude, p.latitude,
      ]);
      map.fitBounds(bounds, { padding: 40, animate: false, ...(clustered ? { maxZoom: SINGLE_DEVICE_ZOOM } : {}) });
    }
  }, [status, mapGeneration, JSON.stringify(positions), selectable, selected, cameraKey, clustered, enhanced, viewport,
    openCluster?.key]);

  const panel = status === 'unavailable'
    ? <PlainPanel positions={clustered ? clusterPoints(positions, (point) => ({
        x: point.longitude * 1e9, y: point.latitude * 1e9,
      })) : positions} note={sharedStrings().mapUnavailable} choose={choose} selectable={selectable} selected={selected}
      openCluster={openCluster?.key} />
    : <div ref={containerRef} data-testid="map-canvas" style={{ width: '100%', height: '100%' }} />;
  const fenceNotice = fences && (fences.loading ? words.loadingFences
    : fences.incomplete || status === 'unavailable' ? words.unavailableFences : undefined);
  const fenceNames = status === 'ready' && fenceData?.features.map(({ properties }) => properties.name).join(', ');
  const body = (
    <div ref={bodyRef} style={{ position: 'relative', height: '100%', ...(playback?.trip ? { flex: 1, minHeight: 0 } : {}) }}>
      {panel}
      {(notice || detail || fenceNotice || fenceNames) && (
        <div role="status" tabIndex={fenceNames ? 0 : undefined} style={{
          position: 'absolute', top: 0, left: 0, right: 0, padding: '4px 8px', fontSize: fontVar('sm'),
          color: css('foreground'), background: css('card'), pointerEvents: 'none',
          ...(enhanced ? { maxHeight: '35%', overflow: 'auto', overflowWrap: 'anywhere', pointerEvents: 'auto' } : {}),
        }}>
          {notice && <div>{notice}</div>}
          {fenceNotice && <div>{fenceNotice}</div>}
          {fenceNames && <div>{words.fences} · {fenceNames}</div>}
          {detail && <div data-testid="map-marker-detail">{detail}</div>}
        </div>
      )}
      {members && members.length > 0 && (
        <div role="region" aria-label={words.cluster(members.length.toLocaleString(viewerLocale()))}
          onKeyDown={(event) => {
            if (event.key === 'Escape') {
              event.stopPropagation();
              closeCluster();
            }
          }}
          style={{
            position: 'absolute', insetInlineEnd: 8, bottom: 36, width: 'min(24rem, calc(100% - 16px))',
            boxSizing: 'border-box', maxHeight: '55%', padding: 6,
            background: css('card'), color: css('foreground'), border: `1px solid ${css('border')}`,
            borderRadius: 6, display: 'flex', flexDirection: 'column', gap: 4, fontSize: fontVar('sm'),
          }}
        >
          <Button onClick={closeCluster} style={{ alignSelf: 'start', minHeight: 24 }}>{words.close}</Button>
          <div style={{ overflow: 'auto', display: 'grid', gridAutoRows: 'max-content', gap: 4, padding: 2 }}>
            {members.map((point, index) => (
              <Button key={point.key} ref={index === 0 ? firstMemberRef : undefined}
                aria-pressed={selected === point.key} onClick={() => choose(point.key)}
                style={{ minHeight: 28, textAlign: 'start', overflowWrap: 'anywhere' }}>
                {describe(point)}
              </Button>
            ))}
          </div>
        </div>
      )}
    </div>
  );
  if (!playback?.trip) return <TooltipScope>{body}</TooltipScope>;
  return (
    <TooltipScope>
      <div style={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
        {body}
        <TripBar playback={playback} />
      </div>
    </TooltipScope>
  );
}

// ---- Shared bits ------------------------------------------------------------

// What a marker click does: pick that device for the board's linked widgets. Absent = not selectable.
type PickDevice = (deviceToken: string) => void;

interface MapPoint {
  key: string;
  deviceToken?: string;
  kind?: 'asset' | 'area';
  latitude: number;
  longitude: number;
  description: string;
  color?: string;
  hollow?: boolean;
  pointing?: number;
  label?: string;
  interactive: boolean;
  occurredTime?: string | null;
  members?: readonly string[];
  count?: string;
}

function clusterPoints(positions: MapPoint[], project: (point: MapPoint) => { x: number; y: number }): MapPoint[] {
  const devices = positions.filter((p) => p.deviceToken !== undefined);
  const installed = positions.filter((p) => p.deviceToken === undefined);
  const words = fleetMapWords();
  return [...clusterMapFixes(devices, project).map((group) => {
    if (group.length === 1) return group[0];
    const members = group.map((point) => point.key);
    const count = group.length.toLocaleString(viewerLocale());
    return {
      key: `cluster:${JSON.stringify(members)}`, members, count, interactive: true,
      longitude: group.reduce((sum, p) => sum + longitudeNear(p.longitude, group[0].longitude), 0) / group.length,
      latitude: group.reduce((sum, p) => sum + p.latitude, 0) / group.length,
      description: words.cluster(count),
    };
  }), ...installed];
}

// The clickable box around a selectable marker's dot (WCAG 2.5.8 asks for 24 px).
const MARKER_HIT_STYLE = {
  width: '24px',
  height: '24px',
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  cursor: 'pointer',
} as const;

const MARKER_DOT_STYLE = {
  width: '12px',
  height: '12px',
  borderRadius: '50%',
  background: css('primary'),
  border: `2px solid ${css('card')}`,
  // A two-tone edge keeps the shape visible over either surface and any signal colour.
  boxShadow: '0 0 0 1px #17212d, 0 0 0 2px #fff',
  cursor: 'default',
} as const;

function drawMarker(el: HTMLElement, point: MapPoint, selectable: boolean, selected: boolean,
  expanded = false,
) {
  const button = point.interactive || (selectable && point.deviceToken !== undefined);
  el.dataset.testid = 'map-marker';
  if (point.deviceToken !== undefined) el.dataset.device = point.deviceToken;
  if (point.kind) el.dataset.mapEntity = point.kind;
  el.removeAttribute('title');
  el.dataset.widgetTooltip = point.description;
  el.setAttribute('aria-label', point.description);
  if (button) {
    el.setAttribute('role', 'button');
    el.tabIndex = 0;
  } else {
    el.removeAttribute('role');
    el.removeAttribute('tabindex');
  }
  if (point.members) {
    el.setAttribute('aria-expanded', String(expanded));
  } else if (point.interactive) el.setAttribute('aria-pressed', String(selected));
  else el.removeAttribute('aria-pressed');
  el.replaceChildren();
  if (point.members) {
    el.textContent = point.count ?? '';
    Object.assign(el.style, MARKER_HIT_STYLE, {
      width: 'auto', minWidth: '32px', height: '32px', boxSizing: 'border-box', padding: '0 5px',
      color: css('primary-foreground'), background: css('primary'),
      border: `2px solid ${css('card')}`, borderRadius: '999px', boxShadow: MARKER_DOT_STYLE.boxShadow,
      fontSize: fontVar('sm'), fontWeight: '700',
    });
    return;
  }
  if (!button) {
    Object.assign(el.style, MARKER_DOT_STYLE, { display: '', alignItems: '', justifyContent: '' });
    return;
  }
  Object.assign(el.style, MARKER_HIT_STYLE, { background: '', border: '', borderRadius: '', boxShadow: '' });
  const dot = document.createElement('span');
  const color = point.color ?? css('primary');
  Object.assign(dot.style, MARKER_DOT_STYLE, { cursor: 'inherit' });
  if (point.interactive) {
    dot.style.background = point.hollow ? 'transparent' : color;
    if (point.hollow) dot.style.border = `2px solid ${color}`;
    if (point.kind) dot.style.borderRadius = point.kind === 'asset' ? '2px' : '0';
    if (point.kind === 'area') dot.style.transform = 'rotate(45deg)';
  }
  el.appendChild(dot);
  if (point.pointing !== undefined) {
    const arrow = document.createElement('span');
    arrow.dataset.testid = 'map-heading-arrow';
    arrow.setAttribute('aria-hidden', 'true');
    Object.assign(arrow.style, {
      position: 'absolute', top: '-2px', left: '6px', width: '12px', height: '9px',
      background: `color-mix(in srgb, ${color}, ${css('foreground')} 20%)`,
      clipPath: 'polygon(50% 0, 100% 100%, 0 100%)',
      transform: `rotate(calc(${point.pointing}deg - var(--dc-map-bearing, 0deg)))`,
      transformOrigin: '6px 14px', pointerEvents: 'none',
    });
    el.appendChild(arrow);
  }
  if (point.label !== undefined) {
    const label = document.createElement('span');
    label.dataset.testid = 'map-marker-label';
    label.setAttribute('aria-hidden', 'true');
    label.textContent = point.label;
    Object.assign(label.style, {
      position: 'absolute', left: '100%', padding: '1px 4px', fontSize: fontVar('sm'),
      borderRadius: '3px', color: css('foreground'), background: css('card'),
      whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis', maxWidth: '12em',
      pointerEvents: 'none',
    });
    el.appendChild(label);
  }
}

function wireMarker(el: HTMLElement, choose: () => void) {
  const click = () => { if (el.tabIndex === 0) choose(); };
  const keydown = (event: KeyboardEvent) => {
    if (el.tabIndex === 0 && (event.key === 'Enter' || event.key === ' ')) {
      event.preventDefault();
      choose();
    }
  };
  el.addEventListener('click', click);
  el.addEventListener('keydown', keydown);
  return () => {
    el.removeEventListener('click', click);
    el.removeEventListener('keydown', keydown);
  };
}

// The plain panel has the same marker styling and interaction as the renderer.
function Marker({
  position,
  style,
  choose,
  selectable,
  selected,
  expanded,
}: {
  position: MapPoint;
  style: CSSProperties;
  choose: (key: string, members?: readonly string[]) => void;
  selectable: boolean;
  selected: boolean;
  expanded?: boolean;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const chooseRef = useRef(choose);
  chooseRef.current = choose;
  useLayoutEffect(() => {
    const el = ref.current!;
    return wireMarker(el, () => chooseRef.current(position.key, position.members));
  }, [position.key]);
  useLayoutEffect(() => drawMarker(ref.current!, position, selectable, selected, expanded),
    [position, selectable, selected, expanded]);
  return <div ref={ref} style={style} />;
}

const MAP_WORDS = {
  es: {
    asset: 'Activo instalado', area: 'Límite de área', alarmUnknown: 'Gravedad de alarma no disponible',
    minuteAverage: 'promedio de un minuto',
    empty: 'No hay ubicaciones de activos ni áreas', partial: 'Solo se muestran algunas ubicaciones de activos y áreas',
    forbidden: 'No tienes permiso para ver las ubicaciones instaladas', unavailable: 'Ubicaciones de activos y áreas no disponibles',
  },
  de: {
    asset: 'Installiertes Asset', area: 'Bereichsgrenze', alarmUnknown: 'Alarmschweregrad nicht verfügbar',
    minuteAverage: 'Mittel über eine Minute',
    empty: 'Keine Standorte von Assets oder Bereichen', partial: 'Nur einige Standorte von Assets und Bereichen sind verfügbar',
    forbidden: 'Sie dürfen die Einbauorte nicht ansehen', unavailable: 'Standorte von Assets und Bereichen nicht verfügbar',
  },
  'zh-CN': {
    asset: '已安装资产', area: '区域边界', alarmUnknown: '告警严重程度不可用',
    minuteAverage: '一分钟平均值',
    empty: '没有资产或区域位置', partial: '仅显示部分资产和区域位置',
    forbidden: '您无权查看安装位置', unavailable: '资产和区域位置不可用',
  },
  en: {
    asset: 'Installed asset', area: 'Area boundary', alarmUnknown: 'Alarm severity unavailable',
    minuteAverage: 'one-minute average',
    empty: 'No asset or area locations', partial: 'Only some asset and area locations are available',
    forbidden: 'You do not have permission to view installed locations', unavailable: 'Asset and area locations unavailable',
  },
};

const mapWords = () => inLanguage(MAP_WORDS);

// MapNotice is the widget's non-map state: permission, loading, empty. One component so
// the three read as siblings — a viewer should be able to tell them apart by their words,
// not by their layout.
function MapNotice({ glyph, heading, detail }: { glyph?: string; heading: string; detail?: string }) {
  return (
    <div
      style={{
        display: 'flex',
        flexDirection: 'column',
        alignItems: 'center',
        justifyContent: 'safe center',
        overflow: 'hidden',
        gap: 4,
        width: '100%',
        height: '100%',
        boxSizing: 'border-box',
        textAlign: 'center',
        color: css('muted-foreground'),
      }}
    >
      {glyph ? (
        <div style={{ fontSize: fontVar('xl'), lineHeight: 1 }} aria-hidden="true">
          {glyph}
        </div>
      ) : null}
      <div style={{ fontSize: fontVar('md'), fontWeight: 600 }}>{heading}</div>
      {detail ? <div style={{ fontSize: fontVar('sm'), opacity: 0.8 }}>{detail}</div> : null}
    </div>
  );
}

// The registration: this widget's portable descriptor paired with its component, declared
// through the same public `defineWidget` a third-party package uses.
export const mapWidget = defineWidget({
  descriptor: builtinWidgetDescriptors['map'],
  implementation: { kind: 'trusted-react', component: MapWidget },
});
