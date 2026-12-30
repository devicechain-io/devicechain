// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The one place where picture pixels, metres and screen positions are turned into each other.
//
// Metres are what is stored: x to the right, y ahead, both from the plan's zero point. Pixels are the
// picture's own, from its top left corner, so y runs the other way. It is flipped once, here.
import { imageRect, type LabelRect, type Size } from '../../../../../packages/widgets/src/image-layout';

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

const MM = 0.001;
/** Whether one of the points lies beside the picture, by more than rounding. */
export function reachesOutside(points: readonly Point[], lie: Backdrop, { widthPx, heightPx }: { widthPx: number; heightPx: number }): boolean {
  const slack = MM / lie.metresPerPixel;
  return points.some((point) => {
    const [x, y] = toPixels(lie, point);
    return x < -slack || y < -slack || x > widthPx + slack || y > heightPx + slack;
  });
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

/** To the millimetre, as the server stores places: by the digits of the number, and a half goes away from zero. */
export function mm(metres: number): number {
  const text = String(Math.abs(metres));
  // Written with a power only when it is less than a thousandth of a millimetre, or no length at all.
  if (text.includes('e')) return Math.abs(metres) < 1 ? 0 : metres;
  const [whole, parts = ''] = text.split('.');
  return Math.sign(metres) * (Number(whole + parts.slice(0, 3).padEnd(3, '0')) + (parts[3] >= '5' ? 1 : 0)) / 1000 + 0;
}

/** Undoes toPixels, to the millimetre. */
export function toMetres({ originX, originY, metresPerPixel, turnDegrees }: Backdrop, [px, py]: Point): Point {
  const turn = (turnDegrees * Math.PI) / 180;
  const right = (px - originX) * metresPerPixel;
  const ahead = (originY - py) * metresPerPixel;
  return [mm(right * Math.cos(turn) + ahead * Math.sin(turn)), mm(ahead * Math.cos(turn) - right * Math.sin(turn))];
}

/** Undoes toScreen. */
export function fromScreen(view: View, [left, top]: Point): Point {
  return [view.x + (left - view.left) / view.scale, view.y + (top - view.top) / view.scale];
}

/** How far the operator zoomed in, and which picture pixel is in the middle. It holds for a box of any size. */
export interface Zoom {
  times: number;
  centre: Point;
}

export function zoomed(area: LabelRect, box: Size, { times, centre }: Zoom): View {
  return { x: centre[0], y: centre[1], left: box.width / 2, top: box.height / 2, scale: fitted(area, box).scale * times };
}

/** A picture with its own pixels as the plan, from the bottom left: for marking points before there is a scale. */
export const asPixels = (heightPx: number): Backdrop => ({ originX: 0, originY: heightPx, metresPerPixel: 1, turnDegrees: 0 });

/**
 * How a picture lies, from two marked pixels and the distance between them. The picture's up is ahead,
 * unless the direction from the first to the second is known, clockwise from ahead.
 */
export function calibrated(origin: Point, second: Point, metres: number, direction?: number): Backdrop {
  const [right, down] = [second[0] - origin[0], second[1] - origin[1]];
  const drawn = (Math.atan2(right, -down) * 180) / Math.PI;
  const turn = direction === undefined ? 0 : (((direction - drawn) % 360) + 360) % 360;
  return { originX: origin[0], originY: origin[1], metresPerPixel: metres / Math.hypot(right, down), turnDegrees: turn };
}
