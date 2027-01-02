// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The equipment on a plan: where it stands, how it is turned and how large it is. The rules are the
// server's own, so that what it would refuse is said before the plan is saved.
import type { SeverityLevel } from '@devicechain/widget-sdk/thresholds';
import type { Floor, PlanDocument, PlanWork } from './plan-document';
import { holds, isBlank } from './rings';
import { mm, reachesOutside, type Point } from './transform';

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
  /** The device and metric it shows. */
  binding: Binding;
}

/** From this value on, up to the next one, the reading is at this level. */
export interface Limit {
  value: number;
  level: SeverityLevel;
}

export interface Binding {
  /** By number and ID: a new device with an old ID is another device. */
  device?: { id: string; token: string };
  /** Empty until someone chose one. It is never chosen for them. */
  metricKey: string;
  onAt?: number;
  thresholds: Limit[];
  staleAfterSeconds: number;
  /** The scale of a tank, and of nothing else. */
  min?: number;
  max?: number;
}

export const PORTS = ['in', 'out'] as const;
export type Port = (typeof PORTS)[number];

/** Both are empty until someone chose them. */
export interface PipeEnd {
  equipmentKey: string;
  port: Port | '';
}

/** A pipe between two of them, on one floor. Where it starts and ends follows from them: only its bends have places. */
export interface Pipe {
  key: string;
  label: string;
  floorKey: string;
  diameter: number;
  from: PipeEnd;
  to: PipeEnd;
  bends: Metres3[];
  binding: Binding;
}

export const MAX_EQUIPMENT = 200;
/** Metres, for every side. */
export const SIDES = [0.1, 10] as const;
const SIZES: Record<Kind, Metres3> = { pump: [0.6, 1, 0.6], fan: [1, 1, 1], valve: [0.3, 0.3, 0.4], tank: [1.5, 1.5, 2] };

/** Without a device, written out as the server would fill it in. */
const NO_BINDING: Binding = { metricKey: '', onAt: 1, thresholds: [], staleAfterSeconds: 180 };
export const MAX_LIMITS = 8;
export const NEW_LIMIT: Limit = { value: NaN, level: 'warning' };
/** Seconds after which a reading no longer speaks for now. */
export const STALE = [60, 86_400] as const;

/** Whether the server takes this name: it counts characters, not their parts. */
export const isMetric = (key: string) => [...key].length <= 128 && !key.includes('\0');

export type BindingProblem = 'metric' | 'scale' | 'onAt' | 'stale' | 'limits';
export function bindingProblem(kind: Kind | 'pipe', { device, metricKey, onAt, thresholds, staleAfterSeconds: stale, min, max }: Binding): BindingProblem | null {
  if ((device && !metricKey.trim()) || !isMetric(metricKey)) return 'metric';
  if (kind === 'tank' && (device || min !== undefined || max !== undefined) && !(min! < max!)) return 'scale';
  if (onAt !== undefined && !Number.isFinite(onAt)) return 'onAt';
  if (!(Number.isInteger(stale) && stale >= STALE[0] && stale <= STALE[1])) return 'stale';
  return thresholds.every(({ value }, i) => Number.isFinite(value) && thresholds.findIndex((other) => other.value === value) === i) ? null : 'limits';
}

/** Another device has other metrics: which one counts is asked again. */
export const linkedTo = (binding: Binding, device: NonNullable<Binding['device']>): Binding => (binding.device?.id === device.id ? binding : { ...binding, device, metricKey: '' });

/**
 * Without its device. The settings stay for the next one. Only what the server would refuse goes, each on its
 * own: without a device there is no field to put it right. One end of a scale says nothing without the other.
 */
export function unlinked(kind: Kind | 'pipe', { device: _, min, max, ...binding }: Binding): Binding {
  let left: Binding = { ...binding, metricKey: '', ...(min! < max! && { min, max }) };
  const thresholds = left.thresholds.filter(({ value }, i, all) => Number.isFinite(value) && all.findIndex((other) => other.value === value) === i);
  left = { ...left, thresholds };
  if (bindingProblem(kind, left) === 'onAt') left = { ...left, onAt: NO_BINDING.onAt };
  return bindingProblem(kind, left) === 'stale' ? { ...left, staleAfterSeconds: NO_BINDING.staleAfterSeconds } : left;
}

