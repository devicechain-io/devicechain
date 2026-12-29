// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it, vi } from 'vitest';
import { MAX_BYTES, cleanPicture, onlyPixels, storedSize, type Decoded } from './clean-picture';

const text = (s: string) => [...s].map((c) => c.charCodeAt(0));
const long = (n: number) => [(n >>> 24) & 255, (n >>> 16) & 255, (n >>> 8) & 255, n & 255];
const chunk = (kind: string, data: number[]) => [...long(data.length), ...text(kind), ...data, 1, 2, 3, 4];
const png = (width: number, height: number, ...extra: number[][]) => new Uint8Array([
  137, 80, 78, 71, 13, 10, 26, 10, ...chunk('IHDR', [...long(width), ...long(height), 8, 2, 0, 0, 0]), ...extra.flat(), ...chunk('IDAT', [9, 9]), ...chunk('IEND', []),
]);
const jpeg = (width: number, height: number) => new Uint8Array([
  255, 216, 255, 0xe1, 0, 4, 7, 7, 255, 0xc4, 0, 3, 0, 255, 0xc2, 0, 11, 8, height >> 8, height & 255, width >> 8, width & 255, 1, 0, 0, 0, 255, 0xda, 0, 2,
]);
const file = (bytes: Uint8Array<ArrayBuffer>) => new Blob([bytes]);
const decoder = (width: number, height: number, drawn: (width: number, height: number) => Uint8Array<ArrayBuffer> = png) =>
  vi.fn(async (): Promise<Decoded> => ({ width, height, redraw: async (w, h) => file(drawn(w, h)) }));
const problem = (blob: Blob, decode = decoder(10, 10)) => cleanPicture(blob, decode).then(() => 'taken', (err) => err.problem as string);

it('reads the size of a PNG and of a JPEG, past the tables that look like a frame', () => {
  expect(storedSize(png(1500, 900))).toEqual({ width: 1500, height: 900 });
  expect(storedSize(jpeg(4000, 3000))).toEqual({ width: 4000, height: 3000 });
});

it.each([
  ['an SVG', file(new Uint8Array(text('<svg xmlns="http://www.w3.org/2000/svg"/>'))), 'type'],
  ['a GIF', file(new Uint8Array(text('GIF89a, and then some'))), 'type'],
  ['a cut JPEG', file(jpeg(10, 10).slice(0, 12)), 'type'],
  ['too many bytes', { size: MAX_BYTES + 1 } as Blob, 'bytes'],
  ['too many pixels', file(png(5000, 4001)), 'pixels'],
  ['too long', file(jpeg(16_385, 10)), 'pixels'],
])('%s is refused before anything decodes it', async (_, blob, why) => {
  const decode = decoder(10, 10);
  expect(await problem(blob, decode)).toBe(why);
  expect(decode).not.toHaveBeenCalled();
});

it('a picture the browser cannot decode is refused', async () => {
  expect(await problem(file(png(10, 10)), vi.fn(async () => { throw new Error('broken'); }))).toBe('unreadable');
});

it('nothing but the picture is left, and the size is the upright one', async () => {
  const noisy = (w: number, h: number) => png(w, h, chunk('sRGB', [0]), chunk('tEXt', text('Taken at home')), chunk('pHYs', [1]));
  const clean = await cleanPicture(file(jpeg(400, 300)), decoder(300, 400, noisy));
  expect([clean.widthPx, clean.heightPx]).toEqual([300, 400]);
  expect(new Uint8Array(await clean.png.arrayBuffer())).toEqual(png(300, 400));
  expect(clean.sha256).toMatch(/^[0-9a-f]{64}$/);
  expect(clean.png.type).toBe('image/png');
});

it('a photo that is too large as PNG is drawn smaller until it fits', async () => {
  const heavy = (w: number, h: number) => new Blob([png(w, h).slice(0, 33), new Uint8Array([...long(MAX_BYTES), ...text('IDAT')]), new Uint8Array(MAX_BYTES + 4)]);
  const clean = await cleanPicture(file(jpeg(1000, 800)), async () => ({ width: 1000, height: 800, redraw: async (w, h) => (w > 600 ? heavy(w, h) : file(png(w, h))) }));
  expect([clean.widthPx, clean.heightPx]).toEqual([563, 450]);
});

it('keeps the bytes of the chunks it keeps', async () => {
  expect(new Uint8Array(await onlyPixels(png(3, 4)).arrayBuffer())).toEqual(png(3, 4));
});
