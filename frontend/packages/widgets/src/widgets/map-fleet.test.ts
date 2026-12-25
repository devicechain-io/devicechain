// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';
import { clusterMapFixes, fencePolygon, fixAge, heightLabel } from './map-fleet';

it('clusters nearby fixes across a grid boundary regardless of poll order', () => {
  const fixes = [
    { key: 'remote', longitude: 100, latitude: 20 },
    { key: 'second', longitude: 41, latitude: 0 },
    { key: 'first', longitude: 39, latitude: 0 },
  ];
  const project = ({ longitude, latitude }: typeof fixes[number]) => ({ x: longitude, y: latitude });
  expect(clusterMapFixes(fixes, project)).toEqual([[fixes[2], fixes[1]], [fixes[0]]]);
  expect(clusterMapFixes([...fixes].reverse(), project)).toEqual(clusterMapFixes(fixes, project));
});

it('draws a geofence and its hole in the same world copy across the antimeridian', () => {
  const outer = [[179, 0], [-179, 0], [-179, 4], [179, 4], [179, 0]];
  const hole = [[-179.5, 1], [179.5, 1], [179.5, 2], [-179.5, 1]];
  const raw = (coordinates: number[][][]) => JSON.stringify({ kind: 'POLYGON_2D', geometry: { type: 'Polygon', coordinates } });
  expect(fencePolygon(raw([outer, hole]))?.coordinates).toEqual([
    [[179, 0], [181, 0], [181, 4], [179, 4], [179, 0]],
    [[180.5, 1], [179.5, 1], [179.5, 2], [180.5, 1]],
  ]);
  expect(fencePolygon(raw([outer.slice(1)]))).toBeUndefined();
});

it('distinguishes unknown fix time from a stale fix in each console locale', () => {
  const now = Date.parse('2026-12-20T13:00:00Z');
  for (const locale of ['en', 'es', 'zh-CN', 'de']) {
    const fresh = fixAge('2026-12-20T12:59:59Z', now, 1, locale);
    const stale = fixAge('2026-12-20T12:59:59Z', now + 1000, 1, locale);
    expect(fresh.split(' · ')).toHaveLength(2);
    expect(stale.split(' · ')).toHaveLength(3);
    expect(fixAge(null, now, 1, locale)).not.toBe(stale);
  }
  expect(fixAge('2026-12-20T12:50:00Z', now, 10, 'de')).toContain('Veraltete Position');
});

it('draws the footprint of a fence with a height range and names the range', () => {
  const geometry = { type: 'Polygon', coordinates: [[[0, 0], [1, 0], [1, 1], [0, 0]]] };
  const prism = JSON.stringify({ kind: 'POLYGON_2_5D', geometry, altitude: { minMeters: 0, maxMeters: 120 } });
  expect(fencePolygon(prism)?.coordinates).toEqual(geometry.coordinates);
  expect(heightLabel(prism)).toBe(' (0–120 m)');
  expect(heightLabel(JSON.stringify({ kind: 'POLYGON_2D', geometry }))).toBe('');
  expect(fencePolygon(JSON.stringify({ kind: 'VOXEL_3D', geometry }))).toBeUndefined();
});
