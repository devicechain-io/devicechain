// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What every 3D view does around its scene, without three.js itself: that comes with the scene, when
// `openStage` loads it.
import { useWidgetThemeRoot } from '@devicechain/widget-sdk';
import { useEffect, useLayoutEffect, useState, type RefObject } from 'react';

/** Whether the element lies on a dark card, kept up to date when the theme changes. */
export function useDark(ref: RefObject<HTMLElement | null>) {
  const root = useWidgetThemeRoot();
  const [dark, setDark] = useState(false);
  useLayoutEffect(() => {
    const el = ref.current!;
    function read() {
      const lightness = getComputedStyle(el).getPropertyValue('--card').trim().split(/\s+/)[2];
      setDark(parseFloat(lightness) < 50);
    }
    read();
    const observer = new MutationObserver(read);
    for (const target of [root, document.documentElement, el.closest('.dark')]) {
      if (target) observer.observe(target, { attributes: true, attributeFilter: ['style', 'class', 'data-theme'] });
    }
    return () => observer.disconnect();
  }, [root, ref]);
  return dark;
}

export function useReducedMotion() {
  const [reduce, set] = useState(() => window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false);
  useEffect(() => {
    const mq = window.matchMedia?.('(prefers-reduced-motion: reduce)');
    const changed = () => set(mq.matches);
    mq?.addEventListener('change', changed);
    return () => mq?.removeEventListener('change', changed);
  }, []);
  return reduce;
}

/** `missing`: the view never started (no WebGL, or its code did not load). `lost`: it ran and the graphics context went away. */
export type StageLoss = 'missing' | 'lost';

/** Loads a scene, puts it into the canvas and hands it over. Answers how to take it down again, at any time. */
export function openStage<S extends { dispose(): void }>(
  canvas: HTMLCanvasElement,
  load: () => Promise<() => S>,
  opened: (stage: S) => void,
  gone: (why: StageLoss) => void,
): () => void {
  let live = true;
  let stage: S | undefined;
  const lost = () => gone('lost');
  canvas.addEventListener('webglcontextlost', lost);
  load()
    .then((mount) => {
      if (!live) return;
      stage = mount();
      opened(stage);
    })
    .catch(() => {
      if (live) gone('missing');
    });
  return () => {
    live = false;
    canvas.removeEventListener('webglcontextlost', lost);
    stage?.dispose();
    stage = undefined;
  };
}
