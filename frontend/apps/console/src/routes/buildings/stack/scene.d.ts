// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { Body } from './bodies';
import type { Extent, Hit, Limits, Marked, StackFloor, StackKind, World } from './geometry';
import type { Palette } from './palette';
import type { Tube } from './pipes';

export interface SceneState {
  /** From the lowest up. The shapes are built again only for another array. */
  floors: readonly StackFloor[];
  extent: Extent;
  kind: StackKind;
  chosen: { floor: string; room?: string; equipment?: string };
  /** Rooms with an active alarm. */
  rooms: ReadonlyMap<string, 'alarm' | 'warning'>;
  dots: readonly Marked[];
  /** All that may be drawn; which of it is depends on the view. */
  bodies: readonly Body[];
  pipes: readonly Tube[];
  palette: Palette;
  limits: Limits;
  /** False: the camera jumps to where it goes. */
  motion: boolean;
}

/** What was just drawn, for the things that lie over the picture. */
export interface Frame {
  /** The floors that were drawn: the numbers below count these. After a new version they are not those of the plan until the next frame. */
  floors: readonly StackFloor[];
  width: number;
  height: number;
  level(floor: number): number;
  /** Screen position of a place on the plan, `up` metres over the floor with this number. */
  project(plan: readonly [number, number], up: number, floor: number): [number, number];
  towards: World;
  /** Screen position of the top of a piece of equipment, or of the middle of a pipe. Null when it is not drawn. */
  topOf(equipment: string): [number, number] | null;
}

export interface StackStage {
  update(state: SceneState): void;
  /** Turns and tilts by radians, zooms by a factor and moves by parts of the picture's height. `held`: without gliding there. */
  move(by: { yaw?: number; pitch?: number; zoom?: number; right?: number; up?: number; held?: boolean }): void;
  reset(): void;
  /** What someone sees there, also while the view is on its way. `equipment` may be a pipe. */
  pick(left: number, top: number): (Hit & { device?: string; equipment?: string }) | null;
  dispose(): void;
}

export function mount(canvas: HTMLCanvasElement, onFrame: (frame: Frame) => void): StackStage;
