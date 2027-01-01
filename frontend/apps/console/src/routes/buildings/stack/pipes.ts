// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The pipes in 3D, as a list of simple parts: straight tubes, a ball at each bend, arrows the way it flows and
// one sign for the state. Without three.js, so that it can be tested without a screen. Nothing moves.
import type { FlowDirection, ScadaState } from '@devicechain/widgets/scada';
import type { Metres3 } from '../equipment';
import type { Part } from './bodies';

/** What the scene needs of a pipe. */
export interface Tube {
  key: string;
  floorKey: string;
  /** From port to port, in metres over its floor. */
  way: readonly Metres3[];
  diameter: number;
  look: ScadaState;
  flow: FlowDirection;
}

/** One form from `from` to `to`, `wide` across. `lift` is added to both heights as it is, also where a floor is drawn lower. */
export interface TubePart {
  part: Part;
  from: Metres3;
  to: Metres3;
  lift: readonly [number, number];
  wide: number;
}

/** A thinner one could not be seen. */
const THIN = 0.08;
const NO_LIFT = [0, 0] as const;
/** Dashes of all pipes of a building together, about. */
const MOST_DASHES = 1500;

const between = (a: Metres3, b: Metres3, part: number): Metres3 => [a[0] + (b[0] - a[0]) * part, a[1] + (b[1] - a[1]) * part, a[2] + (b[2] - a[2]) * part];
const piecesOf = (way: readonly Metres3[]) => way.slice(1).map((to, i) => ({ from: way[i], to, long: Math.hypot(to[0] - way[i][0], to[1] - way[i][1], to[2] - way[i][2]), flat: Math.hypot(to[0] - way[i][0], to[1] - way[i][1]) }));

/** Metres from one dash of a pipe that is not known to the next. */
export const dashOf = (tubes: readonly Tube[]) => Math.max(0.6, tubes.reduce((sum, { way, look }) => (look === 'unknown' ? piecesOf(way).reduce((all, { long }) => all + long, sum) : sum), 0) / MOST_DASHES);

/** The middle of its longest piece that lies flat, if one does: there its sign and its name are. */
export function middleOfTube(way: readonly Metres3[]): Metres3 {
  const { from, to } = piecesOf(way).reduce((a, b) => (b.flat > a.flat ? b : a));
  return between(from, to, 0.5);
}

export function tubeParts({ way, diameter, look, flow }: Tube, dash: number, chosen: boolean): TubePart[] {
  const wide = Math.max(THIN, diameter) * (chosen ? 1.5 : 1);
  const pieces = piecesOf(way);
  const parts: TubePart[] = look === 'unknown'
    ? pieces.flatMap(({ from, to, long }) => {
      const count = Math.max(1, Math.round(long / dash));
      return Array.from({ length: count }, (_, i) => ({ part: 'tube' as const, from: between(from, to, (i + 0.2) / count), to: between(from, to, (i + 0.8) / count), lift: NO_LIFT, wide }));
    })
    : [...pieces.map(({ from, to }) => ({ part: 'tube' as const, from, to, lift: NO_LIFT, wide })),
      ...way.map((at) => ({ part: 'ball' as const, from: at, to: at, lift: [-wide / 2, wide / 2] as const, wide }))];
  const head = Math.max(0.36, wide * 2);
  if (flow !== 'none') {
    const longest = Math.max(...pieces.map(({ long }) => long));
    for (const { from, to, long } of pieces) {
      if (long < head * 2 && long < longest) continue;
      const half = Math.min(0.5, (head * 0.75) / long);
      const [tail, tip] = [between(from, to, 0.5 - half), between(from, to, 0.5 + half)];
      parts.push({ part: 'arrow', from: flow === 'reverse' ? tip : tail, to: flow === 'reverse' ? tail : tip, lift: NO_LIFT, wide: head });
    }
  }
  const sign = look === 'fault' ? 'cross' : look === 'unknown' ? 'ring' : look === 'stopped' ? 'pause' : null;
  if (sign) {
    const over = (flow === 'none' ? wide : head) / 2;
    const at = middleOfTube(way);
    parts.push({ part: sign, from: at, to: at, lift: [over, over + 0.1], wide: Math.max(0.7, wide * 1.5) });
  }
  return parts;
}
