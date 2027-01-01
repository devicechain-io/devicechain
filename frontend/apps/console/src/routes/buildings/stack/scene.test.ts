// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The real scene with real three.js shapes and a clock of our own. Only the graphics card is replaced.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { DESKTOP, extentOf, type Marked, type StackFloor } from './geometry';
import type { Palette } from './palette';
import { mount, type Frame, type SceneState, type StackStage } from './scene';

const gpu = vi.hoisted(() => ({ lost: vi.fn(), opened: 0, world: undefined as unknown as Scene }));
vi.mock('three', async (importOriginal) => ({
  ...(await importOriginal<object>()),
  WebGLRenderer: class {
    constructor() { gpu.opened += 1; }
    ratio = 1;
    setPixelRatio(ratio: number) { this.ratio = ratio; }
    getPixelRatio() { return this.ratio; }
    setSize() {}
    render(world: Scene) { world.updateMatrixWorld(); gpu.world = world; }
    dispose() {}
    forceContextLoss = gpu.lost;
  },
}));

const box = (x0: number, y0: number, x1: number, y1: number) => [[x0, y0], [x1, y0], [x1, y1], [x0, y1]].map(([x, y]) => ({ x, y }));
const floor = (key: string, order: number, z: number, height = 3): StackFloor => ({
  key, name: key, short: key, order, z, height,
  rooms: [{ key: `${key}-west`, name: 'West', polygon: box(0, 0, 10, 10) }, { key: `${key}-east`, name: 'East', polygon: box(10, 0, 20, 10) }],
});
const floors = [floor('g', 0, 0), floor('1', 1, 3), floor('2', 2, 6)];
const device = (token: string, on: string, x: number, y: number, z = 1): Marked & { token: string } =>
  ({ token, floor: on, room: `${on}-${x < 10 ? 'west' : 'east'}`, state: 'reporting', point: { x, y, z } });
const palette = new Proxy({}, { ownKeys: () => ['card', 'primary', 'room', 'other', 'wall', 'chosen', 'alarm', 'chosenAlarm', 'warning', 'quiet', 'steel', 'chosenSteel', 'ink', 'alarmMark', 'warningMark'], getOwnPropertyDescriptor: () => ({ enumerable: true, configurable: true }), get: () => [0.5, 0.5, 0.5] }) as Palette;

interface Mesh { isInstancedMesh?: boolean; dispose(): void; instanceMatrix: { array: Float32Array }; count: number; geometry: { getAttribute(name: string): { count: number } } }
interface Scene { updateMatrixWorld(): void; children: Mesh[] }

let jobs: Set<FrameRequestCallback>;
let clock: number;
let last: Frame;
let stage: StackStage;
let state: SceneState;
const next = () => { const batch = [...jobs]; jobs.clear(); clock += 16; for (const job of batch) job(clock); };
const rest = () => { for (let i = 0; i < 1000 && jobs.size > 0; i++) next(); expect(jobs.size).toBe(0); };
const change = (more: Partial<SceneState>) => { state = { ...state, ...more }; stage.update(state); };
/** Where someone who looks at the last frame sees a place. */
const seen = (x: number, y: number, up: number, on: string) => last.project([x, y], up, last.floors.findIndex(({ key }) => key === on));

beforeEach(() => {
  jobs = new Set(); clock = 0;
  gpu.lost.mockClear(); gpu.opened = 0;
  vi.stubGlobal('requestAnimationFrame', (job: FrameRequestCallback) => { jobs.add(job); return job; });
  vi.stubGlobal('cancelAnimationFrame', (job: FrameRequestCallback) => jobs.delete(job));
  vi.stubGlobal('IntersectionObserver', class { observe() {} disconnect() {} });
  let resized = () => {};
  vi.stubGlobal('ResizeObserver', class { constructor(told: () => void) { resized = told; } observe() {} disconnect() {} });
  const canvas = document.createElement('canvas');
  canvas.getContext = (() => ({ isContextLost: () => false })) as never;
  Object.defineProperties(canvas, { clientWidth: { value: 800 }, clientHeight: { value: 600 } });
  stage = mount(canvas, (frame) => { last = frame; });
  resized();
  state = { floors, extent: extentOf(floors), kind: 'stack', chosen: { floor: 'g' }, rooms: new Map(), dots: [], palette, limits: DESKTOP, motion: true };
  stage.update(state);
  rest();
});
afterEach(() => { stage.dispose(); vi.unstubAllGlobals(); });

