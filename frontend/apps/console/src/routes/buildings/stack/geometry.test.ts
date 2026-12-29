// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import {
  DESKTOP, PHONE, STILL, aimAt, axesOf, detailsOf, distanceOf, extentOf, isCovered, levelsOf, marksOf, middleOf, pickAt, shapeOf, subjectOf, toWorld,
  type Aim, type Corner, type Limits, type Marked, type StackFloor, type World,
} from './geometry';
import { wallsOf } from './walls';

const box = (x0: number, y0: number, x1: number, y1: number) => [[x0, y0], [x1, y0], [x1, y1], [x0, y1]].map(([x, y]) => ({ x, y }));
const floor = (key: string, order: number, z: number, height = 3): StackFloor => ({
  key, name: key, short: key, order, z, height,
  rooms: [{ key: `${key}-west`, name: 'West', polygon: box(100, 50, 110, 60) }, { key: `${key}-east`, name: 'East', polygon: box(110, 50, 120, 60) }],
});
// A basement, and a gap of a metre between the first and the second floor.
const floors = [floor('b', -1, -4, 4), floor('g', 0, 0), floor('1', 1, 3), floor('2', 2, 7)];
const extent = extentOf(floors);
const fan = (ring: readonly Corner[]) => ring.slice(2).map((_, i) => [0, i + 1, i + 2]);

describe('where the floors are drawn', () => {
  it('uses the real heights in the full view, whichever floor is chosen', () => {
    for (const chosen of [0, 1, 3]) expect(levelsOf(floors, 'full', chosen, extent)).toEqual([-4, 0, 3, 7]);
  });

  it('pulls them apart evenly in the stack, with more room over the chosen one', () => {
    const levels = levelsOf(floors, 'stack', 1, extent);
    const gaps = levels.slice(1).map((level, i) => level - levels[i]);
    expect(gaps[0]).toBeCloseTo(gaps[2]);
    expect(gaps[1]).toBeGreaterThan(gaps[0]);
    expect(Math.min(...gaps)).toBeGreaterThan(4);
  });

  it('turns the plan into the scene once: right stays right, ahead goes away from the viewer, up is up', () => {
    expect(extent).toEqual({ centre: [110, 55], width: 20, depth: 10 });
    expect(toWorld([111, 57], 2, extent)).toEqual([1, 2, -2]);
  });
});

describe('the shape of a floor', () => {
  it('has the rooms, one edge for each outer wall, and a box without a bottom for each wall', () => {
    const walls = wallsOf(floors[1].rooms);
    const shape = shapeOf(floors[1], walls, extent, fan);
    expect(shape.rooms).toEqual([{ key: 'g-west', start: 0, count: 6 }, { key: 'g-east', start: 6, count: 6 }]);
    expect(shape.edge).toBe(12);
    expect(walls.filter((w) => w.outer)).toHaveLength(6);
    expect(shape.ground.shade.length - shape.edge).toBe(6 * 6);
    expect(shape.outerWalls).toBe(6 * 30);
    expect(shape.walls.shade.length).toBe(7 * 30);
  });

  it('puts the edge of the slab outside the building, whichever way round a room was drawn', () => {
    const turned = { ...floors[1], rooms: [{ key: 'r', name: 'r', polygon: box(100, 50, 120, 60).reverse() }] };
    const { ground, edge } = shapeOf(turned, wallsOf(turned.rooms), extent, fan);
    for (let v = edge; v < ground.shade.length; v++) {
      const [x, , z] = ground.position.slice(v * 3);
      expect(Math.abs(x) > 10 || Math.abs(z) > 5).toBe(true);
    }
  });
});

