// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A geofence that is a prism or a corridor in a local frame: what the editor holds, the document it
// becomes, and what can be said about it before the server looks. The server decides.

import { BOX_3D, segmentsIntersect } from '../geometry';
import { boxOf, samePlacement, type Placement } from '../box';

export const PRISM_3D = 'PRISM_3D';
export const CORRIDOR_3D = 'CORRIDOR_3D';
export type ZoneKind = typeof PRISM_3D | typeof CORRIDOR_3D;

export const isZoneKind = (kind: string): kind is ZoneKind => kind === PRISM_3D || kind === CORRIDOR_3D;

/** The server's limits, in metres. */
export const MAX_POINTS = 64;
export const REACH = 10_000;
export const MIN_RADIUS = 0.1;
export const MAX_RADIUS = 100;

/** A corner or waypoint as typed. A corner has no height of its own, and its z stays empty. */
export interface ZonePoint {
  id: number;
  x: string;
  y: string;
  z: string;
}

export interface ZoneDraft {
  kind: ZoneKind;
  frame: string;
  points: ZonePoint[];
  minZ: string;
  maxZ: string;
  radius: string;
}

/** The placement a stored zone keeps, whatever happens to its frame later. */
export type FrozenPlacement = Placement & { revision: number };
export interface SavedZone {
  draft: ZoneDraft;
  placement: FrozenPlacement;
}

let lastId = 0;
export const newPoint = (x: string, y: string, z: string): ZonePoint => ({ id: ++lastId, x, y, z });

export const emptyZone = (kind: ZoneKind): ZoneDraft => ({ kind, frame: '', points: [], minZ: '', maxZ: '', radius: '' });

const FRAME_KEYS = ['token', 'revision', 'latitude', 'longitude', 'elevationMeters', 'yawDegrees'];
const only = (value: object, keys: string[]) => Object.keys(value).every((key) => keys.includes(key));
const finite = (values: unknown[]) => values.every((v) => typeof v === 'number' && Number.isFinite(v));

/**
 * The stored zone of a fence. Null for anything this editor could not write back unchanged, a field
 * it does not know included: such a fence stays read-only.
 */
export function zoneOf(raw: string): SavedZone | null {
  try {
    const { kind, zone, ...rest } = JSON.parse(raw);
    if (!isZoneKind(kind) || !only(rest, ['geometry'])) return null;
    const prism = kind === PRISM_3D;
    const { frame, points, minZ, maxZ, radius } = zone;
    if (!only(zone, prism ? ['frame', 'points', 'minZ', 'maxZ'] : ['frame', 'points', 'radius'])) return null;
    if (!only(frame, FRAME_KEYS) || typeof frame.token !== 'string' || !finite(FRAME_KEYS.slice(1).map((key) => frame[key]))) return null;
    if (!finite(prism ? [minZ, maxZ] : [radius]) || !Array.isArray(points)) return null;
    if (!points.every((p) => Array.isArray(p) && p.length === (prism ? 2 : 3) && finite(p))) return null;
    return {
      draft: {
        kind,
        frame: frame.token,
        points: points.map(([x, y, z]) => newPoint(String(x), String(y), prism ? '' : String(z))),
        minZ: prism ? String(minZ) : '',
        maxZ: prism ? String(maxZ) : '',
        radius: prism ? '' : String(radius),
      },
      placement: frame,
    };
  } catch {
    return null;
  }
}

/** The document to save. The server adds the frame's placement and the outline on the map. */
export function toZoneDocument(draft: ZoneDraft, revision: number): string {
  const prism = draft.kind === PRISM_3D;
  return JSON.stringify({
    kind: draft.kind,
    zone: {
      frame: { token: draft.frame, revision },
      points: draft.points.map((p) => (prism ? [p.x, p.y] : [p.x, p.y, p.z]).map(Number)),
      ...(prism ? { minZ: Number(draft.minZ), maxZ: Number(draft.maxZ) } : { radius: Number(draft.radius) }),
    },
  });
}

/** Whether two drafts describe one shape in one frame. */
export const sameZone = (a: ZoneDraft, b: ZoneDraft) => toZoneDocument(a, 0) === toZoneDocument(b, 0);

/** Whether two stored zones are one: the same shape, kept at the same place by the same frame revision. */
export const sameSaved = (a: SavedZone, b: SavedZone) =>
  sameZone(a.draft, b.draft) && a.placement.revision === b.placement.revision && samePlacement(a.placement, b.placement);

const number = (text: string) => (text.trim() === '' ? NaN : Number(text));

/** The points that can be drawn, so an unfinished row leaves a gap in the list and not in the plan. */
export function placed(draft: ZoneDraft): { id: number; index: number; x: number; y: number; z: number }[] {
  return draft.points
    .map((p, index) => ({ id: p.id, index, x: number(p.x), y: number(p.y), z: number(p.z) }))
    .filter((p) => Number.isFinite(p.x) && Number.isFinite(p.y));
}

