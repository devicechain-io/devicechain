// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The equipment on a plan: where it stands, how it is turned and how large it is. The rules are the
// server's own, so that what it would refuse is said before the plan is saved.
import type { Floor, PlanDocument, PlanWork } from './plan-document';
import { holds, isBlank } from './rings';
import { mm, type Point } from './transform';

export const KINDS = ['pump', 'fan', 'valve', 'tank'] as const;
export type Kind = (typeof KINDS)[number];
export type Metres3 = readonly [number, number, number];

export interface Equipment {
  key: string;
  label: string;
  kind: Kind;
  floorKey: string;
  /** Follows from the place when the plan is saved. */
  roomKey: string;
  /** The middle of its underside: right, ahead, above the floor. Not a number while a field is empty. */
  base: Metres3;
  /** Clockwise from ahead. */
  yawDegrees: number;
  /** Width, depth and height before it is turned. */
  size: Metres3;
  /** The device and metric it shows. Kept as it is. */
  binding: Record<string, unknown>;
}

/** A pipe between two of them. Kept as it is, and gone when one of its ends is. */
export interface Pipe {
  key: string;
  label: string;
  floorKey: string;
  from: { equipmentKey: string };
  to: { equipmentKey: string };
}

export const MAX_EQUIPMENT = 200;
/** Metres, for every side. */
export const SIDES = [0.1, 10] as const;
const SIZES: Record<Kind, Metres3> = { pump: [0.6, 1, 0.6], fan: [1, 1, 1], valve: [0.3, 0.3, 0.4], tank: [1.5, 1.5, 2] };

/** Without a place yet and without a device. What it reads is written out as the server would fill it in. */
export const newEquipment = (kind: Kind, label: string, { key, height }: Floor): Equipment => ({
  key: `equipment-${crypto.randomUUID().slice(0, 8)}`, label, kind, floorKey: key, roomKey: '', base: [NaN, NaN, 0], yawDegrees: 0,
  size: [SIZES[kind][0], SIZES[kind][1], height >= SIDES[0] ? Math.min(SIZES[kind][2], height) : SIZES[kind][2]],
  binding: { metricKey: '', onAt: 1, thresholds: [], staleAfterSeconds: 180 },
});

/** What a drawing needs of it. */
export type Shape = Pick<Equipment, 'base' | 'size' | 'yawDegrees'>;
const placeOf = ({ base: [x, y] }: Shape): Point => [x, y];
export const isPlaced = (body: Shape) => !isBlank(placeOf(body));

/** The room it stands in: the one it was in while that still holds it, so that a shared wall changes nothing. */
export function roomOf(body: Equipment, { rooms }: Floor) {
  const around = isPlaced(body) ? rooms.filter(({ polygon }) => holds(polygon, placeOf(body))) : [];
  return around.find(({ key }) => key === body.roomKey) ?? around[0];
}

const mm3 = ([a, b, c]: Metres3): Metres3 => [mm(a), mm(b), mm(c)];
/** As the server stores it: whole millimetres, and the room that follows from the place. */
export const settledBody = (body: Equipment, floor: Floor): Equipment => ({
  ...body, label: body.label.trim(), base: mm3(body.base), size: mm3(body.size), roomKey: roomOf(body, floor)?.key ?? body.roomKey,
});

export type EquipmentProblem = 'place' | 'label' | 'size' | 'direction' | 'up' | 'high' | 'room';
export function equipmentProblem(body: Equipment, floor: Floor): EquipmentProblem | null {
  const [up, high] = [mm(body.base[2]), mm(body.size[2])];
  if (!isPlaced(body)) return 'place';
  if (!body.label.trim()) return 'label';
  if (!body.size.every((side) => mm(side) >= SIDES[0] && mm(side) <= SIDES[1])) return 'size';
  if (!(body.yawDegrees >= 0 && body.yawDegrees < 360)) return 'direction';
  if (!(up >= 0)) return 'up';
  if (mm(up + high) > mm(floor.height)) return 'high';
  return roomOf(body, floor) ? null : 'room';
}

export function wrongEquipment({ floors, equipment = [] }: PlanDocument): { of: Floor; body: Equipment } | undefined {
  return equipment.flatMap((body) => {
    const of = floors.find(({ key }) => key === body.floorKey);
    return of && equipmentProblem(body, of) ? [{ of, body }] : [];
  })[0];
}

/**
 * Its outline and the middle of its front, in the plan's metres. This is the only place that turns it: how
 * the picture lies is added where metres become pixels.
 */
export function footprint({ base: [x, y], size: [width, depth], yawDegrees }: Shape): { ring: Point[]; front: Point } {
  const turn = (yawDegrees * Math.PI) / 180;
  const at = (right: number, ahead: number): Point => [x + right * Math.cos(turn) + ahead * Math.sin(turn), y - right * Math.sin(turn) + ahead * Math.cos(turn)];
  return { ring: [at(-width / 2, -depth / 2), at(width / 2, -depth / 2), at(width / 2, depth / 2), at(-width / 2, depth / 2)], front: at(0, depth / 2) };
}

/** Whether there is an outline to draw. */
export const isDrawable = (body: Shape) => isPlaced(body) && body.size[0] > 0 && body.size[1] > 0 && Number.isFinite(body.yawDegrees);

/** The one meant by a point: the smallest that covers it, else the nearest within reach. */
export function equipmentAt<S extends Shape>(bodies: readonly S[], point: Point, reach: number): S | undefined {
  const area = ({ size: [width, depth] }: Shape) => width * depth;
  const far = ({ base: [x, y] }: Shape) => Math.hypot(x - point[0], y - point[1]);
  const drawn = bodies.filter(isDrawable);
  return drawn.filter((body) => holds(footprint(body).ring, point)).sort((a, b) => area(a) - area(b))[0]
    ?? drawn.filter((body) => far(body) <= reach).sort((a, b) => far(a) - far(b))[0];
}

export const pipesOf = ({ pipes = [] }: PlanDocument, key: string) => pipes.filter(({ from, to }) => from.equipmentKey === key || to.equipmentKey === key);

/**
 * Changes what stands in the building and nothing else. A plan with equipment has version 3. When the last of
 * it goes from a plan the server does not have as version 3 yet, the plan is again what it was.
 */
export function withEquipment(work: PlanWork, change: (equipment: Equipment[]) => Equipment[]): PlanWork {
  const { equipment: before = [], pipes, ...rest } = work.plan;
  const equipment = change(before);
  const there = new Set(equipment.map(({ key }) => key));
  const left = pipes?.filter(({ from, to }) => there.has(from.equipmentKey) && there.has(to.equipmentKey));
  if (equipment.length === 0 && work.saved.schemaVersion !== 3) return { ...work, plan: { ...rest, schemaVersion: rest.floors.length === 1 ? 1 : 2 } };
  return { ...work, plan: { ...rest, schemaVersion: 3, equipment, ...(left && { pipes: left }) } };
}
