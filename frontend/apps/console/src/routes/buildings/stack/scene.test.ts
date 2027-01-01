// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The real scene with real three.js shapes and a clock of our own. Only the graphics card is replaced.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { footprint, type Kind } from '../equipment';
import type { Body } from './bodies';
import { DESKTOP, PHONE, extentOf, type Marked, type StackFloor } from './geometry';
import type { Palette } from './palette';
import { tubeParts, type Tube } from './pipes';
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
  state = { floors, extent: extentOf(floors), kind: 'stack', chosen: { floor: 'g' }, rooms: new Map(), dots: [], bodies: [], pipes: [], palette, limits: DESKTOP, motion: true };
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

describe('equipment', () => {
  const body = (key: string, x: number, y: number, more: Partial<Body> = {}): Body =>
    ({ key, kind: 'pump', floorKey: '2', roomKey: `2-${x < 10 ? 'west' : 'east'}`, base: [x, y, 0], yawDegrees: 0, size: [1, 2, 1.5], look: 'running', ...more });
  const instanced = () => gpu.world.children.filter((mesh) => mesh.isInstancedMesh);
  /** Where a point of the unit box of the first piece is drawn, up being y. */
  const drawnAt = ([x, y, z]: number[]) => {
    const m = instanced()[0].instanceMatrix.array;
    return [0, 1, 2].map((i) => m[i] * x + m[4 + i] * y + m[8 + i] * z + m[12 + i]);
  };
  const { centre } = extentOf(floors);

  it('stands as high as its floor and its own height over it, each once', () => {
    change({ kind: 'full', chosen: { floor: '2' }, bodies: [body('a', 5, 5, { base: [5, 5, 0.7] })] });
    rest();
    expect(drawnAt([0, 0, 0])[1]).toBeCloseTo(6.7, 4);
    expect(drawnAt([0, 1, 0])[1]).toBeCloseTo(8.2, 4);
  });

  it.each([0, 90, 200, 315])('is turned as the plan turns it: %s degrees', (yawDegrees) => {
    const it = body('a', 5, 4, { yawDegrees });
    change({ kind: 'full', chosen: { floor: '2' }, bodies: [it] });
    rest();
    const [x, y] = footprint(it).front;
    const front = drawnAt([0, 0, -0.5]);
    expect([front[0] + centre[0], centre[1] - front[2]]).toEqual([expect.closeTo(x, 4), expect.closeTo(y, 4)]);
  });

  it('answers with the piece that is pressed and not the one beside it, whichever kind stands between', () => {
    const kinds: Kind[] = ['pump', 'pump', 'tank', 'pump', 'valve', 'fan'];
    const row = kinds.map((kind, i) => body(`e${i}`, 2 + i * 1.3, 5, { kind, look: i % 2 ? 'stopped' : 'fault' }));
    change({ kind: 'full', chosen: { floor: '2' }, bodies: row });
    rest();
    for (const { key, base: [x, y] } of row) expect(stage.pick(...seen(x - 0.05, y, 0.7, '2'))).toEqual({ floor: '2', room: '2-west', equipment: key });
    expect(stage.pick(...seen(15, 2, 0, '2'))).toEqual({ floor: '2', room: '2-east' });
  });

  it('is not found behind a wall, and in the whole building only on the floor that is looked into', () => {
    change({ kind: 'full', chosen: { floor: 'g' } });
    stage.move({ yaw: Math.PI / 2, pitch: -2, held: true });
    change({ bodies: [body('near', 19, 5, { floorKey: 'g' }), body('far', 9, 5, { floorKey: 'g' }), body('above', 15, 5)] });
    rest();
    const hit = [19, 9].map((x) => stage.pick(...seen(x, 5, 0.7, 'g'))?.equipment);
    expect(hit.filter(Boolean)).toHaveLength(1);
    expect(last.topOf('near')).not.toBeNull();
    expect(last.topOf('above')).toBeNull();
  });

  it('stays below the floor above when the floors are pulled apart, and on a phone is on the chosen floor alone', () => {
    const tall = body('a', 5, 5, { floorKey: 'g', size: [1, 1, 3] });
    const many = Array.from({ length: 40 }, (_, i) => floor(`f${i}`, i, i * 3));
    change({ floors: many, extent: extentOf(many), chosen: { floor: 'f9' }, bodies: [{ ...tall, floorKey: 'f3' }] });
    rest();
    expect(drawnAt([0, 1, 0])[1]).toBeLessThan(drawnAt([0, 0, 0])[1] + last.level(4) - last.level(3));
    change({ limits: PHONE });
    rest();
    expect(instanced()).toHaveLength(0);
  });

  it('shows each state by another form, not by colour alone', () => {
    const form = (more: Partial<Body>) => { change({ kind: 'full', chosen: { floor: '2' }, bodies: [body('a', 5, 5, more)] }); rest(); return instanced().slice(1).map(({ geometry }) => geometry.getAttribute('position').count).join(); };
    for (const kind of ['pump', 'fan', 'valve'] as const) {
      const array = () => Array.from((instanced()[1].geometry.getAttribute('position') as unknown as { array: Float32Array }).array).join();
      const forms = (['running', 'stopped', 'fault', 'unknown'] as const).map((look) => { form({ kind, look }); return array(); });
      expect(new Set(forms).size).toBe(4);
    }
    form({ kind: 'tank', fill: 0.25 });
    const low = instanced()[1].instanceMatrix.array[5];
    form({ kind: 'tank', fill: 0.75 });
    expect(instanced()[1].instanceMatrix.array[5]).toBeCloseTo(low * 3, 4);
  });

  it('two hundred of them take few triangles and few drawings', () => {
    const kinds: Kind[] = ['pump', 'fan', 'valve', 'tank'];
    const looks = ['running', 'stopped', 'fault', 'unknown'] as const;
    change({ kind: 'full', chosen: { floor: '2' }, bodies: Array.from({ length: 200 }, (_, i) => body(`e${i}`, 1 + (i % 18), 1 + (i % 7), { kind: kinds[i % 4], look: looks[(i >> 2) % 4], fill: 0.5 })) });
    rest();
    expect(instanced().length).toBeLessThanOrEqual(12);
    expect(instanced().reduce((sum, { geometry, count }) => sum + (geometry.getAttribute('position').count / 3) * count, 0)).toBeLessThan(60_000);
  });
});

