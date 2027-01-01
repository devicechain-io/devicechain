// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Turns a picture someone chose into the plain PNG the server takes. Runs in picture.worker.ts.
//
// The size is read from the first bytes, before anything is unpacked: a small file can hold a picture
// that fills the memory. Then the browser decodes it upright and it is drawn afresh on white, so
// nothing else that was in the file (where a photo was taken, a comment, a second image) goes along.

/** The server's own limits. */
export const MAX_BYTES = 20_000_000;
export const MAX_PIXELS = 20_000_000;
export const MAX_SIDE = 16_384;

export type PictureProblem = 'type' | 'bytes' | 'pixels' | 'unreadable';
export class PictureRefused extends Error {
  constructor(readonly problem: PictureProblem) {
    super(problem);
  }
}

export interface CleanPicture {
  png: Blob;
  widthPx: number;
  heightPx: number;
  /** Lowercase hex, as the upload address wants it. */
  sha256: string;
}

const PNG = [137, 80, 78, 71, 13, 10, 26, 10];
const starts = (bytes: Uint8Array, with_: number[]) => with_.every((b, i) => bytes[i] === b);

/** Width and height as stored, or null when it is neither a PNG nor a JPEG. */
export function storedSize(bytes: Uint8Array): { width: number; height: number } | null {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  if (starts(bytes, PNG) && bytes.length >= 33) return { width: view.getUint32(16), height: view.getUint32(20) };
  if (!starts(bytes, [255, 216, 255])) return null;
  for (let at = 2; at + 9 < bytes.length && bytes[at] === 255;) {
    const kind = bytes[at + 1];
    if (kind === 255) { at++; continue; } // padding
    // A start of frame holds the size; C4, C8 and CC share its range and are something else.
    if (kind >= 0xc0 && kind <= 0xcf && ![0xc4, 0xc8, 0xcc].includes(kind)) return { width: view.getUint16(at + 7), height: view.getUint16(at + 5) };
    if (kind === 0xda) return null; // the picture itself: no size came before it
    at += 2 + view.getUint16(at + 2);
  }
  return null;
}

/** Leaves only what draws the picture: some browsers add a colour profile or a resolution, which the server refuses. */
export function onlyPixels(png: Uint8Array<ArrayBuffer>): Blob {
  const view = new DataView(png.buffer, png.byteOffset, png.byteLength);
  const parts: Uint8Array<ArrayBuffer>[] = [png.subarray(0, 8)];
  for (let at = 8; at + 12 <= png.length;) {
    const end = at + 12 + view.getUint32(at);
    if (['IHDR', 'PLTE', 'tRNS', 'IDAT', 'IEND'].includes(String.fromCharCode(...png.subarray(at + 4, at + 8)))) parts.push(png.subarray(at, end));
    at = end;
  }
  return new Blob(parts, { type: 'image/png' });
}

/** What the browser does to a picture: upright size, and a fresh PNG of it at a share of that size. */
export interface Decoded {
  width: number;
  height: number;
  redraw: (width: number, height: number) => Promise<Blob>;
}

export async function cleanPicture(file: Blob, decode: (file: Blob) => Promise<Decoded>): Promise<CleanPicture> {
  if (file.size > MAX_BYTES) throw new PictureRefused('bytes');
  const stored = storedSize(new Uint8Array(await file.arrayBuffer()));
  if (!stored) throw new PictureRefused('type');
  if (stored.width * stored.height > MAX_PIXELS || Math.max(stored.width, stored.height) > MAX_SIDE) throw new PictureRefused('pixels');
  const picture = await decode(file).catch(() => { throw new PictureRefused('unreadable'); });
  // A photo needs far more room as PNG. A smaller drawing of it serves as well.
  for (let share = 1; share > 0.3; share *= 0.75) {
    const [widthPx, heightPx] = [picture.width, picture.height].map((side) => Math.max(1, Math.round(side * share)));
    const drawn = await picture.redraw(widthPx, heightPx);
    const png = onlyPixels(new Uint8Array(await drawn.arrayBuffer()));
    if (png.size > MAX_BYTES) continue;
    const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', await png.arrayBuffer()));
    return { png, widthPx, heightPx, sha256: Array.from(digest, (b) => b.toString(16).padStart(2, '0')).join('') };
  }
  throw new PictureRefused('bytes');
}
