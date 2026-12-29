// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

export interface Viewport {
  /** three.js's WebGLRenderer. The library is used from plain JavaScript here, without its types. */
  renderer: { render(world: unknown, camera: unknown): void };
  invalidate(): void;
  limitPixels(maxPixelRatio: number): void;
  dispose(world: unknown, extra?: Iterable<{ dispose(): void }>): void;
}

export function openViewport(
  canvas: HTMLCanvasElement,
  draw: (seconds: number, width: number, height: number) => boolean,
  options?: { visible?: (visible: boolean) => void; maxPixelRatio?: number },
): Viewport;