describe('how much is drawn', () => {
  const shape = (rooms: number, outer: number, inner: number) => ({ edge: rooms * 3, ground: { position: new Float32Array(), shade: new Float32Array(rooms * 3) }, outerWalls: outer * 3, walls: { position: new Float32Array(), shade: new Float32Array((outer + inner) * 3) } });
  const shapes = [0, 1, 2, 3].map(() => shape(100, 50, 200));

  it('draws every wall where there is room for it, and never a floor above the cut', () => {
    expect(detailsOf(shapes, 'stack', 1, DESKTOP)).toEqual(['all', 'all', 'all', 'all']);
    expect(detailsOf(shapes, 'full', 1, DESKTOP)).toEqual(['all', 'all', 'hidden', 'hidden']);
  });

  it('draws one floor in full and the others in outline on a phone', () => {
    expect(detailsOf(shapes, 'stack', 2, PHONE)).toEqual(['outline', 'outline', 'all', 'outline']);
  });

  it('stays within its triangles and spends them near the chosen floor', () => {
    const tight: Limits = { ...PHONE, triangles: 400 + 250 + 60 };
    const details = detailsOf(shapes, 'stack', 0, tight);
    expect(details).toEqual(['all', 'outline', 'rooms', 'rooms']);
  });
});

describe('which devices are drawn', () => {
  const device = (token: string, on: string | null, state: Marked['state'] = 'reporting', point: Marked['point'] = { x: 105, y: 55, z: 1 }): Marked =>
    ({ token, floor: on, room: on && `${on}-west`, state, point });
  const tokens = ({ pins, dots }: ReturnType<typeof marksOf>) => [pins.map((d) => d.token), dots.map((d) => d.token)];

  it('gives markers to the chosen floor and to alarms anywhere, and dots to the rest', () => {
    const all = [device('up', '2'), device('hot', '2', 'alarm'), device('here', 'g'), device('low', 'b')];
    expect(tokens(marksOf(all, floors, 'stack', { floor: 'g' }, DESKTOP))).toEqual([['here', 'hot'], ['up', 'low']]);
    expect(tokens(marksOf(all, floors, 'stack', { floor: 'g' }, PHONE))).toEqual([['here', 'hot'], []]);
  });

  it('never draws a device whose place is withheld or missing, also not a chosen one with an alarm', () => {
    const all = [device('withheld', 'g', 'alarm', null), device('homeless', null, 'alarm')];
    for (const kind of ['stack', 'full'] as const) expect(tokens(marksOf(all, floors, kind, { floor: 'g', device: 'withheld' }, DESKTOP))).toEqual([[], []]);
  });

  it('has only those of the opened floor in the full view', () => {
    expect(tokens(marksOf([device('up', '2', 'alarm'), device('here', 'g'), device('low', 'b', 'alarm')], floors, 'full', { floor: 'g' }, DESKTOP))).toEqual([['here'], []]);
  });

  it('keeps the chosen device and the alarms when there are too many for markers', () => {
    const all = [...Array.from({ length: 60 }, (_, i) => device(`d${i}`, 'g')), device('mine', 'g'), device('hot', '2', 'alarm')];
    const { pins, dots } = marksOf(all, floors, 'stack', { floor: 'g', device: 'mine' }, PHONE);
    expect(pins).toHaveLength(PHONE.pins);
    expect(pins.map((d) => d.token)).toEqual(expect.arrayContaining(['mine', 'hot']));
    expect(pins.length + dots.length).toBe(all.length);
  });

  it('counts the alarms and warnings that got no marker, and nothing else', () => {
    const alarms = Array.from({ length: PHONE.pins }, (_, i) => device(`hot-${i}`, 'g', 'alarm'));
    const more = [device('warm', 'g', 'warning'), device('calm', 'g'), device('withheld', 'g', 'alarm', null)];
    for (const kind of ['stack', 'full'] as const) {
      expect(marksOf([...alarms, ...more], floors, kind, { floor: 'g' }, PHONE).unmarked).toBe(1);
      expect(marksOf(more, floors, kind, { floor: 'g' }, PHONE).unmarked).toBe(0);
    }
  });
});

