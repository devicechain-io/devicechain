// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql, isForbiddenError, isScopeUnsupportedError, type TypedDocument } from '@devicechain/client';

export interface MapEntityLocation {
  kind: 'asset' | 'area';
  token: string;
  name: string | null;
  latitude: number;
  longitude: number;
}

export interface MapEntityLocations {
  locations: readonly MapEntityLocation[];
  status: 'ready' | 'partial' | 'forbidden' | 'unavailable';
}

export interface MapGeofence {
  token: string;
  name: string | null;
  geometry: string;
}

const MAP_GEOFENCES = `query DashboardMapGeofences($tokens: [String!]!) {
  geoFencesByToken(tokens: $tokens) { token name geometry }
}` as TypedDocument<{ geoFencesByToken: MapGeofence[] }, { tokens: readonly string[] }>;

export async function fetchMapGeofences(tokens: readonly string[]): Promise<MapGeofence[]> {
  const data = await gql('device-management', MAP_GEOFENCES, { tokens });
  const selected = new Set(tokens);
  return data.geoFencesByToken.filter((fence) => selected.has(fence.token));
}

interface Coordinates {
  latitude: number;
  longitude: number;
}

type Entity = { token: string; name: string | null };
type Page<T> = { results: T[]; pagination: { totalRecords: number } };
type Criteria = { criteria: { pageNumber: number; pageSize: number } };

const ASSETS = `query DashboardMapAssets($criteria: AssetSearchCriteria!) {
  assets(criteria: $criteria) {
    results { token name positionWithheld installedPosition { latitude longitude } }
    pagination { totalRecords }
  }
}` as TypedDocument<{ assets: Page<Entity & { positionWithheld: boolean; installedPosition: Coordinates | null }> }, Criteria>;

const AREAS = `query DashboardMapAreas($criteria: AreaSearchCriteria!) {
  areas(criteria: $criteria) {
    results { token name boundaryFence { geometry } }
    pagination { totalRecords }
  }
}` as TypedDocument<{ areas: Page<Entity & { boundaryFence: { geometry: string } | null }> }, Criteria>;

// Areas expose boundaries. Place the marker on the first served outer-ring vertex,
// including for antimeridian polygons, and identify it as a boundary marker.
function boundaryPoint(raw: string): Coordinates | null {
  try {
    const fence = JSON.parse(raw);
    const vertex: unknown = fence?.geometry?.coordinates?.[0]?.[0];
    if (!['POLYGON_2D', 'POLYGON_2_5D'].includes(fence?.kind) || fence.geometry?.type !== 'Polygon' ||
        !Array.isArray(vertex) || vertex.length !== 2) return null;
    const [longitude, latitude] = vertex;
    if (!Number.isFinite(latitude) || Math.abs(latitude) > 90 ||
        !Number.isFinite(longitude) || Math.abs(longitude) > 180) return null;
    return { latitude, longitude };
  } catch {
    return null;
  }
}

export async function fetchMapEntityLocations(): Promise<MapEntityLocations> {
  // The area page includes fence geometry. Cap the response and use viewer-scoped
  // totals to make truncation visible.
  const [assets, areas] = await Promise.allSettled([
    gql('device-management', ASSETS, { criteria: { pageNumber: 1, pageSize: 200 } }),
    gql('device-management', AREAS, { criteria: { pageNumber: 1, pageSize: 50 } }),
  ]);
  const locations: MapEntityLocation[] = [];
  let incomplete = false;
  if (assets.status === 'fulfilled') {
    const page = assets.value.assets;
    incomplete ||= page.pagination.totalRecords > page.results.length;
    for (const { token, name, positionWithheld, installedPosition } of page.results) {
      if (positionWithheld) incomplete = true;
      else if (installedPosition) locations.push({ kind: 'asset', token, name, ...installedPosition });
    }
  }
  if (areas.status === 'fulfilled') {
    const page = areas.value.areas;
    incomplete ||= page.pagination.totalRecords > page.results.length;
    for (const { token, name, boundaryFence } of page.results) {
      if (!boundaryFence) continue;
      const point = boundaryPoint(boundaryFence.geometry);
      if (point) locations.push({ kind: 'area', token, name, ...point });
      else incomplete = true;
    }
  }
  if (assets.status === 'rejected' && areas.status === 'rejected') {
    const denied = (err: unknown) => isForbiddenError(err) || isScopeUnsupportedError(err);
    return { locations, status: denied(assets.reason) && denied(areas.reason) ? 'forbidden' : 'unavailable' };
  }
  return { locations, status: incomplete || assets.status === 'rejected' || areas.status === 'rejected' ? 'partial' : 'ready' };
}
