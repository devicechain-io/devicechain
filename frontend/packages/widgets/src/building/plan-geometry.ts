// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// From metres to the screen, for everything that draws a floor or a room of a building: the console's
// building pages and the building widget. Not part of the published package.
//
// Metres are what is stored: x to the right, y ahead, both from the plan's zero point. Pixels are the
// picture's own, from its top left corner, so y runs the other way. It is flipped once, here.
import { imageRect, type LabelRect, type Size } from '../image-layout';

export type Point = readonly [number, number];

/** How a picture lies on the plan. `turnDegrees` is the clockwise turn of its up direction from +y. */
export interface Backdrop {
  originX: number;
  originY: number;
  metresPerPixel: number;
  turnDegrees: number;
}

/** For a plan without a picture: a centimetre is a pixel and +y is up. */
export const NO_PICTURE: Backdrop = { originX: 0, originY: 0, metresPerPixel: 0.01, turnDegrees: 0 };

export function toPixels({ originX, originY, metresPerPixel, turnDegrees }: Backdrop, [x, y]: Point): Point {
  const turn = (turnDegrees * Math.PI) / 180;
  const right = x * Math.cos(turn) - y * Math.sin(turn);
  const ahead = x * Math.sin(turn) + y * Math.cos(turn);
  return [originX + right / metresPerPixel, originY - ahead / metresPerPixel];
}

/** The part of the picture that is shown, and where: screen = left + (pixel - x) * scale. */
export interface View {
  x: number;
  y: number;
  left: number;
  top: number;
  scale: number;
}

/** The pixel area around the points, with some room on each side. */
export function areaOf(points: readonly Point[]): LabelRect {
  const xs = points.map(([x]) => x);
  const ys = points.map(([, y]) => y);
  const [left, top] = [Math.min(...xs), Math.min(...ys)];
  const [width, height] = [Math.max(...xs) - left, Math.max(...ys) - top];
  const margin = Math.max(width, height) * 0.03;
  return { left: left - margin, top: top - margin, width: width + 2 * margin, height: height + 2 * margin };
}

/** Shows the whole area as large as the box allows, in its middle. */
export function fitted(area: LabelRect, box: Size): View {
  const rect = imageRect(box, area, 'contain') ?? { left: 0, top: 0, width: area.width, height: area.height };
  return { x: area.left, y: area.top, left: rect.left, top: rect.top, scale: rect.width / area.width };
}

export function toScreen(view: View, [x, y]: Point): Point {
  return [view.left + (x - view.x) * view.scale, view.top + (y - view.y) * view.scale];
}

/** A round length (1, 2 or 5 times a power of ten) that takes up to `room` on the screen. */
export function scaleBar(pixelsPerMetre: number, room: number): { metres: number; width: number } {
  const most = room / pixelsPerMetre;
  const ten = 10 ** Math.floor(Math.log10(most));
  const metres = ([5, 2, 1].find((n) => n * ten <= most) ?? 1) * ten;
  return { metres, width: metres * pixelsPerMetre };
}