/** As the server wants it: its limits in rising order. */
export const settledBinding = (binding: Binding): Binding => ({ ...binding, thresholds: [...binding.thresholds].sort((a, b) => a.value - b.value) });

/** Without a place yet and without a device. */
export const newEquipment = (kind: Kind, label: string, { key, height }: Floor): Equipment => ({
  key: `equipment-${crypto.randomUUID().slice(0, 8)}`, label, kind, floorKey: key, roomKey: '', base: [NaN, NaN, 0], yawDegrees: 0,
  size: [SIZES[kind][0], SIZES[kind][1], height >= SIDES[0] ? Math.min(SIZES[kind][2], height) : SIZES[kind][2]],
  binding: NO_BINDING,
});

/** What a drawing needs of it. */
export type Shape = Pick<Equipment, 'base' | 'size' | 'yawDegrees'>;
const placeOf = ({ base: [x, y] }: Shape): Point => [x, y];
/** What the ends of a pipe need of it. */
export type Joinable = Shape & Pick<Equipment, 'key' | 'kind' | 'floorKey'>;
/** Where a pipe goes. */
export type Route = Pick<Pipe, 'floorKey' | 'from' | 'to' | 'bends'>;
export const isPlaced = (body: Shape) => !isBlank(placeOf(body));

/** The room it stands in: the one it was in while that still holds it, so that a shared wall changes nothing. */
export function roomOf(body: Equipment, { rooms }: Floor) {
  const around = isPlaced(body) ? rooms.filter(({ polygon }) => holds(polygon, placeOf(body))) : [];
  return around.find(({ key }) => key === body.roomKey) ?? around[0];
}

const mm3 = ([a, b, c]: Metres3): Metres3 => [mm(a), mm(b), mm(c)];
/** As the server stores it: whole millimetres, and the room that follows from the place. */
export const settledBody = (body: Equipment, floor: Floor): Equipment => ({
  ...body, label: body.label.trim(), base: mm3(body.base), size: mm3(body.size), roomKey: roomOf(body, floor)?.key ?? body.roomKey, binding: settledBinding(body.binding),
});

export type EquipmentProblem = 'place' | 'label' | 'size' | 'direction' | 'up' | 'high' | 'room' | BindingProblem;
export function equipmentProblem(body: Equipment, floor: Floor): EquipmentProblem | null {
  const [up, high] = [mm(body.base[2]), mm(body.size[2])];
  if (!isPlaced(body)) return 'place';
  if (!body.label.trim()) return 'label';
  if (!body.size.every((side) => mm(side) >= SIDES[0] && mm(side) <= SIDES[1])) return 'size';
  if (!(body.yawDegrees >= 0 && body.yawDegrees < 360)) return 'direction';
  if (!(up >= 0)) return 'up';
  if (mm(up + high) > mm(floor.height)) return 'high';
  return roomOf(body, floor) ? bindingProblem(body.kind, body.binding) : 'room';
}

/** The first thing that cannot be saved as it is: where it is, and what is wrong with it. */
export function wrongEquipment({ floors, equipment = [], pipes = [] }: PlanDocument) {
  const floorOf = ({ floorKey }: Equipment | Pipe) => floors.find(({ key }) => key === floorKey);
  for (const body of equipment) {
    const of = floorOf(body);
    const problem = of && equipmentProblem(body, of);
    if (problem) return { of, label: body.label, kind: body.kind, problem: `equipment_${problem}` as const };
  }
  for (const pipe of pipes) {
    const of = floorOf(pipe);
    const problem = of && pipeProblem(pipe, of, equipment);
    if (problem) return { of, label: pipe.label, kind: 'pipe' as const, problem };
  }
  return undefined;
}

/**
 * Its outline and the middle of its front, in the plan's metres. This is the only place that turns it: how
 * the picture lies is added where metres become pixels.
 */
export function footprint(body: Shape): { ring: Point[]; front: Point } {
  const [w, d] = [body.size[0] / 2, body.size[1] / 2];
  return { ring: [turned(body, -w, -d), turned(body, w, -d), turned(body, w, d), turned(body, -w, d)], front: turned(body, 0, d) };
}