/** The numbers of all the points at one place on the plan: a waypoint above another would hide it. */
export const numbersAt = (points: ReturnType<typeof placed>, at: { x: number; y: number }) =>
  points.filter((p) => p.x === at.x && p.y === at.y).map((p) => p.index + 1).join(', ');

export type ZoneProblem =
  | 'frame' | 'tooFew' | 'tooMany' | 'number' | 'reach' | 'repeated' | 'crossing' | 'doublesBack' | 'heights' | 'radius';

/** The first thing that keeps the zone from being reviewed, or null. */
export function checkZone(draft: ZoneDraft): ZoneProblem | null {
  const prism = draft.kind === PRISM_3D;
  if (!draft.frame) return 'frame';
  if (draft.points.length < (prism ? 3 : 2)) return 'tooFew';
  if (draft.points.length > MAX_POINTS) return 'tooMany';
  const points = draft.points.map((p) => (prism ? [p.x, p.y] : [p.x, p.y, p.z]).map(number));
  if (!points.flat().every(Number.isFinite)) return 'number';
  if (prism) {
    const [low, high] = [number(draft.minZ), number(draft.maxZ)];
    if (!(low < high && low >= -REACH && high <= REACH)) return 'heights';
  } else if (!(number(draft.radius) >= MIN_RADIUS && number(draft.radius) <= MAX_RADIUS)) return 'radius';
  if (points.some((p) => Math.hypot(...p) > REACH - (prism ? 0 : number(draft.radius)))) return 'reach';
  if (!prism) {
    return points.some((p, i) => i > 0 && p.every((v, axis) => v === points[i - 1][axis])) ? 'repeated' : null;
  }
  // The outline is judged on whole millimetres, as the server judges it.
  const ring = points.map(([x, y]) => ({ lng: Math.round(x * 1000), lat: Math.round(y * 1000) }));
  const at = (i: number) => ring[(i + ring.length) % ring.length];
  if (new Set(ring.map((p) => `${p.lng} ${p.lat}`)).size < ring.length) return 'repeated';
  for (let i = 0; i < ring.length; i++) {
    const [a, b, c] = [at(i - 1), at(i), at(i + 1)];
    const [ux, uy, vx, vy] = [b.lng - a.lng, b.lat - a.lat, c.lng - b.lng, c.lat - b.lat];
    if (ux * vy === uy * vx && ux * vx + uy * vy < 0) return 'doublesBack';
  }
  for (let i = 0; i < ring.length; i++) {
    for (let j = i + 2; j < ring.length; j++) {
      if (i === 0 && j === ring.length - 1) continue;
      if (segmentsIntersect(at(i), at(i + 1), at(j), at(j + 1))) return 'crossing';
    }
  }
  return null;
}

/** A shape's own extent in its frame. */
export interface Extent {
  minX: number;
  maxX: number;
  minY: number;
  maxY: number;
  minZ: number;
  maxZ: number;
}

/** The extent of a complete zone, the corridor's radius included. */
function zoneExtent(draft: ZoneDraft): Extent {
  const points = placed(draft);
  const r = Number(draft.radius);
  const span = (values: number[]) => [Math.min(...values) - r, Math.max(...values) + r];
  const [minX, maxX] = span(points.map((p) => p.x));
  const [minY, maxY] = span(points.map((p) => p.y));
  const [minZ, maxZ] = draft.kind === PRISM_3D ? [Number(draft.minZ), Number(draft.maxZ)] : span(points.map((p) => p.z));
  return { minX, maxX, minY, maxY, minZ, maxZ };
}

/** The frame, placement and extent of any fence that lies in a local frame; null for the others. */
export function localShapeOf(kind: string, raw: string): { frame: string; placement: Placement; extent: Extent } | null {
  if (kind === BOX_3D) {
    const box = boxOf(raw);
    if (!box) return null;
    const { frame, ...numbers } = box.draft;
    const n = (key: keyof typeof numbers) => Number(numbers[key]);
    const turn = (n('heading') * Math.PI) / 180;
    const [sin, cos] = [Math.abs(Math.sin(turn)), Math.abs(Math.cos(turn))];
    const [halfX, halfY] = [(n('width') * cos + n('depth') * sin) / 2, (n('width') * sin + n('depth') * cos) / 2];
    return {
      frame,
      placement: box.placement,
      extent: {
        minX: n('x') - halfX, maxX: n('x') + halfX, minY: n('y') - halfY, maxY: n('y') + halfY,
        minZ: n('z') - n('height') / 2, maxZ: n('z') + n('height') / 2,
      },
    };
  }
  const zone = zoneOf(raw);
  return zone && { frame: zone.draft.frame, placement: zone.placement, extent: zoneExtent(zone.draft) };
}
