// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';
import { NO_PICTURE, areaOf, calibrated, fitted, fromScreen, scaleBar, toMetres, toPixels, toScreen, zoomed } from './transform';

const near = (got: readonly number[], want: number[]) => want.forEach((n, i) => expect(got[i]).toBeCloseTo(n, 6));

it('ahead is up on the picture', () => {
  const lie = { originX: 40, originY: 640, metresPerPixel: 0.02, turnDegrees: 0 };
  near(toPixels(lie, [0, 0]), [40, 640]);
  near(toPixels(lie, [2, 6]), [140, 340]);
});

it('a turned picture turns the plan the way the server does', () => {
  // Up on this picture points a quarter turn clockwise from ahead: to the right.
  const lie = { originX: 100, originY: 100, metresPerPixel: 0.1, turnDegrees: 90 };
  near(toPixels(lie, [1, 0]), [100, 90]);
  near(toPixels(lie, [0, 1]), [90, 100]);
});

it('a plan fits its box in the middle and keeps its shape', () => {
  const area = areaOf([toPixels(NO_PICTURE, [0, 0]), toPixels(NO_PICTURE, [20, 10])]);
  const view = fitted(area, { width: 400, height: 400 });
  const [left, bottom] = toScreen(view, toPixels(NO_PICTURE, [0, 0]));
  const [right, top] = toScreen(view, toPixels(NO_PICTURE, [20, 10]));
  expect((right - left) / (bottom - top)).toBeCloseTo(2, 6);
  expect(left + right).toBeCloseTo(400, 6);
  expect(top + bottom).toBeCloseTo(400, 6);
});

it.each([[10, 250, 20], [48.7, 250, 5], [700, 200, 0.2]])('the scale bar is a round length: %s px/m', (scale, room, metres) => {
  const bar = scaleBar(scale, room);
  expect(bar.metres).toBeCloseTo(metres, 9);
  expect(bar.width).toBeCloseTo(metres * scale, 6);
  expect(bar.width).toBeLessThanOrEqual(room);
});

it.each([0, 37.5, 90, 200, 359])('a place on the picture comes back as the same metres, also zoomed, moved and in a box of another size: %s degrees', (turnDegrees) => {
  const lie = { originX: 40, originY: 850, metresPerPixel: 0.025, turnDegrees };
  const area = { left: 0, top: 0, width: 1500, height: 900 };
  for (const box of [{ width: 1000, height: 600 }, { width: 366, height: 240 }]) for (const times of [1, 7]) {
    const view = zoomed(area, box, { times, centre: [300, 500] });
    for (const place of [[0, 0], [3.25, 7.125], [-1.5, 20]] as const) {
      expect(toMetres(lie, fromScreen(view, toScreen(view, toPixels(lie, place))))).toEqual(place);
    }
  }
});

it('one marked distance gives the scale, and a known direction the turn', () => {
  const straight = calibrated([100, 500], [100, 300], 10);
  near(toPixels(straight, [0, 10]), [100, 300]);
  expect(straight.turnDegrees).toBe(0);
  // The wall runs up on the picture, and in truth due right (90 degrees from ahead).
  const turned = calibrated([100, 500], [100, 300], 10, 90);
  near(toPixels(turned, [10, 0]), [100, 300]);
  expect(turned.turnDegrees).toBeCloseTo(90, 9);
  near(toPixels(calibrated([100, 500], [250, 350], 7, 200), [7 * Math.sin((200 * Math.PI) / 180), 7 * Math.cos((200 * Math.PI) / 180)]), [250, 350]);
});
