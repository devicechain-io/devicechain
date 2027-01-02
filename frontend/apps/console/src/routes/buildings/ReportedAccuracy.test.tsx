// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import '@/i18n/lazy/buildings';
import { act, cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { picture, plan } from './fixtures.testutil';
import { PlanView } from './PlanView';
import type { SeenDevice } from './reported';
import type { Backdrop } from './transform';

const [ground] = plan().floors;
const cart: SeenDevice = {
  token: 'cart', name: 'Cart', number: 1, floor: 'g', room: 'cold',
  point: { x: 14, y: 4 }, accuracy: 1.25,
  fixTime: '2026-12-30T10:00:00Z', age: '1 min. ago', old: false,
};

function drawing(reported: SeenDevice[], backdrop: Backdrop | null = null) {
  return (
    <PlanView
      rooms={ground.rooms}
      devices={[]}
      reported={reported}
      picture={null}
      backdrop={backdrop}
      chosen={{ floor: 'g' }}
      onDevice={vi.fn()}
      onRoom={vi.fn()}
    />
  );
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const ring = (token = 'cart') => screen.getByTestId('plan').querySelector<SVGGElement>(`[data-accuracy="${token}"]`)!;
const marker = (token = 'cart') => screen.getByTestId('plan').querySelector<HTMLElement>(`[data-reported="${token}"]`)!;

// Use the drawn walls as a ruler. Neither the plan transform nor the scale bar
// participates in computing the expected radius. The plant room is 10 m by 8 m.
function measuredMetre() {
  const wall = screen.getByTestId('plan').querySelector('[data-room="Plant room"]')!;
  const [origin, right, , up] = wall.getAttribute('points')!.split(' ').map((pair) => pair.split(',').map(Number));
  const width = Math.hypot(right[0] - origin[0], right[1] - origin[1]);
  const height = Math.hypot(up[0] - origin[0], up[1] - origin[1]);
  expect(width / 10).toBeCloseTo(height / 8);
  return width / 10;
}

function checkCircle(token: string, metres: number) {
  const edge = ring(token);
  const centre = marker(token).style;
  const expected = metres * measuredMetre();
  const strokes = edge.querySelectorAll('circle');
  expect(strokes.length).toBeGreaterThan(0);
  for (const stroke of strokes) {
    expect(Number(stroke.getAttribute('r'))).toBeCloseTo(expected, 5);
    // The style is written with three decimals.
    expect(Number(stroke.getAttribute('cx'))).toBeCloseTo(parseFloat(centre.left), 2);
    expect(Number(stroke.getAttribute('cy'))).toBeCloseTo(parseFloat(centre.top), 2);
  }
  return Number(strokes[0].getAttribute('r'));
}

it.each([
  { name: 'a room without a picture', backdrop: null },
  { name: 'a calibrated picture', backdrop: picture },
  { name: 'a rotated picture with another origin', backdrop: { ...picture, originX: 290, originY: 50, turnDegrees: 37, metresPerPixel: 0.075 } },
  { name: 'a quarter turn at one metre per pixel', backdrop: { ...picture, turnDegrees: 90, metresPerPixel: 1 } },
])('accuracy is a radius at true plan scale on $name', ({ backdrop }) => {
  // The measured box changes on resize. Test both a width and a height constraint.
  let measure: (width: number, height: number) => void;
  vi.stubGlobal('ResizeObserver', class {
    constructor(read: (entries: { contentRect: { width: number; height: number } }[]) => void) {
      measure = (width, height) => read([{ contentRect: { width, height } }]);
    }
    observe() {}
    disconnect() {}
    unobserve() {}
  });
  render(drawing([cart], backdrop));
  act(() => measure(360, 460));
  const narrow = checkCircle('cart', 1.25);
  act(() => measure(720, 888));
  expect(checkCircle('cart', 1.25)).toBeCloseTo(2 * narrow);
  act(() => measure(720, 160));
  expect(checkCircle('cart', 1.25)).toBeLessThan(narrow);
});

it('a change of calibration keeps the circle on the same point as the number', () => {
  const { rerender } = render(drawing([cart], picture));
  const start = marker().style.left;
  const width = checkCircle('cart', 1.25);
  rerender(drawing([cart], { ...picture, turnDegrees: 90, metresPerPixel: 0.5 }));
  expect(marker().style.left).not.toEqual(start);
  expect(checkCircle('cart', 1.25)).not.toBeCloseTo(width);
});

it('nearby fixes keep their own centres and radii when the list changes order', () => {
  const second = { ...cart, token: 'tag', number: 2, point: { x: 13, y: 4 }, accuracy: 0.625 };
  const { rerender } = render(drawing([cart, second]));
  checkCircle('cart', 1.25);
  checkCircle('tag', 0.625);
  expect(marker('cart').style.left).not.toEqual(marker('tag').style.left);
  rerender(drawing([{ ...second, number: 1 }, { ...cart, number: 2, accuracy: null }]));
  expect(ring('cart')).toBeNull();
  expect(marker('cart').textContent).toBe('2');
  checkCircle('tag', 0.625);
});

it('even an accuracy smaller than the marker is drawn without a minimum screen radius', () => {
  render(drawing([{ ...cart, accuracy: 0.001 }]));
  expect(checkCircle('cart', 0.001)).toBeLessThan(1);
});

it.each([null, 0, -1, NaN, Infinity, -Infinity])('accuracy %s leaves the position alone', (accuracy) => {
  render(drawing([{ ...cart, accuracy }]));
  expect(marker().textContent).toBe('1');
  expect(ring()).toBeNull();
});

it('an old position arriving with an accuracy keeps its old marker without the circle', () => {
  render(drawing([{ ...cart, old: true, age: '8 min. ago' }]));
  expect(marker().querySelector('[data-reported-mark="old"]')).toBeTruthy();
  expect(ring()).toBeNull();
});

it('the circle lies under the marker and lets pointer events reach the room', () => {
  render(drawing([cart]));
  const layer = ring();
  expect(layer.closest('svg')!.getAttribute('aria-hidden')).toBe('true');
  expect(layer.compareDocumentPosition(marker()) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(layer.getAttribute('pointer-events')).toBe('none');
  expect(layer.getAttribute('fill')).toBe('none');
  expect(layer.querySelector('[pointer-events]')).toBeNull();
  expect(layer.querySelector('[tabindex]')).toBeNull();
  expect(marker().classList.contains('pointer-events-none')).toBe(true);
});