describe('pipes', () => {
  const { centre } = extentOf(floors);
  /** Along the floor, up, and along again. */
  const tube = (more: Partial<Tube> = {}): Tube => ({ key: 'p', floorKey: '2', way: [[2, 5, 0.5], [6, 5, 0.5], [6, 5, 2], [6, 9, 2]], diameter: 0.2, look: 'running', flow: 'forward', ...more });
  const full = (...pipes: Tube[]) => { change({ kind: 'full', chosen: { floor: '2' }, pipes }); rest(); };
  const instanced = () => gpu.world.children.filter((mesh) => mesh.isInstancedMesh);
  /** Both ends of every part of the nth form that is drawn, on the plan and over its floor. */
  const laid = (form: number) => {
    const { count, instanceMatrix: { array: m } } = instanced()[form];
    return Array.from({ length: count }, (_, i) => [0, 1].map((up) => [m[i * 16 + 12] + m[i * 16 + 4] * up + centre[0], centre[1] - m[i * 16 + 14] - m[i * 16 + 6] * up, m[i * 16 + 13] + m[i * 16 + 5] * up - 6].map((n) => Math.round(n * 1000) / 1000)));
  };
  const [TUBE, BALL, ARROW] = [0, 1, 2];

  it('lead from port to port through every bend, a riser straight up, with a round joint at each', () => {
    full(tube());
    expect(laid(TUBE)).toEqual([[[2, 5, 0.5], [6, 5, 0.5]], [[6, 5, 0.5], [6, 5, 2]], [[6, 5, 2], [6, 9, 2]]]);
    expect(laid(BALL)).toHaveLength(4);
    expect(laid(BALL)[1]).toEqual([[6, 5, 0.4], [6, 5, 0.6]]);
  });

  it('point where it flows, and the other way for reverse flow', () => {
    const along = () => laid(ARROW).map(([tail, tip]) => tip.map((n, i) => Math.sign(Math.round((n - tail[i]) * 100))));
    full(tube());
    expect(along()).toEqual([[1, 0, 0], [0, 0, 1], [0, 1, 0]]);
    full(tube({ flow: 'reverse' }));
    expect(along().map((way) => way.map((n) => n + 0))).toEqual([[-1, 0, 0], [0, 0, -1], [0, -1, 0]]);
  });

  it('show each state by another form, and no flow where none is known', () => {
    const forms = (more: Partial<Tube>) => [...new Set(tubeParts(tube(more), 0.6, false).map(({ part }) => part))].join();
    expect([forms({}), forms({ look: 'stopped', flow: 'none' }), forms({ look: 'fault' }), forms({ look: 'unknown', flow: 'none' })])
      .toEqual(['tube,ball,arrow', 'tube,ball,pause', 'tube,ball,arrow,cross', 'tube,ring']);
    const dashes = tubeParts(tube({ look: 'unknown', flow: 'none' }), 0.6, false).filter(({ part }) => part === 'tube');
    expect(dashes.length).toBeGreaterThan(10);
  });

  it('are found on and just beside them, and not behind a floor', () => {
    full(tube());
    expect(stage.pick(...seen(4, 5, 0.5, '2'))).toEqual({ floor: '2', equipment: 'p' });
    const [x, y] = seen(6, 7, 2, '2');
    expect(stage.pick(x + 6, y)).toEqual({ floor: '2', equipment: 'p' });
    expect(stage.pick(...seen(15, 2, 0, '2'))).toEqual({ floor: '2', room: '2-east' });
    change({ kind: 'stack', pipes: [tube({ floorKey: 'g' })] });
    stage.move({ pitch: 2, held: true });
    rest();
    expect(stage.pick(...seen(4, 5, 0, 'g'))?.equipment).toBeUndefined();
  });

  it('are drawn once for each change and never for the same again, and what was drawn is given back', () => {
    full(tube());
    const old = instanced().map((mesh) => vi.spyOn(mesh, 'dispose'));
    change({ pipes: [tube()] });
    expect(jobs.size).toBe(0);
    expect(old.every((dispose) => dispose.mock.calls.length === 0)).toBe(true);
    full(tube({ flow: 'reverse' }));
    expect(old.length).toBeGreaterThan(2);
    expect(old.every((dispose) => dispose.mock.calls.length === 1)).toBe(true);
  });

  it('a thousand straight pieces take few drawings, whatever is known about them', () => {
    const looks = [['running', 'forward'], ['stopped', 'none'], ['fault', 'reverse'], ['unknown', 'none']] as const;
    const many = (each: number) => Array.from({ length: 100 }, (_, i) => {
      const [look, flow] = looks[each < 0 ? i % 4 : each];
      return tube({ key: `p${i}`, look, flow, way: Array.from({ length: 11 }, (_v, k) => [1 + k * 1.7, 0.5 + (i % 18) / 2 + (k % 2) * 0.3, 0.5 + (k % 3)]) });
    });
    const begun = performance.now();
    full(...many(-1));
    if (process.env.STACK_MEASURE) console.log(`built in ${(performance.now() - begun).toFixed(1)} ms`);
    expect(instanced().length).toBeLessThanOrEqual(6);
    for (const each of [0, 1, 2, 3]) {
      full(...many(each));
      expect(instanced().reduce((sum, { geometry, count }) => sum + (geometry.getAttribute('position').count / 3) * count, 0)).toBeLessThan(100_000);
    }
  });
});
