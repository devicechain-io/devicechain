// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { CORRIDOR_3D, PRISM_3D, checkZone, localShapeOf, newPoint, toZoneDocument, zoneOf, type ZoneDraft } from './zone';
import { fitView, gridStep, inView, toMetres } from './view';

const frame = { token: 'dock', revision: 4, latitude: 40.1, longitude: -74.2, elevationMeters: 3, yawDegrees: 12.5 };
const outline = { type: 'Polygon', coordinates: [[[0, 0], [1, 0], [1, 1], [0, 0]]] };
const prism = { kind: PRISM_3D, geometry: outline, zone: { frame, points: [[0, 0], [30.25, 0], [30, 18]], minZ: -1.5, maxZ: 9 } };
const corridor = { kind: CORRIDOR_3D, geometry: outline, zone: { frame, points: [[0, 0, 2], [20, 5, 2.75], [20, 5, 40]], radius: 1.5 } };
const read = (doc: object) => zoneOf(JSON.stringify(doc));

const draft = (points: number[][], over: Partial<ZoneDraft> = {}): ZoneDraft => ({
  kind: points[0]?.length === 3 ? CORRIDOR_3D : PRISM_3D, frame: 'dock', minZ: '0', maxZ: '5', radius: '1',
  points: points.map(([x, y, z]) => newPoint(String(x), String(y), z === undefined ? '' : String(z))), ...over,
});

describe('the zone document', () => {
  it.each([prism, corridor])('comes back from the editor as it was stored', (doc) => {
    const { frame: _, ...shape } = doc.zone;
    expect(JSON.parse(toZoneDocument(read(doc)!.draft, 4))).toEqual({ kind: doc.kind, zone: { frame: { token: 'dock', revision: 4 }, ...shape } });
  });

  it('is not read when a save would lose or change part of it', () => {
    const zone = prism.zone;
    for (const doc of [
      { ...prism, note: 1 },
      { ...prism, zone: { ...zone, holes: [] } },
      { ...prism, zone: { ...zone, frame: { ...frame, scale: 2 } } },
      { ...prism, zone: { ...zone, points: [[0, 0, 1], ...zone.points] } },
      { ...corridor, zone: { ...corridor.zone, points: [[0, 0], [1, 1]] } },
      { ...prism, zone: { ...zone, maxZ: '9' } },
      { ...prism, kind: 'VOXEL_3D' },
    ]) expect(read(doc), JSON.stringify(doc)).toBeNull();
    expect(zoneOf('{')).toBeNull();
  });
});

describe('checkZone', () => {
  it.each<[string, ZoneDraft]>([
    ['frame', draft([[0, 0], [9, 0], [9, 9]], { frame: '' })],
    ['tooFew', draft([[0, 0], [9, 0]])],
    ['tooMany', draft(Array.from({ length: 65 }, (_, i) => [i, i * i]))],
    ['number', draft([[0, 0], [9, 0], [9, NaN]])],
    ['heights', draft([[0, 0], [9, 0], [9, 9]], { minZ: '5' })],
    ['reach', draft([[0, 0], [9_000, 0], [9_000, 9_000]])],
    ['repeated', draft([[0, 0], [9, 0], [9, 0.0001], [9, 9]])],
    ['crossing', draft([[0, 0], [9, 9], [9, 0], [0, 9]])],
    ['doublesBack', draft([[0, 0], [9, 0], [4, 0], [4, 9]])],
    ['radius', draft([[0, 0, 0], [9, 0, 0]], { radius: '0.05' })],
    ['repeated', draft([[0, 0, 0], [0, 0, 0]])],
    ['reach', draft([[0, 0, 0], [0, 0, 9_999.5]])],
  ])('names %s', (problem, zone) => expect(checkZone(zone)).toBe(problem));

  it('accepts a shaft that only climbs, and an outline drawn either way round', () => {
    expect(checkZone(draft([[4, 4, 0], [4, 4, 30]]))).toBeNull();
    expect(checkZone(draft([[0, 0], [9, 0], [9, 9], [4, 4]]))).toBeNull();
    expect(checkZone(draft([[4, 4], [9, 9], [9, 0], [0, 0]]))).toBeNull();
  });
});

it('gives the extent of every shape in a local frame, a turned box and the radius included', () => {
  expect(localShapeOf(CORRIDOR_3D, JSON.stringify(corridor))?.extent).toEqual({ minX: -1.5, maxX: 21.5, minY: -1.5, maxY: 6.5, minZ: 0.5, maxZ: 41.5 });
  expect(localShapeOf(PRISM_3D, JSON.stringify(prism))?.extent).toEqual({ minX: 0, maxX: 30.25, minY: 0, maxY: 18, minZ: -1.5, maxZ: 9 });
  const box = { kind: 'BOX_3D', geometry: outline, box: { frame, center: { x: 10, y: 0, z: 3 }, headingDegrees: 90, size: { depth: 2, width: 8, height: 6 } } };
  const extent = localShapeOf('BOX_3D', JSON.stringify(box))!.extent;
  expect([extent.minX, extent.maxX, extent.minY, extent.maxY, extent.minZ, extent.maxZ].map((v) => Number(v.toFixed(9)))).toEqual([9, 11, -4, 4, 0, 6]);
  expect(localShapeOf('POLYGON_2D', JSON.stringify({ kind: 'POLYGON_2D', geometry: outline }))).toBeNull();
});

it('places a pointer in metres with y upwards, and keeps the grid readable at any scale', () => {
  const view = { x: 10, y: 5, span: 40 };
  const box = { left: 100, top: 50, width: 400, height: 400 };
  expect(toMetres(view, box, { clientX: 300, clientY: 250 })).toEqual({ x: 10, y: 5 });
  expect(toMetres(view, box, { clientX: 500, clientY: 50 })).toEqual({ x: 30, y: 25 });
  expect([1, 40, 130, 26_000].map(gridStep)).toEqual([0.2, 10, 50, 5000]);
  expect(inView(fitView([{ x: -3, y: 8 }, { x: 40, y: 9 }], 2), { x: 42, y: 11 })).toBe(true);
});
