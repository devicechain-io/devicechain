// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The equipment in 3D: our own simple shapes, made of boxes and tubes. Each kind has a housing and one part
// on it that shows the state by its form as well as by its colour. Everything is made in a box of one by one
// by one that stands on 0, its front towards -z, and stretched to the size of each piece.
import type { ScadaState } from '@devicechain/widgets/scada';
import type { Kind, Metres3 } from '../equipment';
import type { Shape, World } from './geometry';

/** What the scene needs of a piece of equipment. */
export interface Body {
  key: string;
  kind: Kind;
  floorKey: string;
  roomKey: string;
  base: Metres3;
  yawDegrees: number;
  size: Metres3;
  look: ScadaState;
  fill?: number;
}

type Axis = 0 | 1 | 2;

class Solid {
  private position: number[] = [];
  private shade: number[] = [];
  private face(shade: number, ...[a, b, c, d]: World[]) {
    for (const p of d ? [a, b, c, a, c, d] : [a, b, c]) { this.position.push(...p); this.shade.push(shade); }
  }
  box([x0, y0, z0]: World, [x1, y1, z1]: World, shade = 1, turn = 0) {
    const [sin, cos] = [Math.sin(turn), Math.cos(turn)];
    const p = (x: number, y: number, z: number): World => [x * cos + z * sin, y, z * cos - x * sin];
    this.face(shade, p(x0, y1, z1), p(x1, y1, z1), p(x1, y1, z0), p(x0, y1, z0));
    this.face(shade, p(x0, y0, z0), p(x1, y0, z0), p(x1, y0, z1), p(x0, y0, z1));
    this.face(shade, p(x0, y0, z1), p(x1, y0, z1), p(x1, y1, z1), p(x0, y1, z1));
    this.face(shade, p(x1, y0, z0), p(x0, y0, z0), p(x0, y1, z0), p(x1, y1, z0));
    this.face(shade, p(x1, y0, z1), p(x1, y0, z0), p(x1, y1, z0), p(x1, y1, z1));
    this.face(shade, p(x0, y0, z0), p(x0, y0, z1), p(x0, y1, z1), p(x0, y1, z0));
    return this;
  }
  /** Around an axis through `centre`, from one radius to another. With a `hole` it is a ring. */
  tube(axis: Axis, centre: World, [from, to]: [number, number], [r0, r1]: [number, number], { shade = 1, sides = 12, hole = 0, ends = true } = {}) {
    const [u, v] = [(axis + 1) % 3, (axis + 2) % 3];
    const at = (along: number, r: number, i: number): World => {
      const p = [...centre] as [number, number, number];
      p[axis] = along; p[u] += r * Math.cos((i / sides) * 2 * Math.PI); p[v] += r * Math.sin((i / sides) * 2 * Math.PI);
      return p;
    };
    for (let i = 0; i < sides; i++) {
      this.face(shade, at(from, r0, i), at(from, r0, i + 1), at(to, r1, i + 1), at(to, r1, i));
      for (const [end, r] of [[to, r1], [from, r0]]) {
        // Nobody sees anything from below.
        if (!ends || (axis === 1 && end === from)) continue;
        if (hole) this.face(shade, at(end, hole, i), at(end, r, i), at(end, r, i + 1), at(end, hole, i + 1));
        else this.face(shade, at(end, 0, i), at(end, r, i), at(end, r, i + 1));
      }
      if (hole) this.face(shade, at(to, hole, i), at(to, hole, i + 1), at(from, hole, i + 1), at(from, hole, i));
    }
    return this;
  }
  done = (): Shape => ({ position: new Float32Array(this.position), shade: new Float32Array(this.shade) });
}

const HOUSING: Record<Kind, () => Solid> = {
  // A round casing on a foot, a pipe through it from back to front, and the motor beside it.
  pump: () => new Solid()
    .box([-0.5, 0, -0.42], [0.5, 0.1, 0.42], 0.7)
    .tube(2, [-0.1, 0.5, 0], [-0.5, 0.5], [0.13, 0.13], { shade: 0.85, sides: 8 })
    .tube(1, [-0.1, 0, 0], [0.1, 0.78], [0.4, 0.4], { sides: 14 })
    .tube(0, [0, 0.42, 0], [0.2, 0.5], [0.24, 0.24], { shade: 0.8, sides: 10 }),
  // A square frame with a round opening on top.
  fan: () => new Solid()
    .box([-0.5, 0, -0.5], [0.5, 0.78, 0.5], 0.9)
    .tube(1, [0, 0, 0], [0.78, 0.92], [0.49, 0.49], { shade: 0.75, sides: 16, hole: 0.43 }),
  // Two cones that meet, as on a drawing of a plant, between two flanges, with a stem.
  valve: () => new Solid()
    .tube(2, [0, 0.4, 0], [-0.5, -0.42], [0.4, 0.4], { shade: 0.75, sides: 10 })
    .tube(2, [0, 0.4, 0], [-0.42, 0], [0.34, 0.1], { sides: 10 })
    .tube(2, [0, 0.4, 0], [0, 0.42], [0.1, 0.34], { sides: 10 })
    .tube(2, [0, 0.4, 0], [0.42, 0.5], [0.4, 0.4], { shade: 0.75, sides: 10 })
    .tube(1, [0, 0, 0], [0.4, 0.84], [0.09, 0.09], { shade: 0.8, sides: 6 }),
  // A drum between a foot and a lid. The level is a sleeve around it.
  tank: () => new Solid()
    .tube(1, [0, 0, 0], [0, 0.08], [0.5, 0.5], { shade: 0.7, sides: 14 })
    .tube(1, [0, 0, 0], [0.08, 0.84], [0.45, 0.45], { sides: 14 })
    .tube(1, [0, 0, 0], [0.84, 0.9], [0.5, 0.5], { shade: 0.85, sides: 14 }),
};

