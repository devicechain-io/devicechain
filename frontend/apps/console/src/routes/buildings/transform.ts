// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The one place where picture pixels, metres and screen positions are turned into each other. The way to
// the screen is shared with the building widget; the way back is only needed here, to draw and to place.
import type { LabelRect, Size } from '../../../../../packages/widgets/src/image-layout';
import { fitted, toPixels, type Backdrop, type Point, type View } from '../../../../../packages/widgets/src/building/plan-geometry';

export { NO_PICTURE, areaOf, fitted, scaleBar, toPixels, toScreen, type Backdrop, type Point, type View } from '../../../../../packages/widgets/src/building/plan-geometry';

const MM = 0.001;
/** Whether one of the points lies beside the picture, by more than rounding. */
export function reachesOutside(points: readonly Point[], lie: Backdrop, { widthPx, heightPx }: { widthPx: number; heightPx: number }): boolean {
  const slack = MM / lie.metresPerPixel;
  return points.some((point) => {
    const [x, y] = toPixels(lie, point);
    return x < -slack || y < -slack || x > widthPx + slack || y > heightPx + slack;
  });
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
