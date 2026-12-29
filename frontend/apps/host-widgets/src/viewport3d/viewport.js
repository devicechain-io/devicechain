// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import * as T from 'three';

/**
 * A canvas that three.js draws into only when asked to. `draw(seconds, width, height)` answers whether
 * it wants another frame; the first frame after a pause gets 0 seconds. Nothing is drawn while the
 * canvas is out of view or the page is hidden.
 */
export function openViewport(canvas, draw, { visible: shown, maxPixelRatio = 1.5 } = {}) {
  const gl = canvas.getContext('webgl2', { alpha: true, antialias: true, powerPreference: 'low-power' });
  if (!gl) throw new Error('WebGL2');
  const renderer = new T.WebGLRenderer({ canvas, context: gl, alpha: true, antialias: true });
  renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, maxPixelRatio));
  let width = 0,
    height = 0,
    frame = 0,
    visible = true,
    disposed = false,
    previous = 0;
  const ready = () => visible && !document.hidden && width > 0 && height > 0 && !disposed;
  function invalidate() {
    if (ready() && !frame) frame = requestAnimationFrame(step);
  }
  function step(time) {
    frame = 0;
    if (!ready()) return;
    const seconds = previous ? (time - previous) / 1000 : 0;
    previous = time;
    if (draw(seconds, width, height)) invalidate();
    else previous = 0;
  }
  function visibility() {
    previous = 0;
    if (!ready()) {
      cancelAnimationFrame(frame);
      frame = 0;
    } else invalidate();
    shown?.(ready());
  }
  const intersection = new IntersectionObserver(([entry]) => {
    visible = entry.isIntersecting;
    visibility();
  });
  intersection.observe(canvas);
  document.addEventListener('visibilitychange', visibility);
  const resize = new ResizeObserver(() => {
    width = canvas.clientWidth;
    height = canvas.clientHeight;
    if (width && height) renderer.setSize(width, height, false);
    visibility();
  });
  resize.observe(canvas);
  return {
    renderer,
    invalidate,
    /** Frees the graphics memory of everything in `world` and of `extra`, and gives the context back. */
    dispose(world, extra = []) {
      disposed = true;
      cancelAnimationFrame(frame);
      document.removeEventListener('visibilitychange', visibility);
      intersection.disconnect();
      resize.disconnect();
      const resources = new Set(extra);
      world.traverse((o) => {
        if (o.geometry && o.material) {
          resources.add(o.geometry);
          for (const material of [o.material].flat()) resources.add(material);
        }
      });
      resources.forEach((r) => r.dispose());
      world.clear();
      renderer.dispose();
      if (!gl.isContextLost()) renderer.forceContextLoss();
    },
  };
}
