// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { Reading, Scene } from './model';

export interface Stage {
  update(rows: Reading[], focus: string | null, moving: boolean): void;
  dispose(): void;
}

export function mount(
  canvas: HTMLCanvasElement,
  scene: Scene,
  dark: boolean,
  pins: HTMLElement[],
  hover: (id: string | null) => void,
  choose: (id: string) => void,
): Stage;