function turned({ base: [x, y], yawDegrees }: Shape, right: number, ahead: number): Point {
  const turn = (yawDegrees * Math.PI) / 180;
  return [x + (right * Math.cos(turn) + ahead * Math.sin(turn)), y + (ahead * Math.cos(turn) - right * Math.sin(turn))];
}

const THROUGH: Record<Port, Metres3> = { in: [0, -0.5, 0.5], out: [0, 0.5, 0.5] };
/** Parts of width, depth and height from the middle of the underside. The same table as the server's `equipmentPorts`. */
const PORT_PLACES: Record<Kind, Record<Port, Metres3>> = { pump: THROUGH, fan: THROUGH, valve: THROUGH, tank: { in: [0, 0, 1], out: THROUGH.out } };

/** To the millimetre, from what the server stores: it rounds place and size first and the port after that. */
export function portPlace({ kind, yawDegrees, ...body }: Shape & Pick<Equipment, 'kind'>, port: Port): Metres3 {
  const [right, ahead, up] = PORT_PLACES[kind][port];
  const [base, size] = [mm3(body.base), mm3(body.size)];
  return mm3([...turned({ base, size, yawDegrees }, right * size[0], ahead * size[1]), base[2] + up * size[2]]);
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

export const MAX_PIPES = 100;
export const MAX_BENDS = 14;
/** Straight pieces, over all pipes of the building. */
export const MAX_PIECES = 1000;
/** Metres. */
export const DIAMETER = [0.01, 1] as const;
/** From the zero point, in metres. */
const FARTHEST = 10_000;
export const piecesOf = (pipes: readonly Pipe[]) => pipes.reduce((sum, { bends }) => sum + bends.length + 1, 0);

/** Without ends: where it starts and where it goes is for someone to say. */
export const newPipe = (label: string, { key }: Floor): Pipe => ({
  key: `pipe-${crypto.randomUUID().slice(0, 8)}`, label, floorKey: key, diameter: 0.1, from: { equipmentKey: '', port: '' }, to: { equipmentKey: '', port: '' }, bends: [], binding: NO_BINDING,
});

export const settledPipe = (pipe: Pipe): Pipe => ({ ...pipe, label: pipe.label.trim(), diameter: mm(pipe.diameter), bends: pipe.bends.map(mm3), binding: settledBinding(pipe.binding) });

/** Where an end is. Undefined while none is chosen, or when what it names is not on the floor of the pipe. */
function endPlace({ equipmentKey, port }: PipeEnd, { floorKey }: Pick<Pipe, 'floorKey'>, bodies: readonly Joinable[]): Metres3 | undefined {
  const body = bodies.find((one) => one.key === equipmentKey && one.floorKey === floorKey);
  return body && port ? portPlace(body, port) : undefined;
}

const isPlace3 = (place: Metres3 | undefined): place is Metres3 => !!place?.every(Number.isFinite);
/** Its whole way, as far as it is known. */
export const pipeWay = (pipe: Route, bodies: readonly Joinable[]): Metres3[] => [endPlace(pipe.from, pipe, bodies), ...pipe.bends, endPlace(pipe.to, pipe, bodies)].filter(isPlace3);

export type PipeProblem = `pipe_${'label' | 'diameter' | 'from' | 'to' | 'same' | 'body' | 'bend' | 'outside' | 'height' | 'twice'}` | `equipment_${BindingProblem}`;
export function pipeProblem(pipe: Pipe, floor: Floor, bodies: readonly Equipment[]): PipeProblem | null {
  const [from, to] = [endPlace(pipe.from, pipe, bodies), endPlace(pipe.to, pipe, bodies)];
  if (!from) return 'pipe_from';
  if (!to) return 'pipe_to';
  if (pipe.from.equipmentKey === pipe.to.equipmentKey) return 'pipe_same';
  if (!pipe.label.trim()) return 'pipe_label';
  if (!(mm(pipe.diameter) >= DIAMETER[0] && mm(pipe.diameter) <= DIAMETER[1])) return 'pipe_diameter';
  if (!isPlace3(from) || !isPlace3(to)) return 'pipe_body';
  if (!pipe.bends.every(isPlace3)) return 'pipe_bend';
  const way = [from, ...pipe.bends.map(mm3), to];
  const { origin: [originX, originY], ...picture } = floor.backdrop;
  if (way.some(([x, y]) => Math.hypot(x, y) > FARTHEST) || reachesOutside(way.map(([x, y]) => [x, y]), { originX, originY, ...picture }, picture)) return 'pipe_outside';
  if (way.some(([, , up]) => up < 0 || up > mm(floor.height))) return 'pipe_height';
  if (way.some((place, i) => i > 0 && place.every((n, axis) => n === way[i - 1][axis]))) return 'pipe_twice';
  const problem = bindingProblem('pipe', pipe.binding);
  return problem && `equipment_${problem}`;
}

/** The nearest port of these within reach. */
export function portAt(bodies: readonly Equipment[], [x, y]: Point, reach: number): PipeEnd | undefined {
  const far = ([px, py]: Metres3) => Math.hypot(px - x, py - y);
  return bodies.filter(isDrawable).flatMap((body) => PORTS.map((port) => ({ equipmentKey: body.key, port, far: far(portPlace(body, port)) })))
    .filter(({ far: beside }) => beside <= reach).sort((a, b) => a.far - b.far).map(({ equipmentKey, port }) => ({ equipmentKey, port }))[0];
}

/** The pipe that passes nearest to a point, within reach. */
export function pipeAt<P extends Route & Pick<Pipe, 'diameter'>>(pipes: readonly P[], bodies: readonly Joinable[], [x, y]: Point, reach: number): P | undefined {
  const far = (pipe: P) => Math.min(...pipeWay(pipe, bodies).map(([bx, by], i, way) => {
    const [ax, ay] = way[Math.max(0, i - 1)];
    const long = (bx - ax) ** 2 + (by - ay) ** 2;
    const along = long && Math.max(0, Math.min(1, ((x - ax) * (bx - ax) + (y - ay) * (by - ay)) / long));
    return Math.hypot(ax + along * (bx - ax) - x, ay + along * (by - ay) - y);
  }));
  return pipes.map((pipe) => ({ pipe, beside: far(pipe) - pipe.diameter / 2 })).filter(({ beside }) => beside <= reach).sort((a, b) => a.beside - b.beside)[0]?.pipe;
}

/** What a click means: what is right under it, and only then what is near. A thin pipe is drawn wider than it is. */
export const pieceAt = (bodies: readonly Equipment[], pipes: readonly Pipe[], point: Point, reach: number): Equipment | Pipe | undefined =>
  equipmentAt(bodies, point, 0) ?? pipeAt(pipes, bodies, point, reach / 4) ?? equipmentAt(bodies, point, reach) ?? pipeAt(pipes, bodies, point, reach);

/**
 * Changes what stands in the building and nothing else. A pipe goes with its floor and with what it starts or ends at. A plan with equipment has version 3. When the last of
 * it goes from a plan the server does not have as version 3 yet, the plan is again what it was.
 */
export function withEquipment(work: PlanWork, change: (equipment: Equipment[]) => Equipment[]): PlanWork {
  const { equipment: before = [], pipes, ...rest } = work.plan;
  const equipment = change(before);
  const there = new Set(equipment.map(({ key }) => key));
  // An end that is still to be chosen is not one that lost its equipment.
  const left = pipes?.filter((pipe) => rest.floors.some(({ key }) => key === pipe.floorKey) && [pipe.from, pipe.to].every(({ equipmentKey: key }) => key === '' || there.has(key)));
  if (equipment.length === 0 && work.saved.schemaVersion !== 3) return { ...work, plan: { ...rest, schemaVersion: rest.floors.length === 1 ? 1 : 2 } };
  return { ...work, plan: { ...rest, schemaVersion: 3, equipment, ...(left && { pipes: left }) } };
}

/** Changes the pipes and nothing else. When none is left in a plan that came without a list of them, it has none again. */
export function withPipes(work: PlanWork, change: (pipes: Pipe[]) => Pipe[]): PlanWork {
  const { pipes: before = [], ...rest } = work.plan;
  const pipes = change(before);
  return { ...work, plan: pipes.length === 0 && !work.saved.pipes ? rest : { ...rest, pipes } };
}
