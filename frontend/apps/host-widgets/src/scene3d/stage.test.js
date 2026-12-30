// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { afterEach, expect, it, vi } from 'vitest';
import scenes from './scenes.json';
import { mount } from './stage.js';

const { render, release, setSize } = vi.hoisted(() => ({ render: vi.fn(), release: vi.fn(), setSize: vi.fn() }));

// Only replace the GPU. Build the actual three.js meshes and drive their clock.
vi.mock('three', async (importOriginal) => ({
  ...(await importOriginal()),
  WebGLRenderer: class {
    shadowMap = {};
    render = render;
    forceContextLoss = release;
    setSize = setSize;
    setPixelRatio() {}
    dispose() {}
  },
}));

afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

function harness(scene) {
  const jobs = new Set();
  const observer = class {
    constructor(callback) {
      this.callback = callback;
    }
    observe() {
      this.callback([{ isIntersecting: true }]);
    }
    disconnect() {}
  };
  // A browser tells the size after the script that asked for it has ended, not while it asks.
  let resized;
  const resizeObserver = class {
    constructor(callback) {
      resized = callback;
    }
    observe() {}
    disconnect() {}
  };
  const document = new EventTarget();
  document.createElement = () => ({
    getContext: () => ({ createRadialGradient: () => ({ addColorStop() {} }), fillRect() {} }),
  });
  vi.stubGlobal('document', document);
  vi.stubGlobal('window', { devicePixelRatio: 2 });
  vi.stubGlobal('IntersectionObserver', observer);
  vi.stubGlobal('ResizeObserver', resizeObserver);
  vi.stubGlobal('requestAnimationFrame', (job) => {
    jobs.add(job);
    return job;
  });
  vi.stubGlobal('cancelAnimationFrame', (job) => jobs.delete(job));
  const canvas = Object.assign(new EventTarget(), { getContext: () => ({ isContextLost: () => false }), clientWidth: 800, clientHeight: 600 });
  const stage = mount(
    canvas,
    scene,
    false,
    scene.parts.map(() => ({ style: {} })),
    vi.fn(),
    vi.fn(),
  );
  resized();
  const resize = (width, height) => {
    Object.assign(canvas, { clientWidth: width, clientHeight: height });
    resized();
  };
  const frame = (time) => {
    const batch = [...jobs];
    jobs.clear();
    batch.forEach((fn) => fn(time));
  };
  const part = (id) => render.mock.lastCall[0].children.find((o) => o.userData.part === id);
  const set = (values, motion = true) =>
    stage.update(
      scene.parts.map((p) => ({ ...p, value: values[p.id] ?? null, band: values[p.id] >= 25 ? 3 : 0 })),
      null,
      motion,
    );
  return { stage, frame, part, set, jobs, resize };
}

it('uses elapsed time for rpm, sets level and heat immediately, stops hidden and tears down', () => {
  const { stage, frame, part, set, jobs } = harness(scenes.pump);
  set({ shaft: 60, tank: 25, bearing: 90 });
  frame(100);
  frame(350);
  const rotor = part('shaft').children.find((o) => o.isGroup);
  const water = part('tank').children.find((o) => o.isGroup);
  const light = part('bearing').children.find((o) => o.isPointLight);
  expect(rotor.rotation.x).toBeCloseTo(Math.PI / 2);
  expect(water.scale.y).toBeCloseTo(3.03 * 0.25);
  expect(light.intensity).toBeGreaterThan(0);
  document.hidden = true;
  document.dispatchEvent(new Event('visibilitychange'));
  expect(jobs.size).toBe(0);
  set({ tank: 80 }, false);
  expect(water.scale.y).toBeCloseTo(3.03 * 0.8);
  expect(light.intensity).toBe(0);
  expect(jobs.size).toBe(0);
  document.hidden = false;
  document.dispatchEvent(new Event('visibilitychange'));
  frame(2000);
  expect(jobs.size).toBe(0);
  expect(rotor.rotation.x).toBeCloseTo(Math.PI / 2);
  set({});
  expect(water.visible).toBe(false);
  const dispose = vi.spyOn(water.children[0].geometry, 'dispose');
  stage.dispose();
  expect(dispose).toHaveBeenCalledTimes(1);
  expect(release).toHaveBeenCalledOnce();
  document.dispatchEvent(new Event('visibilitychange'));
  expect(jobs.size).toBe(0);
});

it('gives a silent room neither the hot nor the cool material', () => {
  const { stage, frame, part, set } = harness(scenes.tower);
  set({ office: 28, lab: 18 }, false);
  frame(100);
  const color = (id) => part(id).children[0].material.color.getHex();
  expect(new Set(['office', 'lab', 'store'].map(color)).size).toBe(3);
  stage.dispose();
});

it('draws at once when the canvas gets another size, which empties it, and gives it none while nobody can see it', () => {
  const { stage, frame, set, resize } = harness(scenes.pump);
  set({}, false);
  frame(100);
  vi.clearAllMocks();
  resize(640, 480);
  expect(setSize).toHaveBeenCalledExactlyOnceWith(640, 480, false);
  expect(render).toHaveBeenCalledOnce();
  expect(render.mock.invocationCallOrder[0]).toBeGreaterThan(setSize.mock.invocationCallOrder[0]);
  document.hidden = true;
  document.dispatchEvent(new Event('visibilitychange'));
  resize(320, 240);
  expect(setSize).toHaveBeenCalledOnce();
  document.hidden = false;
  document.dispatchEvent(new Event('visibilitychange'));
  expect(setSize).toHaveBeenLastCalledWith(320, 240, false);
  expect(render).toHaveBeenCalledTimes(2);
  stage.dispose();
});
