// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useContext, useEffect, useState } from 'react';
import { ageSeconds, formatAge, isStale, viewerLocale } from '@devicechain/widget-sdk';
import type { MapGeofence } from '@devicechain/dashboards';
import type { GeoJSONSource, Map as MapLibreMap } from 'maplibre-gl';

import { MapDataSourceContext } from '../map-runtime-context';

interface Position {
  key: string;
  longitude: number;
  latitude: number;
}

const CLUSTER_RADIUS = 40;

/** Match nearby fixes to a fixed screen-space anchor, checking across grid boundaries. */
export function clusterMapFixes<T extends Position>(
  positions: readonly T[],
  project: (position: T) => { x: number; y: number },
): T[][] {
  const cells = new Map<string, { x: number; y: number; members: T[] }[]>();
  const groups: T[][] = [];
  for (const position of [...positions].sort((a, b) => a.key < b.key ? -1 : Number(a.key > b.key))) {
    const { x, y } = project(position);
    const col = Math.floor(x / CLUSTER_RADIUS);
    const row = Math.floor(y / CLUSTER_RADIUS);
    let nearest: T[] | undefined;
    let distance = CLUSTER_RADIUS ** 2;
    for (let dx = -1; dx <= 1; dx++) {
      for (let dy = -1; dy <= 1; dy++) {
        for (const anchor of cells.get(`${col + dx}:${row + dy}`) ?? []) {
          const squared = (x - anchor.x) ** 2 + (y - anchor.y) ** 2;
          if (squared < distance) {
            nearest = anchor.members;
            distance = squared;
          }
        }
      }
    }
    if (nearest) {
      nearest.push(position);
    } else {
      const members = [position];
      groups.push(members);
      const cell = `${col}:${row}`;
      const anchors = cells.get(cell) ?? [];
      anchors.push({ x, y, members });
      cells.set(cell, anchors);
    }
  }
  return groups;
}

export function longitudeNear(longitude: number, reference: number): number {
  return longitude + 360 * Math.round((reference - longitude) / 360);
}

const SOURCE = 'dc-map-geofences';
const MAX_FENCES = 100;

// The heights of a fence that has them, for its label: the map draws only the footprint.
export function heightLabel(raw: string): string {
  const { altitude } = JSON.parse(raw) as { altitude?: { minMeters: number; maxMeters: number } };
  return altitude ? ` (${altitude.minMeters}–${altitude.maxMeters} m)` : '';
}

// Current fence documents use the same Polygon envelope as area boundaries. Preserve
// every ring, including holes, and keep date-line edges in the same world copy.
export function fencePolygon(raw: string) {
  try {
    const envelope = JSON.parse(raw);
    const polygon = envelope?.geometry;
    if (!['POLYGON_2D', 'POLYGON_2_5D'].includes(envelope?.kind) || polygon?.type !== 'Polygon' ||
        !Array.isArray(polygon.coordinates) || polygon.coordinates.length === 0) return undefined;
    const coordinates: [number, number][][] = [];
    for (const ring of polygon.coordinates) {
      if (!Array.isArray(ring) || ring.length < 4) return undefined;
      const positions: [number, number][] = [];
      for (const point of ring) {
        if (!Array.isArray(point) || point.length < 2) return undefined;
        const [longitude, latitude] = point;
        if (!Number.isFinite(longitude) || Math.abs(longitude) > 180 ||
            !Number.isFinite(latitude) || Math.abs(latitude) > 90) return undefined;
        const reference = positions[positions.length - 1]?.[0] ?? coordinates[0]?.[0][0] ?? longitude;
        positions.push([longitudeNear(longitude, reference), latitude]);
      }
      const [longitude, latitude] = positions[0];
      const last = positions[positions.length - 1];
      if (longitude !== last[0] || latitude !== last[1]) return undefined;
      coordinates.push(positions);
    }
    return { type: 'Polygon' as const, coordinates };
  } catch {
    return undefined;
  }
}

type FenceGeometry = NonNullable<ReturnType<typeof fencePolygon>>;
type FenceFeature = { type: 'Feature'; properties: { name: string }; geometry: FenceGeometry };
type FenceData = { type: 'FeatureCollection'; features: FenceFeature[] };

