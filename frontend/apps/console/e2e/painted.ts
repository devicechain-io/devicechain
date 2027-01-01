// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What a 3D canvas really showed, frame by frame. Labels over a canvas say nothing about it: an empty
// one has them too. Each frame is looked at right after the browser has painted it.
import { expect, type Page } from '@playwright/test';

interface Painted {
  /** Frames looked at since the canvas first showed something, and how many of them were empty. A new canvas starts anew. */
  frames: number;
  empty: number;
  /** The last frame: the part of it that is drawn on, and how bright that part is, 0 to 1. */
  covered: number;
  light: number;
}

export const watchPainted = (page: Page) => page.addInitScript(() => {
  const seen: Painted = { frames: 0, empty: 0, covered: 0, light: 0 };
  Object.assign(window, { painted: seen });
  const contexts = new WeakMap<Element, WebGL2RenderingContext>();
  const { getContext } = HTMLCanvasElement.prototype;
  // A painted WebGL canvas can only be read when it keeps what it holds. Resizing clears it all the same.
  HTMLCanvasElement.prototype.getContext = function (this: HTMLCanvasElement, kind: string, options?: object) {
    const context = (getContext as (...args: unknown[]) => unknown).call(this, kind, kind === 'webgl2' ? { ...options, preserveDrawingBuffer: true } : options);
    if (kind === 'webgl2' && context) contexts.set(this, context as WebGL2RenderingContext);
    return context;
  } as typeof getContext;
  const small = Object.assign(document.createElement('canvas'), { width: 48, height: 48 });
  const pen = small.getContext('2d', { willReadFrequently: true })!;
  let last: Element | null = null;
  let started = false;
  const look = () => {
    const canvas = document.querySelector<HTMLCanvasElement>('[data-testid=stack] canvas');
    if (canvas !== last) { seen.covered = 0; started = false; }
    last = canvas;
    // With its graphics context gone nothing can be drawn: the flat plan is about to take its place.
    if (!canvas?.width || contexts.get(canvas)?.isContextLost()) return;
    pen.clearRect(0, 0, 48, 48);
    pen.drawImage(canvas, 0, 0, 48, 48);
    const { data } = pen.getImageData(0, 0, 48, 48);
    let [drawn, light] = [0, 0];
    for (let i = 0; i < data.length; i += 4) if (data[i + 3] > 200) { drawn += 1; light += (data[i] + data[i + 1] + data[i + 2]) / 765; }
    Object.assign(seen, { covered: drawn / 48 ** 2, light: drawn ? light / drawn : 0 });
    // Before its first drawing the canvas has a loading message over it.
    started ||= drawn > 0;
    if (!started) return;
    seen.frames += 1;
    if (!drawn) seen.empty += 1;
  };
  const { port1, port2 } = new MessageChannel();
  port1.onmessage = look;
  const next = () => { port2.postMessage(0); requestAnimationFrame(next); };
  requestAnimationFrame(next);
});

export const painted = (page: Page) => page.evaluate(() => (window as unknown as { painted: Painted }).painted);

/** The building is in the picture, in the colours of the theme, and has been in every frame since it first was. */
export async function expectPainted(page: Page, theme = 'light') {
  await expect.poll(async () => (await painted(page)).covered).toBeGreaterThan(0.03);
  const { empty, light } = await painted(page);
  expect(empty, 'frames in which the building was missing').toBe(0);
  if (theme === 'dark') expect(light).toBeLessThan(0.5);
  else expect(light).toBeGreaterThan(0.5);
}