it('a frame keeps counting the floors it was drawn with after a new version has more', () => {
  const before = last;
  const more = [...floors, floor('3', 3, 9)];
  change({ floors: more, extent: extentOf(more) });
  expect(before.floors).toBe(floors);
  expect(before.level(2)).toEqual(expect.any(Number));
  rest();
  expect(last.floors).toBe(more);
  expect(last.level(3)).toBeGreaterThan(last.level(2));
});

describe('a click', () => {
  it('hits the floor where it is seen while the view is still moving', () => {
    change({ chosen: { floor: '2' } });
    rest();
    change({ kind: 'full' });
    next();
    expect(jobs.size).toBe(1);
    for (const [x, y] of [[5, 1], [5, 5], [5, 9], [15, 1], [15, 9]]) {
      expect(stage.pick(...seen(x, y, 0, '2'))).toEqual({ floor: '2', room: x < 10 ? '2-west' : '2-east' });
    }
  });

  it('finds a dot that is seen, and not while the dots are away', () => {
    change({ dots: [device('open', '2', 5, 5)] });
    rest();
    expect(stage.pick(...seen(5, 5, 0, '2'))).toEqual({ floor: '2', room: '2-west', device: 'open' });
    change({ chosen: { floor: '1' } });
    next();
    expect(stage.pick(...seen(5, 5, 0, '2'))).toEqual({ floor: '2', room: '2-west' });
    rest();
    expect(stage.pick(...seen(5, 5, 0, '2'))).toMatchObject({ device: 'open' });
  });

  it('finds the room above a dot that lies under it', () => {
    stage.move({ pitch: 2, held: true });
    change({ dots: [device('below', 'g', 5, 5)] });
    rest();
    const hit = stage.pick(...seen(5, 5, 0, 'g'));
    expect(hit?.floor).toBe('2');
    expect(hit).not.toHaveProperty('device');
  });

  it('finds no dot behind an inner wall, and one behind the glass of an outer wall', () => {
    // Seen from the side: the wall between the two rooms stands before the dot behind it.
    change({ kind: 'full' });
    stage.move({ yaw: Math.PI / 2, pitch: -2, held: true });
    change({ dots: [device('near', 'g', 19, 5), device('far', 'g', 9, 5), device('nearer', 'g', 1, 5), device('farther', 'g', 11, 5)] });
    rest();
    const found = [[19, 'near'], [9, 'far'], [1, 'nearer'], [11, 'farther']].filter(([x, token]) => (stage.pick(...seen(Number(x), 5, 1, 'g')) as { device?: string } | null)?.device === token).map(([, token]) => token);
    expect([['near', 'farther'], ['nearer', 'far']].map((side) => side.filter((token) => found.includes(token)).length).sort()).toEqual([0, 2]);
  });
});

it('a device hangs as high as it is, also just under the next floor', () => {
  change({ kind: 'full', chosen: { floor: '2' } });
  rest();
  // At the far edge of the floor, a few centimetres too high would be seen beside it.
  expect(stage.pick(...seen(5, 9.99, 0, '2'))).toEqual({ floor: '2', room: '2-west' });
  // 2.98 m over the first floor is 2 cm under the second one.
  expect(seen(5, 5, 2.98, '1')[1]).toBeCloseTo(seen(5, 5, -0.02, '2')[1], 3);
});

it('draws with other pixels in the same graphics context', () => {
  change({ limits: { ...DESKTOP, maxPixelRatio: DESKTOP.maxPixelRatio - 0.5 } });
  rest();
  expect(gpu.opened).toBe(1);
  expect(gpu.lost).not.toHaveBeenCalled();
});
