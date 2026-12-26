// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Trip playback on the map: the path one device took over the board's time range, and a control that
// moves its marker along it. The marker stands on stored positions only.

import type { DatasourceSelector } from '@devicechain/dashboards';
import { css, fontVar, formatDateTime, formatValue, spaceVar, useWidgetTimeZone, viewerLocale } from '@devicechain/widget-sdk';
import type { GeoJSONSource, Map as MapLibreMap } from 'maplibre-gl';
import { useContext, useEffect, useState } from 'react';

import { Button } from '../controls/base';
import { Slider } from '../controls/slider';
import { MapDataSourceContext } from '../map-runtime-context';
import { distributionStrings } from './distribution-strings';
import { fleetHeatmapStrings } from './fleet-heatmap-strings';
import { buildTrip, fixAt, type Trip, type TripFix } from './map-trip-model';
import { useSnapshot, useSnapshotRange, type SnapshotSource } from './snapshot-read';

const en = {
  oneDevice: 'Trip playback shows one device. Choose a device for this map.',
  unsupported: 'This data source cannot read past positions.',
  loading: 'Loading the path…',
  none: 'No positions in this time range.',
  failed: 'The path could not be loaded.',
  truncated: (time: string) => `The path starts at ${time}: this time range has more positions than can be shown.`,
  play: 'Play',
  pause: 'Pause',
  speed: (n: number) => `Speed ${n}×`,
  position: 'Time along the path',
  speedValue: (n: string) => `${n} km/h`,
};

const strings: Record<string, typeof en> = {
  en,
  es: {
    oneDevice: 'La reproducción del recorrido muestra un solo dispositivo. Elija un dispositivo para este mapa.',
    unsupported: 'Esta fuente de datos no puede leer posiciones anteriores.',
    loading: 'Cargando el recorrido…',
    none: 'No hay posiciones en este intervalo de tiempo.',
    failed: 'No se pudo cargar el recorrido.',
    truncated: (time) => `El recorrido empieza a las ${time}: este intervalo de tiempo tiene más posiciones de las que se pueden mostrar.`,
    play: 'Reproducir',
    pause: 'Pausar',
    speed: (n) => `Velocidad ${n}×`,
    position: 'Momento del recorrido',
    speedValue: (n) => `${n} km/h`,
  },
  zh: {
    oneDevice: '轨迹回放仅显示一台设备。请为此地图选择一台设备。',
    unsupported: '此数据源无法读取历史位置。',
    loading: '正在加载轨迹…',
    none: '此时间范围内没有位置记录。',
    failed: '无法加载轨迹。',
    truncated: (time) => `轨迹从 ${time} 开始：此时间范围内的位置记录超出可显示的数量。`,
    play: '播放',
    pause: '暂停',
    speed: (n) => `速度 ${n}×`,
    position: '轨迹时间',
    speedValue: (n) => `${n} km/h`,
  },
  de: {
    oneDevice: 'Die Fahrtwiedergabe zeigt ein einzelnes Gerät. Wählen Sie für diese Karte ein Gerät aus.',
    unsupported: 'Diese Datenquelle kann keine früheren Positionen lesen.',
    loading: 'Die Strecke wird geladen…',
    none: 'Keine Positionen in diesem Zeitraum.',
    failed: 'Die Strecke konnte nicht geladen werden.',
    truncated: (time) => `Die Strecke beginnt um ${time}: Dieser Zeitraum enthält mehr Positionen, als angezeigt werden können.`,
    play: 'Abspielen',
    pause: 'Anhalten',
    speed: (n) => `Geschwindigkeit ${n}×`,
    position: 'Zeitpunkt auf der Strecke',
    speedValue: (n) => `${n} km/h`,
  },
};

export function mapTripStrings(locale = viewerLocale()) {
  const language = locale?.toLowerCase().split('-')[0] ?? 'en';
  return Object.prototype.hasOwnProperty.call(strings, language) ? strings[language] : en;
}

export interface TripPlayback {
  trip?: Trip;
  /** What the map says about the path, when there is something to say. */
  notice?: string;
  /** Where the marker stands. Absent on a live board until the viewer moves along the path. */
  fix?: TripFix;
  /** The board shows a past range, so the live position is not an answer to it. */
  past: boolean;
  at?: number;
  setAt: (at: number | undefined) => void;
}

const NONE: SnapshotSource = {};