/** Lies on top, where the camera looks. Thicker than flat, so that it is seen from the side too. */
const cross = () => new Solid().box([-0.42, 0, -0.09], [0.42, 1, 0.09], 1, Math.PI / 4).box([-0.42, 0, -0.09], [0.42, 1, 0.09], 1, -Math.PI / 4);
const ring = () => new Solid().tube(1, [0, 0, 0], [0, 1], [0.38, 0.38], { hole: 0.24 });
const blades = (count: number) => () => Array.from({ length: count }).reduce<Solid>((solid, _, i) => {
  const turn = (i / count) * 2 * Math.PI;
  return solid.box([0.06, 0, -0.11], [0.4, 1, 0.11], 1, turn);
}, new Solid().tube(1, [0, 0, 0], [0, 1], [0.12, 0.12], { sides: 8 }));
const bar = (turn: number) => () => new Solid().box([-0.1, 0, -0.42], [0.1, 1, 0.42], 1, turn);
/** What pipes are made of: hidden in one another at their ends, so these have none. */
const PIPE = { sides: 8, ends: false };
const BALL = [-90, -30, 30, 90].map((degrees) => (degrees * Math.PI) / 180);
const ball = () => BALL.slice(1).reduce((solid, to, i) => solid.tube(1, [0, 0, 0], [0.5 + Math.sin(BALL[i]) / 2, 0.5 + Math.sin(to) / 2], [Math.cos(BALL[i]) / 2, Math.cos(to) / 2], PIPE), new Solid());

/** Two bars side by side: standing still. */
const pause = () => new Solid().box([-0.26, 0, -0.3], [-0.08, 1, 0.3]).box([0.08, 0, -0.3], [0.26, 1, 0.3]);

/** The forms of the part that shows the state. A handle along the pipe is open and one across it is closed. */
export const PARTS = {
  cross, ring, pause, blades5: blades(5), blades3: blades(3), along: bar(0), across: bar(Math.PI / 2),
  ball, tube: () => new Solid().tube(1, [0, 0, 0], [0, 1], [0.5, 0.5], PIPE), arrow: () => new Solid().tube(1, [0, 0, 0], [1, 0], [0, 0.5], { sides: 8 }),
  level: () => new Solid().tube(1, [0, 0, 0], [0, 1], [0.49, 0.49], { sides: 14 }),
} satisfies Record<string, () => Solid>;
export type Part = keyof typeof PARTS;

/** Where the part begins and ends, as parts of the height. */
const ON_TOP: Record<Kind, [number, number]> = { pump: [0.78, 0.96], fan: [0.78, 0.9], valve: [0.84, 1], tank: [0.9, 1] };
const LEVEL = [0.08, 0.84] as const;

/** Which part one shows, and where. A tank shows its level, and a sign on the lid when there is none or it is wrong. */
export function partsOf({ kind, look, fill }: Pick<Body, 'kind' | 'look' | 'fill'>): { part: Part; from: number; to: number }[] {
  const [from, to] = ON_TOP[kind];
  const sign = (part: Part) => ({ part, from, to });
  const level = kind === 'tank' && fill !== undefined ? [{ part: 'level' as const, from: LEVEL[0], to: LEVEL[0] + Math.max(0.01, fill) * (LEVEL[1] - LEVEL[0]) }] : [];
  if (look === 'fault') return [...level, sign('cross')];
  if (look === 'unknown') return [sign('ring')];
  if (kind === 'tank') return level;
  if (kind === 'valve') return [sign(look === 'running' ? 'along' : 'across')];
  return [sign(look === 'stopped' ? 'pause' : kind === 'pump' ? 'blades3' : 'blades5')];
}

export const housingOf = (kind: Kind): Shape => HOUSING[kind]().done();
export const partOf = (part: Part): Shape => PARTS[part]().done();
export const trianglesOf = (shape: Shape) => shape.shade.length / 3;

/** Pulled apart, there is less room over a floor than in the building: what stands there is as much lower. */
export function squeezeOf(levels: readonly number[], floor: number, height: number): number {
  const over = levels[floor + 1] - levels[floor];
  return Number.isNaN(over) ? 1 : Math.min(1, (over * 0.8) / height);
}

/**
 * Where a piece stands in the world. `level` is the height its floor is drawn at, and the only thing that is
 * added to its own height over that floor. The plan turns clockwise, three.js the other way.
 */
export function placeOf({ base: [x, y, z], yawDegrees, size: [width, depth, height] }: Pick<Body, 'base' | 'yawDegrees' | 'size'>, level: number, squeeze: number, centre: readonly [number, number]) {
  return {
    at: [x - centre[0], level + z * squeeze, centre[1] - y] as World,
    turn: (-yawDegrees * Math.PI) / 180,
    size: [width, height * squeeze, depth] as World,
  };
}
