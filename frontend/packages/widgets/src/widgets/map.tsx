// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { openBoardLabel, useOpenBoard } from '../board-navigation';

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

import { sharedStrings } from '../shared-strings';
import { useEffect, useRef, useState, type CSSProperties } from 'react';
import { renderableBasemap, resolveBasemap } from '@devicechain/client';

import { useTenantBasemap } from '../basemap-context';
import { useMapRuntime, type MapRuntime } from '../map-runtime-context';
import {
  css,
  fontVar,
  defineWidget,
  type LocationStreamState,
  optString,
  useWidgetSelect,
  WidgetFrame,
  type WidgetProps,
} from '@devicechain/widget-sdk';

import { builtinWidgetDescriptors } from '../builtin-descriptors';
import {
  describePosition,
  loadLandStyle,
  placeable,
  projectToPanel,
  rasterStyleFor,
  type PlaceableLocation,
} from './map-geometry';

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
  const positions = placeable(data.locations);

  // The host's bundler-produced MapLibre runtime. Read unconditionally, with the other
  // hooks, because a hook cannot live behind one of the early returns below.
  const runtime = useMapRuntime();

  // A marker click re-points the target slot at that device, so the widgets bound to it follow
  // (the same linked-selection seam a fleet-table row uses). Undefined unless the author named a
  // target slot AND the host wires selection: with either missing a marker is only a mark, and
  // it neither looks nor behaves clickable. Hook order: read before the early returns below.
  const select = useWidgetSelect();
  const selectionTarget = optString(widget.options, 'selectionTarget');
  const openBoard = useOpenBoard(widget);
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
  if (data.forbidden) {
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

  if (data.loading && positions.length === 0) {
    return (
      <WidgetFrame title={title}>
        <MapNotice heading={sharedStrings().loading} />
      </WidgetFrame>
    );
  }

  if (positions.length === 0) {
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

  return (
    <WidgetFrame title={title} flush>
      <LiveMap basemap={basemap} positions={positions} runtime={runtime} pick={pick} action={openBoard ? openBoardLabel() : undefined} />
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
  pick,
  action,
}: {
  positions: PlaceableLocation[];
  note: string;
  pick: PickDevice | undefined;
  action?: string;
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
          key={position.deviceToken}
          position={position}
          pick={pick}
          action={action}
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
  action,
}: {
  basemap: { tileUrl: string; attribution: string | null } | null;
  positions: PlaceableLocation[];
  runtime: MapRuntime;
  pick: PickDevice | undefined;
  action?: string;
}) {
  const containerRef = useRef<HTMLDivElement>(null);
  const mapRef = useRef<MapLibreMap | null>(null);
  const markersRef = useRef<MapLibreMarker[]>([]);
  const [status, setStatus] = useState<MapStatus>('loading');
  // The markers are rebuilt only when positions change, so the click handler they hold reads the
  // CURRENT pick through a ref instead of closing over the one from the render that built them.
  const pickRef = useRef(pick);
  pickRef.current = pick;
  const selectable = pick !== undefined;

  const tileUrl = basemap?.tileUrl ?? null;
  const attribution = basemap?.attribution ?? null;
  const landAttribution = sharedStrings().naturalEarth;

  // Init + teardown for this basemap. Re-runs when the source changes, which is the
  // only thing that invalidates the style.
  useEffect(() => {
    let cancelled = false;
    setStatus('loading');

    // 🔴 The bundled style is FETCHED, not built inline: its geometry sits behind a
    // dynamic import so a configured viewer never downloads a world map they will
    // not look at. Resolved alongside the renderer so the Map is still constructed
    // once, with its final style — nothing re-styles after mount.
    Promise.all([
      loadMapLibre(runtime),
      tileUrl ? rasterStyleFor(tileUrl, attribution ?? undefined) : loadLandStyle(landAttribution),
    ])
      .then(([maplibre, style]) => {
        const el = containerRef.current;
        if (cancelled || !el) return;
        const map = new maplibre.Map({
          container: el,
          style: style as never,
          center: [0, 0],
          zoom: 1,
        });
        mapRef.current = map;
        setStatus('ready');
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
      for (const marker of markersRef.current) marker.remove();
      markersRef.current = [];
      mapRef.current?.remove();
      mapRef.current = null;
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

  // Sync the markers to the current positions. Rebuilt wholesale rather than diffed:
  // a poll delivers a whole snapshot, the marker count is a dashboard's worth of
  // devices, and a diff here would be state to get wrong for no measurable saving.
  useEffect(() => {
    const map = mapRef.current;
    if (status !== 'ready' || !map) return;

    let live = true;
    loadMapLibre(runtime).then((maplibre) => {
      if (!live || mapRef.current !== map) return;
      for (const marker of markersRef.current) marker.remove();
      markersRef.current = positions.map((position) => {
        const el = document.createElement('div');
        el.setAttribute('data-testid', 'map-marker');
        el.setAttribute('data-device', position.deviceToken);
        const description = describePosition(position);
        const label = action ? `${action} — ${description}` : description;
        el.setAttribute('title', label);
        el.setAttribute('aria-label', label);
        if (selectable) {
          // A 24 px target around the 12 px dot: a fingertip on a phone-width board cannot hit the dot.
          Object.assign(el.style, MARKER_HIT_STYLE);
          el.setAttribute('role', 'button');
          el.setAttribute('tabindex', '0');
          const dot = document.createElement('div');
          Object.assign(dot.style, MARKER_DOT_STYLE, { cursor: 'inherit' });
          el.appendChild(dot);
          const choose = () => pickRef.current?.(position.deviceToken);
          el.addEventListener('click', choose);
          el.addEventListener('keydown', (e) => {
            if (e.key === 'Enter' || e.key === ' ') {
              e.preventDefault();
              choose();
            }
          });
        } else {
          Object.assign(el.style, MARKER_DOT_STYLE);
        }
        // 🔴 setLngLat takes [LONGITUDE, LATITUDE] — x before y, the opposite order
        // from how a coordinate is spoken and written everywhere else on the platform.
        // Swapping them puts a device reporting Atlanta into the Indian Ocean, which
        // renders perfectly.
        return new maplibre.Marker({ element: el })
          .setLngLat([position.longitude, position.latitude])
          .addTo(map);
      });

      if (positions.length === 1) {
        map.jumpTo({ center: [positions[0].longitude, positions[0].latitude], zoom: SINGLE_DEVICE_ZOOM });
      } else if (positions.length > 1) {
        const bounds = new maplibre.LngLatBounds();
        for (const p of positions) bounds.extend([p.longitude, p.latitude]);
        map.fitBounds(bounds, { padding: 40, animate: false });
      }
    });

    return () => {
      live = false;
    };
    // Positions are compared by VALUE: a poll hands back a fresh array every tick, and
    // rebuilding every marker 4 times a minute for an unchanged fleet would make the
    // markers flicker.
  }, [status, positionsKey(positions), selectable, action]);

  if (status === 'unavailable') {
    return (
      <PlainPanel
        positions={positions}
        note={sharedStrings().mapUnavailable}
        pick={pick}
        action={action}
      />
    );
  }

  return <div ref={containerRef} data-testid="map-canvas" style={{ width: '100%', height: '100%' }} />;
}

// positionsKey is the value identity of a marker set: what is drawn, not which array
// object carries it.
function positionsKey(positions: PlaceableLocation[]): string {
  return positions.map((p) => `${p.deviceToken}:${p.latitude}:${p.longitude}:${p.heading ?? ''}`).join('|');
}

// ---- Shared bits ------------------------------------------------------------

// What a marker click does: pick that device for the board's linked widgets. Absent = not selectable.
type PickDevice = (deviceToken: string) => void;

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
  boxShadow: '0 0 0 1px rgba(0,0,0,0.25)',
  cursor: 'default',
} as const;

// Marker is the tile-less panel's dot. The tiled map builds an equivalent element
// imperatively (MapLibre owns the DOM its markers live in), which is why the styling is
// shared as an object rather than as a component.
function Marker({
  position,
  style,
  pick,
  action,
}: {
  position: PlaceableLocation;
  style: CSSProperties;
  pick: PickDevice | undefined;
  action?: string;
}) {
  const description = describePosition(position);
  const label = action ? `${action} — ${description}` : description;
  if (pick) {
    return (
      <button
        type="button"
        data-testid="map-marker"
        data-device={position.deviceToken}
        title={label}
        aria-label={label}
        onClick={() => pick(position.deviceToken)}
        style={{ ...MARKER_HIT_STYLE, padding: 0, border: 0, background: 'transparent', ...style }}
      >
        <span style={{ ...MARKER_DOT_STYLE, cursor: 'inherit', display: 'block' }} />
      </button>
    );
  }
  return (
    <div
      data-testid="map-marker"
      data-device={position.deviceToken}
      title={label}
      aria-label={label}
      style={{ ...MARKER_DOT_STYLE, ...style }}
    />
  );
}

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