export function useMapGeofences(configuredTokens: string | undefined) {
  const source = useContext(MapDataSourceContext);
  const key = [...new Set(configuredTokens?.split(',').map((token) => token.trim()).filter(Boolean))].sort().join(',');
  const [snapshot, setSnapshot] = useState<{ key: string; source: typeof source; fences: readonly MapGeofence[] }>();

  useEffect(() => {
    setSnapshot(undefined);
    if (!source?.readMapGeofences || !key) return;
    let active = true;
    let timer: ReturnType<typeof setTimeout>;
    const tokens = key.split(',').slice(0, MAX_FENCES);
    const poll = async () => {
      let fences: readonly MapGeofence[] = [];
      try {
        // Use the host's authorized reader on every poll, including after fence edits.
        fences = await source.readMapGeofences!(tokens);
      } catch {
        // A refusal or failed read withdraws the previously rendered geometry.
      }
      if (!active) return;
      setSnapshot({ key, source, fences });
      timer = setTimeout(() => void poll(), 60_000);
    };
    void poll();
    return () => {
      active = false;
      clearTimeout(timer);
    };
  }, [source, key]);

  if (!key) return undefined;
  const current = snapshot?.key === key && snapshot.source === source ? snapshot.fences : undefined;
  const selected = new Set(key.split(','));
  const features: FenceFeature[] = [];
  for (const fence of current ?? []) {
    if (!selected.delete(fence.token)) continue;
    const geometry = fencePolygon(fence.geometry);
    if (geometry) features.push({ type: 'Feature', properties: { name: (fence.name || fence.token) + heightLabel(fence.geometry) }, geometry });
  }
  return {
    data: { type: 'FeatureCollection', features } satisfies FenceData,
    loading: Boolean(source?.readMapGeofences && !current),
    incomplete: features.length < key.split(',').length,
  };
}

export function setGeofenceLayer(map: MapLibreMap, data: FenceData) {
  const source = map.getSource<GeoJSONSource>(SOURCE);
  if (source?.type === 'geojson') {
    source.setData(data);
    return;
  }
  map.addSource(SOURCE, { type: 'geojson', data });
  map.addLayer({ id: SOURCE, source: SOURCE, type: 'fill', paint: {
    'fill-color': '#3b82f6', 'fill-opacity': 0.19,
  } });
  map.addLayer({ id: `${SOURCE}-outline`, source: SOURCE, type: 'line', paint: {
    'line-color': '#172554', 'line-width': 4,
  } });
  map.addLayer({ id: `${SOURCE}-edge`, source: SOURCE, type: 'line', paint: {
    'line-color': '#bfdbfe', 'line-width': 2,
  } });
}

export function fixAge(occurredTime: string | null | undefined, now: number, staleAfter: number, locale = viewerLocale()) {
  const words = fleetMapWords(locale);
  const time = Date.parse(occurredTime ?? '');
  if (!Number.isFinite(time)) return words.unknownAge;
  const age = ageSeconds(time, now);
  return [words.fix, formatAge(age, locale), isStale(age, staleAfter) ? words.stale : undefined].filter(Boolean).join(' · ');
}

export function fleetMapWords(locale = viewerLocale()) {
  switch (locale?.toLowerCase().split('-')[0]) {
    case 'es': return {
      cluster: (count: string) => `Dispositivos en este grupo (${count})`,
      close: 'Cerrar grupo', fix: 'Última posición', stale: 'Posición desactualizada',
      unknownAge: 'Se desconoce la hora de la posición', loadingFences: 'Cargando geocercas',
      unavailableFences: 'Hay geocercas seleccionadas no disponibles', fences: 'Geocercas',
    };
    case 'zh': return {
      cluster: (count: string) => `此组中的设备（${count}）`,
      close: '关闭设备组', fix: '最新位置', stale: '位置已过时',
      unknownAge: '位置记录时间未知', loadingFences: '正在加载地理围栏',
      unavailableFences: '部分所选地理围栏不可用', fences: '地理围栏',
    };
    case 'de': return {
      cluster: (count: string) => `Geräte in dieser Gruppe (${count})`,
      close: 'Gruppe schließen', fix: 'Letzte Position', stale: 'Veraltete Position',
      unknownAge: 'Zeitpunkt der Position unbekannt', loadingFences: 'Geozäune werden geladen',
      unavailableFences: 'Ausgewählte Geozäune sind teilweise nicht verfügbar', fences: 'Geozäune',
    };
    default: return {
      cluster: (count: string) => `Devices in this cluster (${count})`,
      close: 'Close cluster', fix: 'Last fix', stale: 'Stale fix',
      unknownAge: 'Fix time unknown', loadingFences: 'Loading geofences',
      unavailableFences: 'Some selected geofences are unavailable', fences: 'Geofences',
    };
  }
}
