// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Where a fitted picture lies in its box, and where the labels of the points on it go. Shared by the
// image widget and the console's building plan; not part of the published package.

export type Fit = 'contain' | 'cover' | 'fill';
export type Size = { width: number; height: number };
export interface LabelRect { left: number; top: number; width: number; height: number }

// Keep nearby labels clear of the dots and each other. In a crowded or tiny image, leave
// the dot's tooltip and accessible name available if there is no free space beside it.
// A label of a known width is never cut, and only goes directly beside its dot.
export function placeLabel(
  x: number, y: number, viewport: Size, occupied: LabelRect[],
  radius: number, scale: number, mode: 'name' | 'value' | 'both' | { width: number },
): LabelRect | undefined {
  const inset = 3;
  const clearance = 3;
  const preferredWidth = Math.min((typeof mode === 'object' ? mode.width : mode === 'value' ? 96 : mode === 'name' ? 144 : 184) * scale, viewport.width - 2 * inset);
  const height = 25 * scale;
  const exact = typeof mode === 'object';
  if ((!exact && preferredWidth < 44) || viewport.height < height + 2 * inset) return undefined;
  const gap = radius + 4;
  const clampY = (top: number) => Math.max(inset, Math.min(viewport.height - height - inset, top));
  for (const width of exact ? [preferredWidth] : [preferredWidth, Math.max(44, preferredWidth * 0.8)]) {
    const right = x + gap;
    const left = x - gap - width;
    const centered = x - width / 2;
    const above = y - gap - height;
    const below = y + gap;
    const candidates = [
      [right, y - height / 2], [left, y - height / 2],
      [centered, above], [centered, below],
      [right, above], [left, above], [right, below], [left, below],
      [centered, above - height - clearance], [centered, below + height + clearance],
    ];
    for (const [left, top] of exact ? candidates.slice(0, 4) : candidates) {
      const clampedLeft = Math.max(inset, Math.min(viewport.width - width - inset, left));
      const rect = { left: clampedLeft, top: clampY(top), width, height };
      if (occupied.every((other) =>
        rect.left + width + clearance <= other.left || other.left + other.width + clearance <= rect.left ||
        rect.top + height + clearance <= other.top || other.top + other.height + clearance <= rect.top)) return rect;
    }
  }
  return undefined;
}

export function imageRect(box: Size, natural: Size, fit: Fit) {
  if (box.width <= 0 || box.height <= 0) return undefined;
  if (fit === 'fill') return { ...box, left: 0, top: 0 };
  const scale = (fit === 'cover' ? Math.max : Math.min)(box.width / natural.width, box.height / natural.height);
  const width = natural.width * scale;
  const height = natural.height * scale;
  return { width, height, left: (box.width - width) / 2, top: (box.height - height) / 2 };
}
