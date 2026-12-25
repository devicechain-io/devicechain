// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A geofence that is a box in a local frame: what the editor holds, and the document it becomes.

import type { LocalFrame } from '@/lib/api/local-frames';
import { BOX_3D, type Vertex } from './geometry';

/** The numbers of a box, in the order the editor shows them, with the server's bounds. */
export const BOX_NUMBERS = [
  { key: 'x', min: -10_000, max: 10_000 },
  { key: 'y', min: -10_000, max: 10_000 },
  { key: 'z', min: -10_000, max: 10_000 },
  { key: 'heading', min: 0, max: 359.999999 },
  { key: 'depth', min: 0.1, max: 10_000 },
  { key: 'width', min: 0.1, max: 10_000 },
  { key: 'height', min: 0.1, max: 10_000 },
] as const;

export type BoxNumber = (typeof BOX_NUMBERS)[number]['key'];

/** What is typed: a frame's token and seven numbers as text. */
export type BoxDraft = Record<BoxNumber, string> & { frame: string };

export const EMPTY_BOX: BoxDraft = { frame: '', x: '0', y: '0', z: '', heading: '0', depth: '', width: '', height: '' };

/** The stored box of a fence, with the frame revision it was saved in. Null when it is not a box. */
export function boxOf(raw: string): { draft: BoxDraft; revision: number } | null {
  try {
    const { kind, box } = JSON.parse(raw);
    if (kind !== BOX_3D) return null;
    const { frame, center, headingDegrees, size } = box;
    const numbers = [center.x, center.y, center.z, headingDegrees, size.depth, size.width, size.height];
    if (typeof frame.token !== 'string' || !numbers.every((n) => typeof n === 'number')) return null;
    const draft = { frame: frame.token } as BoxDraft;
    BOX_NUMBERS.forEach(({ key }, i) => {
      draft[key] = String(numbers[i]);
    });
    return { draft, revision: frame.revision };
  } catch {
    return null;
  }
}

/** Whether every number is one the server accepts and a frame is chosen. */
export function boxComplete(draft: BoxDraft): boolean {
  return draft.frame !== '' && BOX_NUMBERS.every(({ key, min, max }) => {
    const text = draft[key].trim();
    return text !== '' && Number(text) >= min && Number(text) <= max;
  });
}

/** The document to save. The server adds the frame's placement and the outline. */
export function toBoxDocument(draft: BoxDraft): string {
  const n = (key: BoxNumber) => Number(draft[key]);
  return JSON.stringify({
    kind: BOX_3D,
    box: {
      frame: { token: draft.frame },
      center: { x: n('x'), y: n('y'), z: n('z') },
      headingDegrees: n('heading'),
      size: { depth: n('depth'), width: n('width'), height: n('height') },
    },
  });
}

/**
 * The box's outline for the map while it is being typed. Flat-earth arithmetic: a preview only, off
 * by well under a metre at the distances a frame allows. The stored outline is the server's.
 */
export function boxOutline(draft: BoxDraft, frame: LocalFrame): Vertex[] {
  const turn = (x: number, y: number, degrees: number) => {
    const a = (degrees * Math.PI) / 180;
    return [x * Math.cos(a) + y * Math.sin(a), y * Math.cos(a) - x * Math.sin(a)];
  };
  const metresPerDegree = 111_320;
  const [width, depth] = [Number(draft.width) / 2, Number(draft.depth) / 2];
  return [[-1, -1], [1, -1], [1, 1], [-1, 1]].map(([side, ahead]) => {
    const [dx, dy] = turn(side * width, ahead * depth, Number(draft.heading));
    const [east, north] = turn(Number(draft.x) + dx, Number(draft.y) + dy, frame.yawDegrees);
    return {
      lng: frame.longitude + east / (metresPerDegree * Math.cos((frame.latitude * Math.PI) / 180)),
      lat: frame.latitude + north / metresPerDegree,
    };
  });
}