export function useTripPlayback(enabled: boolean, ds: DatasourceSelector | undefined): TripPlayback | undefined {
  const source: SnapshotSource = useContext(MapDataSourceContext) ?? NONE;
  const range = useSnapshotRange();
  const zone = useWidgetTimeZone();
  const token = ds?.kind === 'device' ? ds.deviceToken : '';
  const ready = enabled && token !== '' && range.inRange && !!source.readLocationHistory;
  const read = useSnapshot(source, token, ready, range, async (at) => buildTrip(await source.readLocationHistory!(token, {
    startTime: new Date(at - range.span * 1000).toISOString(), endTime: new Date(at).toISOString(),
  })));
  const question = JSON.stringify([token, range.span, range.pausedAt]);
  const [held, setHeld] = useState<{ question: string; at: number | undefined }>();
  const setAt = (at: number | undefined) => setHeld({ question, at });
  if (!enabled) return undefined;

  const words = mapTripStrings();
  const past = range.pausedAt !== undefined;
  const idle = { past, setAt };
  if (!token) return { ...idle, past: false, notice: words.oneDevice };
  if (!range.inRange) return { ...idle, notice: distributionStrings(viewerLocale()).rangeTooLarge };
  if (!source.readLocationHistory) return { ...idle, notice: words.unsupported };
  if (read.status !== 'ready') {
    return { ...idle, notice: read.status === 'forbidden' ? distributionStrings(viewerLocale()).forbidden : words[read.status] };
  }
  const { value: trip } = read;
  const first = trip.fixes[0];
  const last = trip.fixes[trip.fixes.length - 1];
  if (!first || !last) return { ...idle, notice: words.none };
  const time = (at: number) => formatDateTime(new Date(at).toISOString(), zone);
  const chosen = held?.question === question ? held.at : undefined;
  // A refresh of a live board can move the start of the path past the chosen time.
  const at = chosen === undefined ? (past ? last.at : undefined) : Math.min(last.at, Math.max(first.at, chosen));
  return {
    ...idle, trip, at,
    fix: at === undefined ? undefined : fixAt(trip.fixes, at),
    notice: [
      read.stale ? fleetHeatmapStrings(viewerLocale()).stale(time(last.at)) : undefined,
      trip.truncated ? words.truncated(time(first.at)) : undefined,
    ].filter(Boolean).join(' ') || undefined,
  };
}

const PLAY_MS = 30_000;
const SPEEDS = [1, 4];

/** Play, pause and the time along the path, under the map. */
export function TripBar({ playback }: { playback: TripPlayback }) {
  const { trip, setAt } = playback;
  const zone = useWidgetTimeZone();
  const words = mapTripStrings();
  const [playing, setPlaying] = useState(false);
  const [speed, setSpeed] = useState(SPEEDS[0]!);
  const first = trip?.fixes[0];
  const last = trip?.fixes[trip.fixes.length - 1];
  const from = first?.at ?? 0;
  const to = last?.at ?? 0;
  const at = playback.at ?? to;

  useEffect(() => {
    if (!playing) return;
    if (at >= to) {
      setPlaying(false);
      return;
    }
    // Someone who asked for less motion sees one step a second in place of a glide.
    const every = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ? 1000 : 100;
    const timer = setTimeout(() => setAt(Math.min(to, at + ((to - from) * every * speed) / PLAY_MS)), every);
    return () => clearTimeout(timer);
  });

  if (!first || !last || first === last) return null;
  const time = (ms: number) => formatDateTime(new Date(ms).toISOString(), zone);
  const fix = fixAt(trip!.fixes, at)!;
  const step = Math.max(1000, (to - from) / 200);
  const button = { minHeight: 28, fontSize: fontVar('sm') } as const;
  return (
    <div style={{
      display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: spaceVar(1), padding: `2px ${spaceVar(2)}`,
      borderTop: `1px solid ${css('border')}`, fontSize: fontVar('sm'), flexShrink: 0,
    }}>
      <Button style={button} onClick={() => {
        if (!playing && at >= to) setAt(from);
        setPlaying(!playing);
      }}>{playing ? words.pause : words.play}</Button>
      <Button style={button} onClick={() => setSpeed(SPEEDS[(SPEEDS.indexOf(speed) + 1) % SPEEDS.length]!)}>{words.speed(speed)}</Button>
      <Slider aria-label={words.position} aria-valuetext={time(at)} min={from} max={to} step={step} value={at}
        style={{ flex: '1 1 8rem', width: 'auto' }}
        onValueChange={(next) => {
          setPlaying(false);
          setAt(next);
        }} />
      <span data-testid="map-trip-time" style={{ fontVariantNumeric: 'tabular-nums' }}>
        {time(fix.at)}{fix.speed != null && ` · ${words.speedValue(formatValue(fix.speed * 3.6, 0))}`}
      </span>
    </div>
  );
}

const PATH = 'dc-map-trip';

/** Draws the path, or takes it away when it has no lines. */
export function setTripLayer(map: MapLibreMap, lines: Trip['lines']) {
  const data = { type: 'Feature' as const, properties: {}, geometry: { type: 'MultiLineString' as const, coordinates: lines } };
  const source = map.getSource<GeoJSONSource>(PATH);
  if (source) {
    source.setData(data);
    return;
  }
  map.addSource(PATH, { type: 'geojson', data });
  // A light edge under a dark line reads on any basemap, light or dark.
  const layout = { 'line-cap': 'round', 'line-join': 'round' } as const;
  map.addLayer({ id: `${PATH}-edge`, source: PATH, type: 'line', layout, paint: { 'line-color': '#ffffff', 'line-width': 6 } });
  map.addLayer({ id: PATH, source: PATH, type: 'line', layout, paint: { 'line-color': '#1d4ed8', 'line-width': 3 } });
}
