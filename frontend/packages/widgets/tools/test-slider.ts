// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { fireEvent } from '@testing-library/react';

const points = new WeakMap<HTMLElement, number>();

// JSDOM has no layout or pointer capture. Give the track a 100px box and drive the
// same pointer events the browser sends, leaving the gesture open for the caller.
export function moveSlider(slider: HTMLElement, value: number, pointerType = 'mouse') {
  const min = Number(slider.getAttribute('aria-valuemin'));
  const max = Number(slider.getAttribute('aria-valuemax'));
  const track = slider.firstElementChild!;
  track.getBoundingClientRect = () => new DOMRect(0, 0, 100, 32);
  slider.getBoundingClientRect = track.getBoundingClientRect;
  const x = 100 * (Math.min(max, Math.max(min, value)) - min) / (max - min);
  const event = { clientX: x, clientY: 10, pointerId: 1, button: 0, pointerType };
  if (!points.has(slider)) fireEvent.pointerDown(slider, event);
  fireEvent.pointerMove(slider, event);
  points.set(slider, x);
}

export function releaseSlider(slider: HTMLElement, pointerType = 'mouse') {
  fireEvent.pointerUp(slider, { clientX: points.get(slider) ?? 0, clientY: 10, pointerId: 1, pointerType });
  points.delete(slider);
}

export function keySlider(slider: HTMLElement, value: number) {
  const current = () => Number(slider.getAttribute('aria-valuenow'));
  const before = current();
  if (value === before) return;
  const key = before < value ? 'ArrowRight' : 'ArrowLeft';
  fireEvent.keyDown(slider, { key });
  const step = Math.abs(current() - before);
  const remaining = Math.round(Math.abs(value - current()) / step);
  if (!Number.isFinite(remaining)) throw new Error('Slider did not move');
  for (let index = 0; index < remaining; index++) fireEvent.keyDown(slider, { key });
}