/** Where a point is in the picture: -1 to 1 from left to right and from bottom to top. */
function seen(point: World, aim: Aim, aspect: number) {
  const { towards, right, up } = axesOf(aim);
  const from = [0, 1, 2].map((i) => point[i] - [aim.x, aim.y, aim.z][i]);
  const along = (axis: World) => axis.reduce((sum, a, i) => sum + a * from[i], 0);
  const depth = distanceOf(aim) - along(towards);
  const slope = Math.tan((aim.lens * Math.PI) / 360);
  return [along(right) / depth / slope / aspect, along(up) / depth / slope];
}

describe('the camera', () => {
  it.each([['stack', 1.6], ['stack', 0.6], ['full', 1.6], ['full', 0.6]] as const)('shows all of it in the middle, %s at %s', (kind, aspect) => {
    const points = subjectOf(floors, levelsOf(floors, kind, 2, extent), kind, { floor: '1' }, extent);
    const at = points.map((p) => seen(p, aimAt(points, kind, aspect, STILL), aspect));
    for (const i of [0, 1]) {
      const [low, high] = [Math.min(...at.map((p) => p[i])), Math.max(...at.map((p) => p[i]))];
      expect(low).toBeGreaterThan(-0.95);
      expect(high).toBeLessThan(0.95);
      expect(low + high).toBeCloseTo(0, 1);
    }
  });

  it('goes to the chosen room in the full view and stays on the whole building in the stack', () => {
    const wide = (kind: 'stack' | 'full', room?: string) => aimAt(subjectOf(floors, levelsOf(floors, kind, 1, extent), kind, { floor: 'g', room }, extent), kind, 1.5, STILL);
    expect(wide('full', 'g-east').x).toBeGreaterThan(wide('full').x + 1);
    expect(wide('stack', 'g-east')).toEqual(wide('stack'));
  });
});

describe('what is pressed', () => {
  const down = (x: number, y: number, kind: 'stack' | 'full', chosen: number) =>
    pickAt(toWorld([x, y], 500, extent), [0, -1, 0], floors, levelsOf(floors, kind, chosen, extent), kind, chosen, extent);

  it('is the room of the highest floor that is drawn', () => {
    expect(down(105, 55, 'stack', 1)).toEqual({ floor: '2', room: '2-west' });
    expect(down(115, 55, 'full', 1)).toEqual({ floor: 'g', room: 'g-east' });
    expect(down(105, 55, 'full', 0)).toEqual({ floor: 'b', room: 'b-west' });
  });

  it('is nothing beside the building or when looking away from it', () => {
    expect(down(130, 55, 'stack', 1)).toBeNull();
    expect(pickAt([0, 500, 0], [0, 1, 0], floors, [0, 1, 2, 3], 'stack', 1, extent)).toBeNull();
  });

  it('is a lower room where the higher floor has none, and the floor where no room is', () => {
    const small = { ...floors[3], rooms: [floors[3].rooms[0]] };
    const some = [...floors.slice(0, 3), small];
    const at = (all: StackFloor[]) => pickAt(toWorld([115, 55], 500, extent), [0, -1, 0], all, all.map((_, i) => i * 10), 'stack', 0, extent);
    expect(at(some)).toEqual({ floor: '1', room: '1-east' });
    expect(at([small])).toEqual({ floor: '2' });
  });
});

it('knows what a higher floor hides', () => {
  const level = (i: number) => i * 10;
  expect(isCovered([0, 0, 0], [0, 1, 0.1], 0, 4, level, extent)).toBe(true);
  expect(isCovered([0, 30, 0], [0, 1, 0.1], 3, 4, level, extent)).toBe(false);
  expect(isCovered([0, 0, 0], [0, 0.3, 1], 0, 4, level, extent)).toBe(false);
});

it('finds the middle of a room, and none in a corner-shaped one', () => {
  expect(middleOf(box(100, 50, 110, 60))).toEqual([105, 55]);
  expect(middleOf([[0, 0], [10, 0], [10, 1], [1, 1], [1, 10], [0, 10]].map(([x, y]) => ({ x, y })))).toBeNull();
});
